import { test, type TestContext } from 'node:test'
import assert from 'node:assert/strict'
import { Client, type Room } from '../src/data/client.ts'
import {
  answerBody, parseQuestion, questionForm, selectOption, validAnswer,
  type QuestionRequest, type QuestionForm, type Answer,
} from '../src/data/questions.ts'
import { setLanguage } from '../src/i18n.ts'

const ref = {
  question_id: 'q-1', session_id: 'session', turn_id: 'turn',
  instance_id: 'instance', call_id: 'call',
}
function request(): QuestionRequest {
  return {
    ...ref,
    questions: [{
      id: 'choice', question: 'Which one?', multiple: false, allow_custom: true,
      options: [{ label: 'First', description: 'Recommended' }, { label: 'Second' }],
    }],
  }
}
function several(): QuestionRequest {
  const q = request()
  q.questions.push(
    { ...q.questions[0], id: 'many', multiple: true, header: 'Targets', question: 'Which targets?' },
    { ...q.questions[0], id: 'free', options: [], question: 'Why?' },
  )
  return q
}

const frame = (type: string, body: any) => ({ type, body })
const incoming = (body = request()) => frame('question.request', body)
const result = (code: string) => frame('session.result', { accepted: code === 'submitted', code })
const delta = (state = 'running', turn = ref.turn_id) => frame('message.delta', {
  session_id: ref.session_id, turn_id: turn, text: '', reset: false,
  state, final: state !== 'running', offset: 0, step: 1,
})
const approval = () => frame('approval.request', {
  ...ref, approval_id: 'q-1', expires_at_ms: Date.now() + 60000,
  details: { operation: 'command', target_kind:'project', target: 'demo', content: 'example', negative:'decline' },
})
type Packet = ReturnType<typeof frame>
type Server = {
  read: () => Packet | Promise<Packet>
  write: () => Packet | Promise<Packet>
}
const hosts = ['A', 'B'].map((device) => ({ device, name: device, pin: 'test', relay: '' }))
async function rig(ctx: TestContext, agent = 'codex', modern = true) {
  const capabilities = [
    'session.list', 'session.activity', 'session.read', 'session.history', 'approval.decision', 'approval.details',
    'message.send', 'message.model', ...(modern ? ['question.answer'] : []),
  ]
  const agents = [{ name: agent, available: true, capabilities }]
  const commands: any[] = []
  const server: Server = { read: incoming, write: () => result('submitted') }
  const c = new Client({
    async call(cmd: any) {
      if (cmd.op === 'list') return { devices: hosts.map((h) => ({ ...h })) }
      if (cmd.op === 'open') return { handle: cmd.device, snapshot: { agents } }
      if (cmd.op !== 'request') return {}
      commands.push(structuredClone(cmd))
      if (cmd.type === 'device.hello') return frame('device.snapshot', { agents })
      if (cmd.type === 'session.list') return frame('session.snapshot', {
        agent, projects: [{ id: 'project', name: 'Project', can_create: true }],
        models: [{ id: 'm', name: 'M', efforts: ['high'] }],
        sessions: [{ id: ref.session_id, project: 'project', title: 'Test', activity: 'pending' }],
      })
      if (cmd.type === 'session.history') return frame('session.page', {
        session_id: ref.session_id, entries: [{ step: 1, role: 'assistant', text: 'History' }],
      })
      if (cmd.type === 'session.read') return server.read()
      if (cmd.type === 'question.answer') return server.write()
      return result('submitted')
    },
  })
  ctx.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  return { c, r, commands, server, capabilities,
    writes: () => commands.filter((x) => x.type === 'question.answer') }
}
function form(r: Room): QuestionForm {
  assert.ok(r.question)
  return r.question
}

