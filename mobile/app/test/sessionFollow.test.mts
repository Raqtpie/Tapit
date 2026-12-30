import assert from 'node:assert/strict'
import { test, type TestContext } from 'node:test'
import { setImmediate as flush } from 'node:timers/promises'
import { Client, type Json, type Room } from '../src/data/client.ts'

const frame = (type: string, body: Json) => ({ type, body })
const delta = (text = '💡中', offset = 2, opts: Json = {}) => frame('message.delta', {
  session_id: 'a', turn_id: 'T1', step: 4, text, offset, final: false, state: 'running', reset: false, ...opts,
})
const done = (turn_id = 'T1') => delta('', 2, { turn_id, final: true, state: 'completed' })
const submitted = frame('session.result', { accepted: true, code: 'submitted' })
const page = (session_id = 'a') => frame('session.page', {
  session_id, entries: [{ role: 'user', text: 'hello', step: 7 }], more: true,
})
const ref = { session_id: 'a', turn_id: 'T1', instance_id: 'instance', call_id: 'call' }
const approval = frame('approval.request', {
  ...ref, approval_id: 'approval', expires_at_ms: 90000,
  details: { operation: 'command', target_kind: 'project', target: 'demo', content: 'sample', negative: 'decline' },
})
const question = frame('question.request', {
  ...ref, question_id: 'question',
  questions: [{ id: 'pick', question: 'Choice?', options: [{ label: 'First' }, { label: 'Second' }] }],
})
type Request = { type: string; agent: string; body: Json; at: number }
type Hook = (body: Json) => Json | Promise<Json>

async function setup(t: TestContext, name = 'codex', missing = '') {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout', 'setInterval'], now: 0 })
  const agent = { name, available: true, capabilities: [
    'session.list', 'session.history', 'session.read', 'session.stream', 'agent.route', 'message.send',
    'session.stop', 'approval.details', 'approval.decision', 'question.answer', 'permission.read',
    ...(name === 'cc' ? ['approval.desktop-prompt', 'permission.plan-exit', 'permission.set'] : []),
  ].filter(x => x !== missing) }
  const hooks: Record<string, Hook> = {}
  const requests: Request[] = []
  const c = new Client({
    async call(cmd: any) {
      if (cmd.op === 'list') return { devices: [{ device: 'phone' }] }
      if (cmd.op === 'open') return { handle: 'loop', snapshot: { agents: [agent] } }
      if (cmd.op !== 'request') return {}
      const { type, body } = cmd
      requests.push({ type, body, agent: cmd.agent, at: Date.now() })
      if (hooks[type]) return hooks[type](body)
      switch (type) {
        case 'device.hello': return frame('device.snapshot', { agents: [agent] })
        case 'session.list': return frame('session.snapshot', {
          agent: name, projects: [{ id: 'p', name: 'Example', can_create: true }],
          sessions: ['a', 'b'].map(id => ({ id, project: 'p', title: id })),
        })
        case 'session.history': return page(body.session_id)
        case 'session.read': return body.offset === 0
          ? delta('💡中', 2, { session_id: body.session_id, reset: true })
          : delta('', body.offset, { session_id: body.session_id })
        case 'permission.read': return frame('session.result', { accepted: false, code: 'not_available' })
        default: return submitted
      }
    },
  })
  t.after(() => c.dispose())
  await c.start()
  const [r, other] = c.all
  const open = async (room: Room = r) => { c.open(room); await flush() }
  const tick = async (ms: number) => { t.mock.timers.tick(ms); await flush() }
  const reads = () => requests.filter(x => x.type === 'session.read')
  const writes = () => requests.filter(x => !['session.read', 'session.list', 'session.history', 'device.hello', 'permission.read'].includes(x.type))
  return { c, r, other, open, hooks, requests, reads, writes, tick, agent }
}

