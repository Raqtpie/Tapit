import assert from 'node:assert/strict'
import { test, type TestContext } from 'node:test'
import { setImmediate as flush } from 'node:timers/promises'
import { Client, type Json } from '../src/data/client.ts'
import { pendingQueueAction } from '../src/data/approvalQueue.ts'

const frame = (type: string, body: Json) => ({ type, body })
const ref = { session_id: 's', turn_id: 'task', instance_id: 'i', call_id: 'call' }
const approval = (approval_id = 'approval') => frame('approval.request', {
  ...ref, approval_id, expires_at_ms: Date.now() + 60_000,
  details: { operation: 'command', target_kind: 'project', target: 'demo', content: 'example', negative: 'decline' },
})
const question = () => frame('question.request', {
  ...ref, question_id: 'choice', questions: [
    { id: 'one', question: 'Choice?', allow_custom: true, options: [{ label: 'A' }, { label: 'B' }] },
  ],
})
const delta = (final = false, prompt = false) => frame('message.delta', {
  session_id: ref.session_id, turn_id: ref.turn_id, state: final ? 'completed' : 'running',
  step: 2, offset: 0, text: '', reset: false, final, ...(prompt && { desktop_approval_pending: true }),
})

async function setup(t: TestContext, name: string, initial: Json) {
  t.mock.timers.enable({ apis: ['Date', 'setInterval', 'setTimeout'], now: Date.now() })
  const agent = { name, available: true, capabilities: [
    'session.list', 'session.read', 'session.history', 'message.send', 'message.steer', 'message.model',
    'question.answer', 'approval.details', 'approval.decision', 'approval.desktop-prompt',
  ] }
  const server = { reply: initial }
  const calls: { type: string; body: Json }[] = []
  const c = new Client({
    async call(cmd: any) {
      if (cmd.op === 'list') return { devices: [{ device: 'test' }] }
      if (cmd.op === 'open') return { handle: 'test', snapshot: { agents: [agent] } }
      if (cmd.op !== 'request') return {}
      const { type, body } = cmd
      calls.push({ type, body })
      if (type === 'device.hello') return frame('device.snapshot', { agents: [agent] })
      if (type === 'session.list') return frame('session.snapshot', {
        agent: name, projects: [{ id: 'p', name: 'demo', can_create: true }],
        models: [{ id: 'next', name: 'Next', efforts: ['high'] }],
        sessions: [{ id: 's', title: 'Chat', project: 'p' }],
      })
      if (type === 'session.history') return frame('session.page', { session_id: 's', entries: [] })
      if (type === 'session.read') return structuredClone(server.reply)
      return frame('session.result', { accepted: true, code: 'submitted' })
    },
  })
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.open(r)
  await flush()
  const draft = (value: string) => c.store.getState().actions.setDraft(r, value)
  const writes = () => calls.filter(q => !['device.hello', 'session.list', 'session.read', 'session.history'].includes(q.type))
  return { c, r, agent, draft, server, calls, writes }
}