test('CC desktop-only notices cannot answer a question or approval and yield to each native card', async t => {
  const {c,r,server,capabilities,commands} = await rig(t, 'cc')
  capabilities.push('approval.desktop-prompt')
  const notice = () => {
    const packet = delta()
    packet.body.desktop_approval_pending = true
    return packet
  }
  for (const next of [incoming, approval]) {
    server.read = notice
    await c.read(r)
    assert.ok(c.desktopApprovalPending(r) && !r.question && !r.pending)
    server.read = next
    await c.read(r)
    assert.equal(r.desktopApprovalTurn, undefined)
    assert.ok(next === incoming ? r.question : r.pending)
  }
  server.read = notice
  await c.read(r)
  assert.ok(c.desktopApprovalPending(r) && !r.receipt && !r.pending)
  capabilities.splice(capabilities.indexOf('approval.desktop-prompt'), 1)
  await c.read(r)
  assert.equal(r.desktopApprovalTurn, undefined)
  assert.ok(commands.every(q => ['session.read','session.history','session.list'].includes(q.type)))
})

test('question frames validate all five identifiers, unique item ids and usable options', () => {
  assert.deepEqual(parseQuestion(request(), 'session'), request())
  for (const key of Object.keys(ref)) {
    assert.equal(parseQuestion({ ...request(), [key]: '' }, 'session'), undefined)
  }
  assert.equal(parseQuestion(request(), 'other'), undefined)
  const q = request().questions[0]
  for (const items of [
    [], [q, q], [null], [{ ...q, id: '' }], [{ ...q, question: '  ' }],
    [{ ...q, options: [], allow_custom: false }], [{ ...q, multiple: 'false' }],
    [{ ...q, options: [{ label: '' }] }], [{ ...q, options: [{}] }],
    [{ ...q, options: [{ label: 'A', description: 1 }] }],
  ]) assert.equal(parseQuestion({ ...ref, questions: items }, 'session'), undefined)
})

test('single choice is exclusive, multiple choice accepts custom text alongside zero-based indices', () => {
  const s = questionForm('room', request())
  const q = s.questions[0]
  assert.deepEqual(s.answers[0].selected, [0])
  let a = selectOption(q, s.answers[0], 'custom')
  assert.deepEqual(a.selected, [])
  assert.equal(validAnswer(q, a), false)
  a.custom = 'Other'
  assert.equal(validAnswer(q, a), true)
  assert.deepEqual(selectOption(q, a, 1), { id: 'choice', selected: [1] })
  for (const bad of [
    { selected: [0, 1] }, { selected: [-1] }, { selected: [0.5] }, { selected: [2] },
    { selected: [0], custom: 'other' }, { selected: [], custom: '  ' },
  ]) assert.equal(validAnswer(q, { id: q.id, ...bad }), false)
  const m = several().questions[1]
  let b: Answer = { id: m.id, selected: [] }
  for (const option of [1, 0, 'custom'] as const) b = selectOption(m, b, option)
  b.custom = 'Extra'
  assert.equal(validAnswer(m, b), true)
  assert.deepEqual(b.selected, [0, 1])
  assert.equal(validAnswer(m, { ...b, selected: [0, 0] }), false)
  assert.equal(validAnswer(m, { ...b, custom: ' First ' }), false)
  assert.equal(validAnswer(m, { ...b, custom: 'a\u202eb' }), false)
  assert.equal(validAnswer({ ...m, allow_custom: false }, b), false)
  b = selectOption(m, b, 0)
  assert.deepEqual(selectOption(m, b, 'custom'), { id: m.id, selected: [1] })
})

test('UTF-8 custom limit is per question, including astral code points, all items required', () => {
  const f = questionForm('room', several())
  assert.equal(answerBody(f), undefined)
  f.answers[0].selected = [0]
  f.answers[1] = { id: 'many', selected: [1], custom: '字'.repeat(666) + 'ab' }
  assert.equal(answerBody(f), undefined)
  f.answers[2].custom = '😀'.repeat(500)
  assert.ok(answerBody(f))
  f.answers[2].custom += 'a'
  assert.equal(answerBody(f), undefined)
  f.answers[2].custom = 'ok'
  f.answers[1].custom += '中'
  assert.equal(answerBody(f), undefined)
  f.answers[1].custom = 'ok'
  f.answers[2].id = 'wrong'
  assert.equal(answerBody(f), undefined)
  f.answers.pop()
  assert.equal(answerBody(f), undefined)
})