for (const name of ['cc', 'codex', 'agy']) test(name + ' consumes pushed Unicode cursors across many frames and backs off on silence', async t => {
  const { c, r, reads, hooks, open, tick } = await setup(t, name)
  await open()
  assert.deepEqual(reads()[0].body, { session_id: 'a', turn_id: '', step: -1, offset: 0 })
  hooks['session.read'] = q => delta('🚀', Number(q.offset) + 1)
  for (let i = 0; i < 48; i++) {
    await tick(7)
    assert.equal(reads().length, i + 1)
    await tick(1)
    const latest = reads().at(-1)!
    assert.equal(latest.agent, name)
    assert.deepEqual(latest.body, { session_id: 'a', turn_id: 'T1', step: 4, offset: i + 2, follow: true })
  }
  assert.equal(r.live, '💡中' + '🚀'.repeat(48))
  hooks['session.read'] = () => delta('', 50)
  await tick(8)
  await tick(31)
  assert.equal(reads().length, 50)
  hooks['session.read'] = () => delta('A', 1, { step: 5, reset: true })
  await tick(1)
  assert.equal(r.live, 'A')
  hooks['session.read'] = () => delta('B', 2, { step: 5, final: true, state: 'completed' })
  await tick(8)
  assert.deepEqual(reads().at(-1)?.body, { session_id: 'a', turn_id: 'T1', step: 5, offset: 1, follow: true })
  assert.equal(r.live, 'AB')
  await tick(500)
  assert.equal(reads().length, 52)
  await c.read(r)
  assert.ok(!('follow' in reads().at(-1)!.body))
})

for (const missing of ['session.stream', 'agent.route']) test('ordinary polling without ' + missing, async t => {
  const { open, tick, reads } = await setup(t, 'codex', missing)
  await open()
  await tick(99)
  assert.equal(reads().length, 1)
  await tick(1)
  assert.equal(reads().length, 2)
  assert.ok(reads().every(x => !('follow' in x.body)))
})

test('history renders before the initial read and remains pageable during a stalled response', async t => {
  const { c, r, hooks, open, tick, reads, requests } = await setup(t)
  const head = Promise.withResolvers<Json>(), initial = Promise.withResolvers<Json>()
  hooks['session.history'] = () => head.promise
  hooks['session.read'] = () => initial.promise
  await open()
  await tick(2800)
  assert.equal(reads().length, 0)
  assert.equal(requests.filter(x => x.type === 'session.history').length, 1)
  head.resolve(page())
  await flush()
  assert.equal(c.store.getState().transcript?.history[0].text, 'hello')
  assert.ok(!('follow' in reads()[0].body))
  hooks['session.history'] = () => frame('session.page', {
    session_id: 'a', entries: [{ role: 'assistant', text: 'earlier', step: 6 }],
  })
  await c.history(r, 7)
  c.store.getState().actions.setDraft(r, 'typing')
  assert.deepEqual(r.history.map(entry => entry.text), ['earlier', 'hello'])
  assert.equal(c.store.getState().draft.text, 'typing')
  await tick(2800)
  assert.equal(reads().length, 1)
  initial.resolve(delta())
  await flush()
  await tick(8)
  assert.equal(reads()[1].body.follow, true)
})

for (const name of ['codex', 'agy']) test(name + ' repairs the head independently of a finished or streaming turn', async t => {
  const { r, open, tick, hooks, requests, writes, c } = await setup(t, name)
  const unavailable = frame('session.result', { accepted: false, code: 'not_available' })
  const heads = () => requests.filter(x => x.type === 'session.history')
  hooks['session.history'] = () => unavailable
  await open()
  assert.equal(r.noteKey, undefined)
  assert.equal(r.loaded, false)
  assert.equal(r.live, '💡中')
  await tick(350)
  assert.equal(r.noteKey, 'note.historyIncomplete')
  delete hooks['session.history']
  await tick(1050)
  assert.deepEqual(heads().map(h => h.body.limit), [20, 10, 5])
  assert.equal(r.loaded, true)
  assert.equal(r.noteKey, undefined)
  assert.equal(r.live, '💡中')
  const prior = r.history
  r.draft = 'preserve'
  hooks['session.history'] = () => unavailable
  hooks['session.read'] = () => done()
  await c.read(r)
  assert.equal(r.loaded, false)
  assert.equal(r.history, prior)
  assert.equal(r.phase, 'completed')
  assert.equal(r.live, '💡中')
  delete hooks['session.history']
  await tick(350)
  assert.equal(r.loaded, true)
  assert.equal(r.phase, 'completed')
  assert.equal(r.live, '💡中')
  assert.equal(r.draft, 'preserve')
  assert.equal(writes().length, 0)
})