for (const agent of ['cc', 'agy', 'codex']) {
  for (const wait of ['approval', 'question', ...(agent === 'cc' ? ['desktop'] : [])]) {
    test(agent + ' ' + wait + ' lets the phone save a message locally until an explicit resume after completion', async t => {
      const initial = wait === 'approval' ? approval() : wait === 'question' ? question() : delta(false, true)
      const { c, r, draft, server, calls, writes } = await setup(t, agent, initial)
      c.change({ midTurn: 'steer' })
      const { pending, question: form, turn, version } = r
      if (form) c.store.getState().actions.answerItem(r, form, 0, { id: 'one', selected: [], custom: 'separate answer' })
      const pick = { model: 'next', effort: 'high' }
      await c.choose(r, pick)
      draft('send later')
      const before = calls.length
      assert.equal(c.canPost(r), false)
      assert.equal(c.canSteer(r), false)
      assert.equal(c.canEnqueue(r), false)
      const save = pendingQueueAction(c, r)!
      assert.equal(save(), true)
      assert.equal(save(), false)
      assert.equal(c.store.getState().queue?.paused, true)
      assert.deepEqual(r.queue, [{ text: 'send later', pick }])
      assert.equal(r.draft, '')
      assert.equal(r.pick, undefined)
      assert.equal(r.question, form)
      assert.equal(r.pending, pending)
      assert.equal(r.turn, turn)
      assert.equal(r.version, version)
      assert.equal(c.desktopApprovalPending(r), wait === 'desktop')
      if (form) assert.equal(form.answers[0].custom, 'separate answer')
      await c.advance(r)
      await c.send(r)
      assert.equal(await c.steer(r, r.queue[0]), false)
      assert.equal(calls.length, before)

      // Desktop resolves the card. Neither the running frame nor the
      // terminal frame releases this queue automatically.
      server.reply = delta()
      await c.read(r)
      await c.advance(r)
      server.reply = delta(true)
      await c.read(r)
      assert.deepEqual(writes(), [])
      assert.ok(c.canPost(r) && r.paused)
      await Promise.all([c.advance(r), c.advance(r)])
      assert.deepEqual(writes(), [{ type: 'message.send', body: { session_id: 's', text: 'send later', ...pick } }])
    })
  }
}

test('a phone answer cannot advance an earlier queue or post the newly saved message', async t => {
  const { c, r, draft, server, writes } = await setup(t, 'codex', delta())
  draft('first')
  c.enqueue(r)
  const first = r.queue[0]
  server.reply = question()
  await c.read(r)
  const form = r.question!
  draft('second')
  assert.equal(pendingQueueAction(c, r)!(), true)
  server.reply = delta()
  await c.answer(r, form)
  server.reply = delta(true)
  await c.read(r)
  assert.deepEqual(writes().map(q => q.type), ['question.answer'])
  assert.deepEqual(writes()[0].body.answers, [{ id: 'one', selected: [0] }])
  assert.equal(r.queue[0], first)
  assert.deepEqual(r.queue.map(q => q.text), ['first', 'second'])
  assert.ok(r.paused)
})

test('a late save cannot become a send or a normal enqueue after a replacement, completion or reconnect', async t => {
  const { c, r, draft, server, writes } = await setup(t, 'cc', approval())
  draft('keep')
  const replaced = pendingQueueAction(c, r)!
  server.reply = approval('new')
  await c.read(r)
  assert.equal(replaced(), false)
  const previous = pendingQueueAction(c, r)!
  await c.connect()
  assert.equal(previous(), false)
  const finished = pendingQueueAction(c, r)!
  server.reply = delta(true)
  await c.read(r)
  assert.equal(finished(), false)
  assert.equal(pendingQueueAction(c, r), undefined)
  assert.equal(r.draft, 'keep')
  assert.deepEqual(r.queue, [])
  assert.deepEqual(writes(), [])
})

test('oversize text, offline rooms, held drafts and missing send capability remain protected', async t => {
  const { c, r, agent, draft, writes } = await setup(t, 'agy', approval())
  assert.equal(pendingQueueAction(c, r), undefined)
  draft('中'.repeat(5500))
  assert.equal(pendingQueueAction(c, r)!(), false)
  assert.equal(r.draft.length, 5500)
  assert.equal(r.noteKey, 'note.messageTooLarge')
  draft('')
  c.fillDraft(r, 'held')
  assert.equal(pendingQueueAction(c, r), undefined)
  draft('edited')
  const offline = pendingQueueAction(c, r)!
  c.setForeground(false)
  assert.equal(offline(), false)
  agent.capabilities = agent.capabilities.filter(cap => cap !== 'message.send')
  c.setForeground(true)
  await flush()
  assert.ok(r.pending)
  assert.equal(pendingQueueAction(c, r), undefined)
  assert.equal(r.draft, 'edited')
  assert.deepEqual(writes(), [])
})