test('old services receive no question flag or answer, including after capabilities are revoked', async (ctx) => {
  const { c, r, server, commands, writes, capabilities } = await rig(ctx, 'cc', false)
  server.read = () => delta('completed')
  await c.sync(r)
  assert.deepEqual(commands.at(-1).body, { session_id: r.id, turn_id: '', step: -1, offset: 0 })
  server.read = incoming
  await c.read(r)
  assert.equal(r.question, undefined)
  capabilities.push('question.answer')
  await c.sync(r)
  const shown = form(r)
  capabilities.pop()
  await c.answer(r, shown)
  assert.equal(writes().length, 0)
  await c.refresh()
  assert.equal(r.question, undefined)
})

for (const agent of ['codex', 'cc', 'agy']) {
  test(agent + ' submits exactly one question.answer packet and preserves history, queue and composer', async (ctx) => {
    const { c, r, server, commands, writes } = await rig(ctx, agent)
    r.draft = 'separate text'
    r.pick = { model: 'm', effort: 'high' }
    r.queue.push({ text: 'later' })
    server.read = () => incoming(several())
    await c.sync(r)
    const f = form(r)
    assert.equal(r.phase, 'pending')
    assert.equal(r.pending, undefined)
    assert.equal(r.paused, true)
    assert.equal(c.canPost(r), false)
    assert.equal(c.canEnqueue(r), false)
    assert.equal(c.permissions.idle(r), false)
    await c.send(r)
    await c.advance(r)
    await c.answer(r, f)
    assert.equal(writes().length, 0)
    f.answers[0] = { id: 'choice', selected: [1] }
    f.answers[1] = { id: 'many', selected: [0, 1], custom: ' Extra ' }
    f.answers[2].custom = 'Why'
    await c.read(r)
    assert.equal(r.question, f)
    server.write = () => {
      server.read = () => delta()
      return result('submitted')
    }
    await Promise.all([c.answer(r, f), c.answer(r, f)])
    assert.deepEqual(writes().map((cmd) => cmd.body), [{ ...ref, answers: [
      { id: 'choice', selected: [1] },
      { id: 'many', selected: [0, 1], custom: 'Extra' },
      { id: 'free', selected: [], custom: 'Why' },
    ] }])
    assert.equal(r.question, undefined)
    assert.equal(r.phase, 'running')
    assert.equal(r.receiptKey, 'receipt.questionSubmitted')
    server.read = () => delta('completed')
    await c.read(r)
    assert.ok(commands.filter((x) => x.type === 'session.read').every((x) => !('include_question' in x.body)))
    assert.ok(!commands.some((x) => x.type === 'message.send' || x.type === 'approval.decision'))
    assert.equal(r.history[0].text, 'History')
    assert.equal(r.draft, 'separate text')
    assert.deepEqual(r.pick, { model: 'm', effort: 'high' })
    assert.deepEqual(r.queue, [{ text: 'later' }])
    await c.answer(r, f)
    assert.equal(writes().length, 1)
  })
}

test('a computer answer and a later approval retire the question without sharing its guard', async (ctx) => {
  const { c, r, commands, server, writes } = await rig(ctx)
  await c.sync(r)
  const old = form(r)
  server.read = () => delta()
  await c.read(r)
  assert.equal(r.question, undefined)
  assert.equal(r.receiptKey, 'receipt.questionEnded')
  server.read = incoming
  await c.read(r)
  assert.equal(r.phase, 'running')
  assert.equal(r.question, undefined)
  await c.answer(r, old)
  assert.equal(writes().length, 0)
  server.read = () => incoming({ ...request(), call_id: 'next' })
  await c.read(r)
  const second = form(r)
  assert.equal(r.receipt, '')
  server.read = approval
  await c.read(r)
  assert.equal(c.canAnswer(r, second), false)
  const ask = r.pending!
  assert.equal(c.canDecide(r, ask), true)
  server.read = () => incoming({ ...request(), call_id: 'third' })
  await c.decide(r, ask, 'once')
  assert.equal(c.canDecide(r, ask), false)
  assert.equal(c.canAnswer(r, form(r)), true)
  assert.equal(r.pending, undefined)
  assert.equal(r.receipt, '')
  assert.equal(commands.filter((x) => x.type === 'approval.decision').length, 1)
})