test('a missed older page preserves the loaded head and clears its hint on success', async t => {
  const { r, hooks, open, c } = await setup(t)
  await open()
  const original = r.history
  hooks['session.history'] = () => frame('session.result', { accepted: false, code: 'not_available' })
  await c.history(r, 7)
  assert.equal(r.history, original)
  assert.equal(r.loaded, true)
  assert.equal(r.noteKey, 'note.historyOlderUnavailable')
  hooks['session.history'] = () => frame('session.page', {
    session_id: r.id, entries: [{ role: 'assistant', text: 'prior', step: 6 }],
  })
  await c.history(r, 7)
  assert.equal(r.noteKey, undefined)
  assert.deepEqual(r.history.map(entry => entry.text), ['prior', 'hello'])
})

test('Codex reconciles a new assistant item without reinstating its preceding commentary', async t => {
  const { r, hooks, open, c } = await setup(t)
  await open()
  hooks['session.history'] = () => frame('session.page', {
    session_id: r.id, entries: [{ role: 'assistant', text: '💡中', step: 3 }],
  })
  hooks['session.read'] = () => delta('reply', 5, { step: 5, reset: true })
  await c.read(r)
  assert.equal(r.live, 'reply')
  assert.equal(r.history.at(-1)?.text, '💡中')
})

test('overlapping equivalent reads share one follow, while a forced sync rejects its late result', async t => {
  const { c, r, open, tick, hooks, reads } = await setup(t)
  await open()
  const hold = Promise.withResolvers<Json>()
  hooks['session.read'] = () => hold.promise
  await tick(8)
  const overlap = c.read(r)
  await tick(2100)
  assert.equal(reads().length, 2)
  hooks['session.read'] = () => delta('fresh', 5, { reset: true })
  await c.resync(r)
  assert.ok(!('follow' in reads()[2].body))
  hold.resolve(delta('stale', 7))
  await overlap
  assert.equal(r.live, 'fresh')
  await tick(8)
  assert.equal(reads().length, 4)
  assert.equal(reads()[3].body.offset, 5)
})

test('explicit checks stay ordinary and a same-length replacement is consumed at the active cadence', async t => {
  const { c, r, hooks, reads, open, tick } = await setup(t)
  await open()
  await c.read(r, true)
  assert.ok(!('follow' in reads()[1].body))
  hooks['session.read'] = () => delta('AB', 2, { reset: true })
  await tick(8)
  assert.equal(r.live, 'AB')
  hooks['session.read'] = () => delta('C', 3)
  await tick(8)
  assert.equal(r.live, 'ABC')
  assert.ok(reads().slice(2).every(x => x.body.follow === true))
})

test('a pending Plan exit keeps ordinary reads and the permission poll until the desktop resolves it', async t => {
  const { c, r, hooks, reads, requests, writes, open, tick } = await setup(t, 'cc')
  hooks['permission.read'] = () => frame('permission.snapshot', {
    session_id: 'a', mode: 'plan', choices: [], revision: 'p1', plan_exit: 'waiting',
  })
  await open()
  assert.ok(c.permissions.changing(r))
  await tick(700)
  assert.ok(reads().length > 1 && reads().every(x => !('follow' in x.body)))
  assert.equal(requests.filter(x => x.type === 'permission.read').length, 2)
  hooks['permission.read'] = () => frame('permission.snapshot', {
    session_id: 'a', mode: 'auto', choices: ['plan'], revision: 'p2',
  })
  await tick(700)
  assert.equal(c.permissions.changing(r), false)
  await tick(100)
  assert.equal(reads().at(-1)?.body.follow, true)
  assert.deepEqual(writes(), [])
})