test('same room and turn, but changed call, instance or question, cannot inherit earlier answers', async (ctx) => {
  const { c, r, server, writes } = await rig(ctx)
  await c.sync(r)
  for (const key of ['question_id', 'call_id', 'instance_id', 'turn_id'] as const) {
    const previous = form(r)
    previous.answers[0] = { id: 'choice', selected: [], custom: 'private' }
    const next = { ...request(), [key]: 'replacement-' + key }
    server.read = () => incoming(next)
    await c.read(r)
    const current = form(r)
    assert.notEqual(current, previous)
    assert.deepEqual(current.answers[0], { id: 'choice', selected: [0] })
    await c.answer(r, previous)
    assert.equal(writes().length, 0)
    server.read = () => incoming(previous)
    await c.read(r)
    assert.equal(form(r), current)
  }
})

test('disconnected UI cannot post, only unchanged questions and option order restore drafts on reconnect', async (ctx) => {
  const { c, r, server, commands, writes } = await rig(ctx)
  await c.sync(r)
  const old = form(r)
  old.answers[0] = { id: 'choice', selected: [], custom: 'Keep me' }
  c.setForeground(false)
  assert.equal(r.question, undefined)
  await c.answer(r, old)
  c.setForeground(true)
  await new Promise(setImmediate)
  const resumed = form(r)
  assert.notEqual(old, resumed)
  assert.equal(resumed.answers[0].custom, 'Keep me')
  assert.equal(resumed.receivedAt, old.receivedAt)
  assert.equal(commands.at(-1).body.include_question, undefined)
  assert.equal(c.canAnswer(r, old), false)
  const changed = request()
  changed.questions[0].options.reverse()
  server.read = () => incoming(changed)
  await c.connect()
  assert.equal(form(r).answers[0].custom, undefined)
  assert.equal(form(r).questions[0].options[0].label, 'Second')
  await c.answer(r, resumed)
  assert.equal(writes().length, 0)
})

test('an unanswered question has no local expiry and the periodic read retires a computer answer', async (ctx) => {
  ctx.mock.timers.enable({ apis: ['setInterval', 'Date'], now: Date.now() })
  const { c, r, server, writes } = await rig(ctx)
  await c.sync(r)
  const old = form(r)
  ctx.mock.timers.tick(600000)
  await new Promise(setImmediate)
  assert.equal(c.canAnswer(r, old), true)
  server.read = () => delta('completed')
  ctx.mock.timers.tick(1600)
  await new Promise(setImmediate)
  assert.equal(r.question, undefined)
  assert.equal(r.receiptKey, 'receipt.questionEnded')
  assert.equal(writes().length, 0)
})

test('two phones racing to answer handle question_unavailable, re-read and ignore a stale repeat', async (ctx) => {
  const a = await rig(ctx)
  const b = await rig(ctx)
  let claimed = false
  a.server.write = b.server.write = () => {
    if (claimed) return result('question_unavailable')
    claimed = true
    return result('submitted')
  }
  await Promise.all([a.c.sync(a.r), b.c.sync(b.r)])
  const old = form(b.r)
  const pos = b.commands.length
  await Promise.all([a.c.answer(a.r, form(a.r)), b.c.answer(b.r, old)])
  assert.equal(a.r.receiptKey, 'receipt.questionSubmitted')
  assert.match(a.r.receipt, /First/)
  assert.equal(b.r.receiptKey, 'receipt.questionUnavailable')
  assert.equal(b.r.question, undefined)
  assert.equal(b.r.uncertain, false)
  assert.deepEqual(b.commands.slice(pos).map((x) => x.type), [
    'question.answer', 'session.history', 'session.read',
  ])
  await b.c.read(b.r)
  await b.c.answer(b.r, old)
  assert.equal(b.r.question, undefined)
  assert.equal(b.writes().length, 1)
  b.server.read = () => incoming({ ...request(), instance_id: 'another' })
  await b.c.read(b.r)
  assert.equal(b.r.receipt, '')
  assert.equal(b.c.canAnswer(b.r, form(b.r)), true)
})

test('an ambiguous write or disconnected response never replays even after a forced sync', async (ctx) => {
  for (const disconnected of [false, true]) {
    const { c, r, server, writes } = await rig(ctx)
    await c.sync(r)
    const old = form(r)
    server.write = () => {
      if (disconnected) throw new Error('offline')
      return result('rejected_or_unknown')
    }
    await c.answer(r, old)
    assert.ok(r.uncertain)
    assert.equal(r.question, undefined)
    await c.answer(r, old)
    if (disconnected) await c.connect()
    else await c.sync(r)
    assert.equal(r.receiptKey, 'receipt.questionUnknown')
    assert.equal(r.question, undefined)
    await c.read(r)
    assert.equal(writes().length, 1)
    server.read = () => incoming({ ...request(), turn_id: 'next' })
    await c.read(r)
    assert.equal(c.canAnswer(r, form(r)), true)
    assert.equal(r.receipt, '')
  }
})

test('late reads cannot overwrite the latest request, and an in-flight old reply cannot mutate another computer', async (ctx) => {
  const { c, r, server, writes } = await rig(ctx)
  await c.sync(r)
  const old = form(r)
  const slowRead = Promise.withResolvers<Packet>()
  server.read = () => slowRead.promise
  const delayed = c.read(r)
  server.read = () => incoming({ ...request(), question_id: 'new' })
  await c.read(r)
  const fresh = form(r)
  slowRead.resolve(incoming())
  await delayed
  assert.equal(r.question, fresh)
  await c.answer(r, old)
  const slowWrite = Promise.withResolvers<Packet>()
  server.write = () => slowWrite.promise
  const sending = c.answer(r, fresh)
  await c.select(c.desktops[1])
  const other = c.all[0]
  c.active = other
  await c.sync(other)
  const onB = form(other)
  slowWrite.resolve(result('submitted'))
  await sending
  assert.equal(c.canAnswer(other, onB), true)
  assert.equal(other.receipt, '')
  assert.equal(writes().length, 1)
  server.write = () => result('submitted')
  await c.answer(other, onB)
  assert.deepEqual(writes().map((x) => x.handle), ['A', 'B'])
})

test('receipt follows the current language and is retired on a new turn', async (ctx) => {
  ctx.after(() => setLanguage('zh'))
  const { c, r, server } = await rig(ctx)
  await c.sync(r)
  await c.answer(r, form(r))
  assert.equal(r.receipt, '已确认：First')
  setLanguage('en')
  assert.equal(r.receipt, 'Selected: First')
  server.read = () => delta('running', 'turn-2')
  await c.read(r)
  assert.equal(r.receipt, '')
})

test('an approval in the same Codex turn suspends the question until the host offers it again', async (ctx) => {
  const { c, r, server, commands, writes } = await rig(ctx)
  const ask = () => incoming(several())
  server.read = ask
  await c.sync(r)
  const original = form(r)
  const actions = c.store.getState().actions
  actions.answerItem(r, original, 0, { id: 'choice', selected: [1] })
  actions.moveQuestion(r, original, 0, 1)
  actions.answerItem(r, original, 1, { id: 'many', selected: [0], custom: 'My notes' })
  server.read = approval
  await c.read(r)
  await c.read(r)
  assert.equal(r.question, undefined)
  assert.equal(c.questionSince(r), undefined)
  assert.equal(c.store.getState().form, undefined)
  await c.answer(r, original)
  assert.equal(writes().length, 0)
  const gate = r.pending!
  assert.equal(c.canDecide(r, gate), true)
  server.read = ask
  await c.decide(r, gate, 'once')
  const restored = form(r)
  assert.notEqual(restored, original)
  assert.equal(c.canAnswer(r, original), false)
  assert.equal(c.canDecide(r, gate), false)
  assert.equal(c.canAnswer(r, restored), true)
  assert.equal(restored.index, 1)
  assert.equal(restored.receivedAt, original.receivedAt)
  assert.deepEqual(restored.answers, original.answers)
  assert.equal(r.receipt, '')
  assert.equal(writes().length, 0)
  actions.moveQuestion(r, restored, 1, 2)
  actions.answerItem(r, restored, 2, { id: 'free', selected: [], custom: 'Why' })
  server.read = () => delta()
  await Promise.all([c.answer(r, original), c.answer(r, restored), c.answer(r, restored)])
  assert.equal(writes().length, 1)
  assert.deepEqual(writes()[0].body, { ...ref, answers: restored.answers })
  assert.equal(commands.filter((c) => c.type === 'approval.decision').length, 1)
})