test('a stale room or background reply cannot cross a visit, restart a timer or steal a cursor', async t => {
  const { c, r, other, open, hooks, tick, reads } = await setup(t)
  await open()
  for (const change of ['room', 'foreground']) {
    const stale = Promise.withResolvers<Json>()
    hooks['session.read'] = () => stale.promise
    await tick(8)
    assert.equal(reads().at(-1)?.body.follow, true)
    const count = reads().length
    delete hooks['session.read']
    if (change === 'room') await open(other)
    else {
      c.setForeground(false)
      await tick(3500)
      assert.equal(reads().length, count)
      c.setForeground(true)
      await flush()
    }
    assert.equal(reads().length, count + 1)
    assert.ok(!('follow' in reads().at(-1)!.body))
    stale.resolve(delta('STALE', 7, { session_id: change === 'room' ? r.id : other.id }))
    await flush()
    assert.equal(c.active, other)
    assert.equal(other.live, '💡中')
  }
  await tick(8)
  assert.equal(reads().at(-1)?.body.session_id, 'b')
  c.back()
  const count = reads().length
  await tick(3500)
  assert.equal(reads().length, count)
})

test('an answer for the wrong session ends follow without applying text or advancing the queue', async t => {
  const { c, r, open, tick, hooks, reads, writes } = await setup(t)
  await open()
  c.store.getState().actions.setDraft(r, 'later')
  c.enqueue(r)
  hooks['session.read'] = () => delta('foreign', 9, { session_id: 'b', state: 'completed', final: true })
  await tick(8)
  assert.equal(r.phase, 'unknown')
  assert.equal(r.live, '💡中')
  assert.equal(r.offset, 2)
  assert.ok(r.paused && r.queue.length === 1)
  await tick(1000)
  assert.equal(reads().length, 2)
  assert.deepEqual(writes(), [])
})

for (const card of ['approval', 'question', 'desktop']) test(card + ' suspends follow until a running frame is independently observed', async t => {
  const { c, r, hooks, open, tick, reads, writes } = await setup(t, 'cc')
  await open()
  hooks['session.read'] = () => card === 'approval' ? approval : card === 'question' ? question :
    delta('', 2, { desktop_approval_pending: true })
  await tick(8)
  assert.equal(reads()[1].body.follow, true)
  await tick(1500)
  assert.ok(reads().length > 2)
  assert.ok(reads().slice(2).every(x => !('follow' in x.body)))
  assert.deepEqual(writes(), [])
  delete hooks['session.read']
  if (r.question) await c.answer(r, r.question)
  else if (r.pending) await c.decide(r, r.pending, 'once')
  else {
    assert.ok(c.desktopApprovalPending(r))
    await c.read(r)
  }
  assert.ok(!('follow' in reads().at(-1)!.body))
  await tick(8)
  assert.equal(reads().at(-1)?.body.follow, true)
  assert.deepEqual(writes().map(x => x.type), card === 'desktop' ? [] :
    [card === 'approval' ? 'approval.decision' : 'question.answer'])
})

test('a blocked follow cannot delay a permission read or a stop, or replay a stop on timeout', async t => {
  const { c, r, hooks, open, tick, reads, writes, requests } = await setup(t)
  await open()
  const late = Promise.withResolvers<Json>()
  hooks['session.read'] = () => late.promise
  await tick(8)
  await c.permissions.read(r)
  assert.equal(requests.at(-1)?.type, 'permission.read')
  hooks['session.read'] = () => delta('', 2)
  await c.stop(r)
  assert.equal(writes().length, 1)
  assert.ok(!('follow' in reads().at(-1)!.body))
  late.reject(Error('timeout'))
  await flush()
  assert.equal(c.status, 'offline')
  delete hooks['session.read']
  await tick(2100)
  assert.equal(c.status, 'online')
  assert.ok(!('follow' in reads().at(-1)!.body))
  assert.deepEqual(writes().map(x => x.type), ['session.stop'])
})

test('a submitted send waits for a new turn with plain reads and honors the confirmation deadline', async t => {
  const { c, r, hooks, open, reads, writes, tick } = await setup(t)
  hooks['session.read'] = () => done()
  await open()
  c.store.getState().actions.setDraft(r, 'once')
  await c.send(r)
  await tick(100)
  assert.equal(r.phase, 'waiting')
  await tick(15000)
  assert.equal(r.phase, 'waiting')
  assert.ok(!r.uncertain)
  await tick(31000)
  assert.ok(r.uncertain)
  const count = reads().length
  await tick(1050)
  assert.equal(reads().length, count)
  assert.ok(reads().every(x => !('follow' in x.body)))
  assert.deepEqual(writes().map(x => x.type), ['message.send'])
})