test('reconnect during an approval waits for an exact question replay and never sends automatically', async (ctx) => {
  const { c, r, server, writes, commands } = await rig(ctx)
  await c.sync(r)
  const old = form(r)
  old.answers[0] = { id: 'choice', selected: [], custom: 'keep this' }
  server.read = approval
  await c.read(r)
  c.setForeground(false)
  c.setForeground(true)
  await new Promise(setImmediate)
  assert.ok(r.pending)
  assert.equal(r.question, undefined)
  server.read = incoming
  await c.read(r)
  const restored = form(r)
  assert.equal(restored.answers[0].custom, 'keep this')
  assert.equal(c.canAnswer(r, old), false)
  assert.equal(r.pending, undefined)
  assert.equal(writes().length, 0)
  assert.ok(!commands.some((x) => x.type === 'approval.decision'))
})

const draftId = 'ccq-c07f44d2-bda5-48cf-a92f-45febbc036b3'
test('a still-live CC callback reissues only its draft and requires a fresh submit', async (ctx) => {
  const { c, r, server, writes } = await rig(ctx, 'cc')
  const q = { ...several(), question_id: draftId }
  server.read = () => incoming(q)
  await c.sync(r)
  const old = form(r)
  old.index = 2
  old.answers = [
    { id: 'choice', selected: [1] },
    { id: 'many', selected: [0, 1], custom: 'extra' },
    { id: 'free', selected: [], custom: 'local draft' },
  ]
  server.read = () => incoming({ ...q, instance_id: 'new-instance' })
  await c.sync(r)
  const next = form(r)
  assert.equal(next.index, 2)
  assert.equal(next.receivedAt, old.receivedAt)
  assert.equal(next.instance_id, 'new-instance')
  assert.deepEqual(next.answers, old.answers)
  old.answers[1].selected.pop()
  assert.deepEqual(next.answers[1].selected, [0, 1])
  assert.equal(c.canAnswer(r, old), false)
  await c.answer(r, old)
  assert.equal(writes().length, 0)
  assert.equal(c.canAnswer(r, next), true)
  server.read = () => incoming(q)
  await c.read(r)
  assert.equal(form(r), next)
  server.read = () => delta('completed')
  await c.answer(r, next)
  assert.equal(writes().length, 1)
  assert.equal(writes()[0].body.instance_id, 'new-instance')
})

test('reissued answers never carry to another scope, changed items, legacy CC or other agents', async (ctx) => {
  for (const change of ['call_id', 'question_id', 'turn_id', 'order', 'legacy', 'codex', 'agy', 'ended']) {
    const { c, r, server, writes } = await rig(ctx, ['codex', 'agy'].includes(change) ? change : 'cc')
    const q = { ...several(), question_id: change === 'legacy' ? 'q-1' : draftId }
    server.read = () => incoming(q)
    await c.sync(r)
    const prior = form(r)
    prior.index = 1
    prior.answers[1] = { id: 'many', selected: [0], custom: 'private' }
    if (change === 'ended') {
      server.read = () => delta('completed')
      await c.read(r)
    }
    const next = structuredClone({ ...q, instance_id: 'new-instance' })
    if (change === 'order') next.questions[1].options.reverse()
    if (change === 'turn_id' || change === 'question_id' || change === 'call_id') next[change] += '-new'
    server.read = () => incoming(next)
    await c.read(r)
    assert.equal(form(r).index, 0, change)
    assert.equal(form(r).answers[1].custom, undefined, change)
    assert.ok(!c.canAnswer(r, prior))
    assert.equal(writes().length, 0)
    const foreign = questionForm('different-room', { ...q, instance_id: 'new-instance' }, prior, 'cc')
    assert.equal(foreign.index, 0)
  }
})

test('a different question, changed option order or a new turn cannot inherit hidden selections', async (ctx) => {
  for (const changed of ['question_id', 'call_id', 'instance_id', 'turn_id', 'options'] as const) {
    const { c, r, server, writes } = await rig(ctx)
    await c.sync(r)
    const original = form(r)
    original.answers[0] = { id: 'choice', selected: [], custom: 'private' }
    server.read = approval
    await c.read(r)
    const next = request()
    if (changed === 'options') next.questions[0].options.reverse()
    else next[changed] = 'different'
    server.read = () => incoming(next)
    await c.read(r)
    assert.equal(form(r).answers[0].custom, undefined)
    assert.equal(c.canAnswer(r, original), false)
    if (changed !== 'options') {
      const current = form(r)
      server.read = incoming
      await c.read(r)
      assert.equal(form(r), current)
    }
    assert.equal(writes().length, 0)
  }
})

test('a terminal delta or a different Codex turn or instance ends the hidden question permanently', async (ctx) => {
  for (const event of ['completed', 'cancelled', 'failed', 'running', 'turn_id', 'instance_id']) {
    const { c, r, server, writes } = await rig(ctx)
    await c.sync(r)
    const original = form(r)
    server.read = approval
    await c.read(r)
    if (event === 'turn_id' || event === 'instance_id') {
      server.read = () => frame('approval.request', { ...approval().body, [event]: 'different' })
    } else server.read = () => delta(event)
    await c.read(r)
    server.read = incoming
    await c.read(r)
    assert.equal(r.question, undefined)
    assert.equal(c.canAnswer(r, original), false)
    await c.answer(r, original)
    assert.equal(writes().length, 0)
  }
})

test('submitted, unavailable and uncertain answers stay blocked across a later approval', async (ctx) => {
  for (const code of ['submitted', 'question_unavailable', 'rejected_or_unknown']) {
    const { c, r, server, writes } = await rig(ctx)
    await c.sync(r)
    const original = form(r)
    server.write = () => result(code)
    server.read = approval
    await c.answer(r, original)
    if (r.uncertain) await c.sync(r)
    assert.ok(r.pending)
    server.read = incoming
    await c.read(r)
    await c.connect()
    assert.equal(r.question, undefined)
    await c.answer(r, original)
    assert.equal(writes().length, 1)
  }
})

test('an unrelated approval instance never substitutes for the original non-Codex question identity', async (ctx) => {
  for (const agent of ['cc', 'agy']) {
    const { c, r, server, writes } = await rig(ctx, agent)
    await c.sync(r)
    const old = form(r)
    old.answers[0] = { id: 'choice', selected: [], custom: 'Unsent' }
    server.read = () => frame('approval.request', {
      ...approval().body, instance_id: 'independent-approval', call_id: 'approval-call',
    })
    await c.read(r)
    assert.equal(c.canAnswer(r, old), false)
    server.read = incoming
    await c.read(r)
    const restored = form(r)
    assert.equal(restored.answers[0].custom, 'Unsent')
    assert.equal(restored.instance_id, ref.instance_id)
    assert.equal(c.canAnswer(r, old), false)
    assert.equal(writes().length, 0)
  }
})

test('a late question replay cannot outrun a terminal response after an approval', async (ctx) => {
  const { c, r, server, writes } = await rig(ctx)
  await c.sync(r)
  const old = form(r)
  server.read = approval
  await c.read(r)
  const delayed = Promise.withResolvers<Packet>()
  server.read = () => delayed.promise
  const read = c.read(r)
  server.read = () => delta('completed')
  await c.read(r)
  delayed.resolve(incoming())
  await read
  await c.answer(r, old)
  assert.equal(r.phase, 'completed')
  assert.equal(c.store.getState().form, undefined)
  assert.equal(writes().length, 0)
})

test('confirmed Codex replies preserve every question and retire only against the matching reply', async () => {
  const { questionReply, answeredInHistory } = await import('../src/data/questions.ts')
  const f = questionForm('key', several())
  f.answers = [
    { id: 'choice', selected: [1] }, { id: 'many', selected: [0,1], custom: ' Extra ' },
    { id: 'free', selected: [], custom: 'First line\nSecond line' },
  ]
  const receipt = questionReply(f)
  assert.deepEqual(receipt.replies, [
    { question: 'Which one?', answer: 'Second' }, { question: 'Which targets?', answer: 'First · Second · Extra' },
    { question: 'Why?', answer: 'First line\nSecond line' },
  ])
  assert.ok(!answeredInHistory([{ ...receipt, replies: undefined }], receipt))
  assert.ok(answeredInHistory([{ ...receipt, step: 81 }], receipt))
})
