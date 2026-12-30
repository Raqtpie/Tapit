import assert from 'node:assert/strict'
import { test, type TestContext } from 'node:test'
import { setImmediate as flush } from 'node:timers/promises'
import { Client, type Json, type Queued, type Room } from '../src/data/client.ts'
import { localData } from '../src/data/localData.ts'

const frame = (type: string, body: Json) => ({ type, body })
const result = (accepted: boolean, code: string) => frame('session.result', { accepted, code })
const submitted = result(true, 'submitted')
const unavailable = result(false, 'not_available')
const delta = (session_id = 's', turn_id = 'T1', final = false) => frame('message.delta', {
  session_id, turn_id, state: final ? 'completed' : 'running', final, text: '', step: 1, offset: 0, reset: false,
})
const agents = ['cc', 'codex', 'agy'] as const
type Agent = typeof agents[number]
type Hook = (body: Json) => Json | Promise<Json>

async function setup(t: TestContext, name: Agent, kind: 'live' | 'unsupported' | 'cli' = 'live') {
  t.mock.timers.enable({ apis: ['Date', 'setInterval', 'setTimeout'], now: Date.now() })
  const devices = ['A', 'B'].map(device => ({ device, name: device, pin: 'test', relay: '' }))
  const agent = { name, available: true, capabilities: [
    'session.list', 'session.history', 'session.read', 'message.send', 'message.model', 'message.effort',
    'permission.read', 'permission.set', 'model.read', 'model.set', 'approval.desktop-prompt',
    ...(kind !== 'unsupported' ? ['message.steer'] : []),
    ...(kind === 'cli' ? ['session.origins'] : []),
    ...(name === 'codex' ? ['model.fast'] : []),
  ] }
  const models = ['live', 'next'].map(id => ({ id, name: id, efforts: ['low', 'high'], fast: name === 'codex' }))
  const state = { turn: 'T1', final: false, mode: { cc: 'default', codex: 'on-request', agy: 'review' }[name] }
  const target = name === 'cc' ? 'acceptEdits' : 'approve-for-me'
  const policy = (session_id: unknown) => frame('permission.snapshot', {
    session_id, mode: state.mode, revision: state.final ? 'idle' : 'busy',
    choices: state.final ? [state.mode, target] : [],
  })
  const storage = new Map<string, string>()
  const local = localData({
    async setItem(k, v) { storage.set(k, v) }, async getItem(k) { return storage.get(k) ?? null },
    async multiRemove(keys) { for (const k of keys) storage.delete(k) },
  })
  const hooks: Record<string, Hook> = {}
  const calls: { agent: string; type: string; body: Json; handle: string }[] = []
  const c = new Client({
    async call(cmd: any) {
      if (cmd.op === 'list') return local.load({ devices })
      if (cmd.op === 'settings' || cmd.op === 'metadata') await local.save(cmd)
      if (cmd.op === 'open') return { handle: cmd.device, snapshot: { agents: [agent] } }
      if (cmd.op !== 'request') return {}
      const { type, body } = cmd
      calls.push(cmd)
      if (hooks[type]) return hooks[type](body)
      const id = body.session_id
      switch (type) {
        case 'device.hello': return frame('device.snapshot', { agents: [agent] })
        case 'session.list': return frame('session.snapshot', {
          agent: name, models, projects: [{ id: 'p', name: 'P', can_create: true, ...(kind === 'cli' && { origin: 'cli' }) }],
          sessions: ['s', 'other'].map(id => ({ id, title: id, project: 'p' })),
        })
        case 'session.history': return frame('session.page', { session_id: id, entries: [] })
        case 'session.read': return delta(id, state.turn, state.final)
        case 'model.read': return frame('model.snapshot', {
          session_id: id, model: 'live', effort: 'low', models, revision: 'live', writable: true,
          ...(name === 'codex' && { fast: false }),
        })
        case 'permission.read': return policy(id)
        case 'permission.set': state.mode = body.mode; return policy(id)
        case 'message.steer':
        case 'message.send': return submitted
        default: return unavailable
      }
    },
  })
  t.after(() => c.dispose())
  await c.start()
  const [r, other] = c.all
  const open = async (room: Room) => { c.open(room); await flush() }
  await open(r)
  assert.equal(r.phase, 'running')
  const writes = () => calls.filter(x => !['session.list', 'device.hello', 'session.history', 'session.read', 'model.read', 'permission.read'].includes(x.type))
  const text = (value: string, room = r) => c.store.getState().actions.setDraft(room, value)
  const enqueue = (value: string) => {
    text(value)
    assert.ok(c.canEnqueue(r))
    c.enqueue(r)
    return r.queue.at(-1)!
  }
  const capture = (item?: Queued) => {
    const { turn, version } = r
    return () => c.steer(r, item, turn, version)
  }
  const tick = async (ms: number) => { t.mock.timers.tick(ms); await flush() }
  return { c, r, other, open, text, writes, enqueue, capture, hooks, state, target, agent, tick, calls, local, devices }
}

for (const name of agents) {
  test(name + ' offers the same steering action for a literal path in the draft and queue', async t => {
    const { c, r, text, writes, state } = await setup(t, name)
    const path = '/tmp/Two words/report'
    text(path)
    const view = c.store.getState()
    assert.ok(view.actions.keepCommandText(r, view.draft, r.version))
    const allowed = name === 'codex'
    assert.equal(c.canSteer(r), allowed)
    assert.ok(c.canEnqueue(r))
    c.enqueue(r)
    const item = r.queue[0]
    assert.equal(item.text, path)
    assert.equal(c.canSteer(r, item), allowed)
    assert.equal(await c.steer(r, item), allowed)
    if (!allowed) {
      assert.deepEqual(writes(), [])
      assert.deepEqual(r.queue, [item])
      state.final = true
      await c.read(r)
    }
    assert.deepEqual(writes().map(q => [q.type, q.body.text]), [[allowed ? 'message.steer' : 'message.send', path]])
    assert.deepEqual(r.queue, [])
  })

  test(name + ' accepts only the selected second queue entry and preserves the next model, policy and draft', async t => {
    const { c, r, text, writes, enqueue, capture, target, local, devices } = await setup(t, name)
    assert.equal(c.preferences.midTurn, 'queue')
    const pick = { model: 'next', effort: 'high', ...(name === 'codex' && { fast: true }) }
    await c.choose(r, pick)
    const first = enqueue('first')
    await c.choose(r, { model: 'live', effort: 'high' })
    const second = enqueue('second')
    const third = enqueue('second')
    await c.choose(r, pick)
    const policy = c.permissions.snapshot(r)!
    if (name !== 'agy') assert.ok(await c.permissions.choose(r, policy, target))
    const next = r.nextPermission
    text('  keep me  ')
    const send = capture(second)
    assert.equal(await send(), true)
    assert.equal(await send(), false)
    assert.equal(await c.steer(r, second), false)
    assert.equal(r.queue.length, 2)
    assert.equal(r.queue[0], first)
    assert.equal(r.queue[1], third)
    assert.deepEqual(first.pick, pick)
    assert.equal(r.draft, '  keep me  ')
    assert.equal(r.receiptKey, 'receipt.steered')
    c.change({ midTurn: 'steer' })
    assert.equal(c.store.getState().preferences.midTurn, 'steer')
    assert.equal((await local.load({ devices })).settings.midTurn, 'steer')
    assert.ok(c.canSteer(r))
    const steerDraft = capture()
    assert.equal(await steerDraft(), true)
    text('next draft')
    assert.equal(await steerDraft(), false)
    c.change({ midTurn: 'queue' })
    assert.equal((await local.load({ devices })).settings.midTurn, 'queue')
    assert.equal(r.draft, 'next draft')
    assert.equal(r.nextPermission, next)
    assert.equal(c.permissions.snapshot(r), policy)
    assert.deepEqual(r.pick, pick)
    assert.deepEqual(r.queue, [first, third])
    assert.deepEqual(writes().map(q => [q.agent, q.type, q.body]), ['second', 'keep me'].map(value => [
      name, 'message.steer', { session_id: 's', turn_id: 'T1', text: value },
    ]))
  })

  test(name + ' without a steer offer retains the ordinary queue, with no implicit write on a preference change', async t => {
    const { c, r, text, writes, state } = await setup(t, name, 'unsupported')
    c.change({ midTurn: 'steer' })
    text('later')
    assert.equal(c.canSteer(r), false)
    assert.equal(await c.steer(r), false)
    assert.ok(c.canEnqueue(r))
    c.enqueue(r)
    assert.equal(r.queue[0].text, 'later')
    assert.deepEqual(writes(), [])
    state.final = true
    await c.read(r)
    await c.read(r)
    assert.deepEqual(writes().map(q => [q.type, q.body]), [['message.send', { session_id: 's', text: 'later' }]])
  })

  test(name + ' final frame on steering acknowledgement advances only the untouched queue head once', async t => {
    const { c, r, hooks, writes, enqueue, capture, state, target } = await setup(t, name)
    const pick = { model: 'next', effort: 'high', ...(name === 'codex' && { fast: true }) }
    await c.choose(r, pick)
    enqueue('first')
    const send = capture(enqueue('second'))
    const third = enqueue('third')
    if (name !== 'agy') assert.ok(await c.permissions.choose(r, c.permissions.snapshot(r)!, target))
    hooks['message.steer'] = () => { state.final = true; return submitted }
    assert.equal(await send(), true)
    await c.read(r)
    assert.deepEqual(writes().map(q => [q.type, q.body]), [
      ['message.steer', { session_id: 's', turn_id: 'T1', text: 'second' }],
      ...(name !== 'agy' ? [['permission.set', { session_id: 's', mode: target, revision: 'idle' }]] : []),
      ['message.send', { session_id: 's', text: 'first', ...pick }],
    ])
    assert.deepEqual(r.queue, [third])
    assert.equal(r.phase, 'waiting')
    Object.assign(state, { turn: 'T2', final: false })
    await c.read(r)
    state.final = true
    await c.read(r)
    await c.read(r)
    assert.deepEqual(writes().filter(q => q.type === 'message.send').map(q => q.body.text), ['first', 'third'])
  })
}

for (const gap of ['changed', 'later', 'resync', 'unavailable', 'history']) {
  test('queue remains paused across unrelated turns after ' + gap + ' readback', async t => {
    const { c, r, hooks, writes, enqueue, capture, state } = await setup(t, 'codex')
    const first = enqueue('first')
    const steer = capture(enqueue('second'))
    if (gap === 'changed') state.turn = 'T2'
    if (gap === 'unavailable') hooks['session.read'] = () => unavailable
    if (gap === 'history') {
      state.final = true
      hooks['session.history'] = () => unavailable
    }
    assert.equal(await steer(), true)
    delete hooks['session.read']
    delete hooks['session.history']
    Object.assign(state, { turn: 'T2', final: gap === 'later' })
    if (gap === 'resync' || gap === 'history' || gap === 'unavailable') await c.resync(r)
    else await c.read(r)
    state.final = true
    await c.read(r)
    assert.deepEqual(r.queue, [first])
    assert.equal(r.paused, true)
    assert.deepEqual(writes().map(q => q.type), ['message.steer'])
  })
}

test('an in-flight earlier terminal read and a double tap cannot overwrite a successful steer or duplicate a send', async t => {
  const { c, r, hooks, writes, enqueue, capture, state, tick } = await setup(t, 'codex')
  const first = enqueue('first')
  const steer = capture(enqueue('second'))
  const old = Promise.withResolvers<Json>(), pending = Promise.withResolvers<Json>()
  hooks['session.read'] = () => old.promise
  const read = c.read(r)
  hooks['message.steer'] = () => pending.promise
  const answer = steer()
  assert.equal(await steer(), false)
  old.resolve(delta('s', 'T1', true))
  await read
  assert.equal(r.phase, 'running')
  assert.equal(r.action, 'message.steer')
  await tick(1500)
  delete hooks['session.read']
  pending.resolve(submitted)
  assert.ok(await answer)
  assert.deepEqual(r.queue, [first])
  assert.deepEqual(writes().map(q => q.type), ['message.steer'])
  state.final = true
  await tick(100)
  assert.deepEqual(writes().map(q => q.body.text), ['second', 'first'])
})

for (const reason of ['not_available', 'prompt_not_submitted', 'rejected_or_unknown', 'malformed', 'timeout', 'disconnect']) {
  test(reason + ' preserves the attempted entry and cannot retry it as an ordinary send after a read or reconnect', async t => {
    const { c, r, text, hooks, enqueue, writes, capture, tick, state } = await setup(t, 'cc')
    const first = enqueue('first')
    const second = enqueue('second')
    const send = capture(second)
    text('draft')
    hooks['message.steer'] = () => {
      if (reason === 'timeout' || reason === 'disconnect') throw Error(reason === 'disconnect' ? 'offline' : 'timeout')
      return reason === 'malformed' ? result(true, 'not_available') : result(false, reason)
    }
    assert.equal(await send(), false)
    const refused = ['not_available', 'prompt_not_submitted'].includes(reason)
    assert.equal(!!r.uncertain, !refused)
    if (refused) assert.equal(r.noteKey, 'note.steerRejected')
    if (!c.online) await tick(2100)
    else await c.resync(r)
    assert.equal(c.online, true)
    assert.equal(await send(), false)
    state.final = true
    await c.read(r)
    Object.assign(state, { turn: 'later', final: false })
    await c.read(r)
    state.final = true
    await c.read(r)
    assert.deepEqual(r.queue, [first, second])
    assert.ok(r.paused)
    assert.equal(r.draft, 'draft')
    assert.deepEqual(writes().map(q => [q.type, q.body.text]), [['message.steer', 'second']])
  })
}

test('a stale button cannot target a replacement turn, a later visit, a different room or an edited item', async t => {
  const { c, r, other, open, writes, state, enqueue, capture, text } = await setup(t, 'agy')
  const item = enqueue('queued')
  text('draft')
  const beforeTurn = capture(item), beforeDraft = capture()
  state.turn = 'T2'
  await c.read(r)
  assert.equal(await beforeTurn(), false)
  assert.equal(await beforeDraft(), false)
  const beforeVisit = capture(item)
  await open(other)
  text('other', other)
  assert.equal(await beforeVisit(), false)
  assert.equal(await c.steer(other, item), false)
  await open(r)
  assert.equal(await beforeVisit(), false)
  const beforeEdit = capture(item)
  assert.ok(c.store.getState().actions.editQueued(r, item, 'edited'))
  assert.equal(await beforeEdit(), false)
  assert.deepEqual(writes(), [])
  assert.equal(other.draft, 'other')
  assert.equal(r.draft, 'draft')
  assert.equal(r.queue[0].text, 'edited')
})

test('a late final reply that predates a successful steering command cannot consume the remaining queue', async t => {
  const { c, r, hooks, writes, enqueue, capture } = await setup(t, 'agy')
  const first = enqueue('first')
  const send = capture(enqueue('second'))
  const old = Promise.withResolvers<Json>()
  hooks['session.read'] = () => old.promise
  const stale = c.read(r)
  delete hooks['session.read']
  assert.equal(await send(), true)
  old.resolve(delta('s', 'T1', true))
  await stale
  assert.equal(r.phase, 'running')
  assert.deepEqual(r.queue, [first])
  assert.deepEqual(writes().map(q => q.type), ['message.steer'])
})

test('a draft with an unknown receipt is never silently queued, cleared or retried', async t => {
  const { c, r, hooks, writes, enqueue, capture, text, tick } = await setup(t, 'codex')
  const first = enqueue('unrelated')
  const pick = { model: 'next', effort: 'high', fast: true }
  await c.choose(r, pick)
  c.change({ midTurn: 'steer' })
  text('please preserve')
  const send = capture()
  hooks['message.steer'] = () => result(false, 'rejected_or_unknown')
  assert.equal(await send(), false)
  assert.equal(r.noteKey, 'note.steerUnknown')
  assert.equal(c.canSteer(r), false)
  assert.equal(c.canEnqueue(r), false)
  c.change({ midTurn: 'queue' })
  c.enqueue(r)
  await tick(2500)
  await c.connect()
  assert.equal(await send(), false)
  assert.deepEqual(r.queue, [first])
  assert.equal(r.draft, 'please preserve')
  assert.deepEqual(r.pick, pick)
  assert.ok(r.paused)
  assert.deepEqual(writes().map(q => [q.type, q.body.text]), [['message.steer', 'please preserve']])
})

test('a revoked offer disarms a rendered button without reinterpreting the tap as an enqueue', async t => {
  const { c, r, agent, capture, text, writes } = await setup(t, 'cc')
  c.change({ midTurn: 'steer' })
  text('draft')
  const send = capture()
  agent.capabilities = agent.capabilities.filter(cap => cap !== 'message.steer')
  await c.refresh()
  assert.equal(c.canSteer(r), false)
  assert.equal(await send(), false)
  assert.ok(c.canEnqueue(r))
  assert.equal(r.draft, 'draft')
  assert.deepEqual(r.queue, [])
  assert.deepEqual(writes(), [])
})

test('a delayed success after changing computers cannot consume an identical queue on the new connection', async t => {
  const { c, r, hooks, writes, open, enqueue, capture } = await setup(t, 'codex')
  const old = enqueue('same')
  const gate = Promise.withResolvers<Json>()
  hooks['message.steer'] = () => gate.promise
  const send = capture(old)()
  await c.select(c.desktops[1])
  const other = c.all[0]
  await open(other)
  c.store.getState().actions.setDraft(other, 'same')
  c.enqueue(other)
  gate.resolve(submitted)
  assert.equal(await send, false)
  assert.equal(other.queue[0].text, 'same')
  assert.equal(r.queue[0], old)
  assert.ok(r.paused && r.uncertain)
  assert.equal(other.receiptKey, undefined)
  assert.deepEqual(writes().map(q => [q.handle, q.type]), [['A', 'message.steer']])
})

test('CC CLI offers only the ordinary queue even if the Desktop advertises steering', async t => {
  const { c, r, writes, text } = await setup(t, 'cc', 'cli')
  c.change({ midTurn: 'steer' })
  text('keep')
  assert.equal(c.canSteer(r), false)
  assert.ok(c.canEnqueue(r))
  assert.equal(await c.steer(r), false)
  assert.deepEqual(writes(), [])
})

test('CC does not steer a slash command, oversize text, a pending card or an expired turn', async t => {
  const { c, r, writes, text, hooks, state } = await setup(t, 'cc')
  for (const value of [' /plan', '🙂'.repeat(4097)]) {
    text(value)
    assert.equal(await c.steer(r), false)
    assert.equal(r.draft, value)
  }
  text('keep')
  hooks['session.read'] = () => frame('approval.request', {
    session_id: 's', turn_id: 'T1', approval_id: 'a', instance_id: 'i', call_id: 'c',
  })
  await c.read(r)
  assert.equal(await c.steer(r), false)
  hooks['session.read'] = () => frame('message.delta', { ...delta().body, desktop_approval_pending: true })
  await c.read(r)
  assert.equal(await c.steer(r), false)
  delete hooks['session.read']
  state.final = true
  await c.read(r)
  assert.equal(await c.steer(r), false)
  assert.deepEqual(writes(), [])
  assert.equal(r.draft, 'keep')
})

test('AGY retains the answer and the hint while a later same-turn reply is streaming', async t => {
  const { c, r, hooks, text, writes } = await setup(t, 'agy')
  let fetches = 0
  const prior = [{ role: 'user', step: 10, text: 'question' }, { role: 'assistant', step: 11, text: 'story' },
    { role: 'user', step: 12, text: 'hint' }]
  hooks['session.history'] = () => {
    fetches++
    return frame('session.page', { session_id: r.id, entries: prior, more: false })
  }
  const stream = (step: number, msg: string, offset: number, reset: boolean, final = false) =>
    frame('message.delta', { ...delta(r.id, r.turn, final).body, reset, step, offset, text: msg })
  hooks['session.read'] = () => stream(11, 'story', 5, true)
  await c.read(r)
  const before = fetches
  text('hint')
  hooks['session.read'] = () => stream(13, 'Y', 1, true)
  assert.equal(await c.steer(r), true)
  assert.deepEqual(r.history, prior)
  assert.equal(r.live, 'Y')
  hooks['session.read'] = () => stream(13, 'es', 3, false)
  await c.read(r)
  assert.equal(r.live, 'Yes')
  assert.equal(fetches, before + 1)
  assert.deepEqual(writes().map(w => w.type), ['message.steer'])
  hooks['session.read'] = () => stream(13, '', 3, false, true)
  await c.read(r)
  assert.equal(r.receiptKey, undefined)
})

for (const agent of ['cc', 'codex'] as const) {
  test(agent + ' cursor changes alone do not repeatedly fetch history', async t => {
    const { c, r, hooks, calls } = await setup(t, agent)
    const count = () => calls.filter(w => w.type === 'session.history').length
    const before = count()
    for (const step of [4, 5, 6]) {
      hooks['session.read'] = () => frame('message.delta', {
        ...delta(r.id, r.turn).body, reset: true, step, text: 'more', offset: 4,
      })
      await c.read(r)
    }
    assert.equal(count(), before)
  })
}

import { withSteers, reconcileSteers, previewSteer, finishSteer } from '../src/data/steerEcho.ts'

for (const name of agents) {
  test(name + ' steering immediately echoes on the right, clears the visible draft and reconciles once', async t => {
    const { c, r, text, capture, hooks } = await setup(t, name)
    let resolve!: (v: Json) => void
    hooks['message.steer'] = () => new Promise(done => { resolve = done })
    text('in flight')
    const sent = capture()()
    assert.equal(c.store.getState().draft.text, '')
    assert.equal(r.history.length, 0)
    const pending = withSteers(r.history, r.steers).at(-1)!
    assert.equal(pending.text, 'in flight')
    assert.equal(pending.role, 'user')
    await flush()
    resolve(submitted)
    assert.equal(await sent, true)
    assert.deepEqual(withSteers(r.history, r.steers), [pending])
    hooks['session.history'] = () => frame('session.page', { session_id: r.id, entries: [
      { step: 88, role: 'user', text: 'in flight' },
    ] })
    await c.history(r)
    assert.deepEqual(withSteers(r.history, r.steers).map(m => m.step), [88])
    assert.equal(r.steers?.length, 0)
  })
  test(name + ' rejected direct and queued steers restore their source without a phantom bubble', async t => {
    const { c, r, text, capture, hooks, enqueue } = await setup(t, name)
    const item = enqueue('queued')
    text('unsent draft')
    hooks['message.steer'] = () => unavailable
    const queued = capture(item)()
    assert.deepEqual(c.store.getState().queue?.items, [])
    assert.equal(c.store.getState().draft.text, 'unsent draft')
    assert.equal(withSteers(r.history, r.steers).at(-1)?.text, 'queued')
    assert.equal(await queued, false)
    assert.deepEqual(c.store.getState().queue?.items, [item])
    assert.equal(await capture()(), false)
    assert.equal(c.store.getState().draft.text, 'unsent draft')
    assert.deepEqual(withSteers(r.history, r.steers), [])
  })
}
test('pagination and renumbered history consume repeated steers one at a time', () => {
  const user = (step: number) => ({ step, role: 'user' as const, text: 'same' })
  const r = { history: [user(2)], version: 0 } as Room
  for (let n=0; n<2; n++) {
    r.version++
    finishSteer(r, previewSteer(r, 'same'), true)
  }
  const apply = (steps: number[], older = false) => {
    const old = r.history
    r.history = steps.map(user)
    reconcileSteers(r, old, older)
    return withSteers(r.history, r.steers).map(row => row.step)
  }
  assert.deepEqual(apply([1,2], true), [1,2,-4,-5])
  assert.deepEqual(apply([5,6,7]), [5,6,7,-5])
  assert.deepEqual(apply([5,6,7]), [5,6,7,-5])
  assert.deepEqual(apply([4,5,6,7]), [4,5,6,7])
})

import { liveAfterSteer, turnSections, followsLive } from '../src/ui/turnActivity.ts'

test('CC steers without a live string split tool snapshots and survive old and new history pages', () => {
  const r = { agent:'cc', turn:'t', phase:'running', version:1, live:'', history:[{role:'user',step:0,text:'original'}] } as Room
  const tool = (sequence: number) => ({ sequence, step_id:'cc-'+sequence, session_id:'s', turn_id:'t', type:'tool', tool:'read', status:'completed' } as const)
  r.steps = [tool(2), tool(3)]
  const first = previewSteer(r, 'check')
  finishSteer(r,first,true)
  r.steps = [...r.steps,tool(4)]
  r.version++
  const second = previewSteer(r, 'check')
  finishSteer(r,second,true)
  r.steps = [...r.steps,tool(5)]
  const view = turnSections(r)
  assert.deepEqual(view.before.get(first.entry)?.steps?.map(s=>s.sequence), [2,3])
  assert.deepEqual(view.before.get(second.entry)?.steps?.map(s=>s.sequence), [4])
  assert.deepEqual(view.steps?.map(s=>s.sequence),[5])
  assert.equal(followsLive(first,r),false)
  const prior = r.history
  r.history=[...prior,{step:6,role:'user',text:'check'},{step:8,role:'user',text:'check',steer:{turn:'t',through:5}}]
  reconcileSteers(r,prior,false)
  assert.equal(r.steers?.length,0)
  assert.equal(r.history[1].steer?.through,3)
  assert.equal(r.history[2].steer?.through,5)
  assert.equal(turnSections(r).steps,undefined)
  const confirmed=r.history
  r.history=confirmed.map(({steer,...e})=>e)
  reconcileSteers(r,confirmed,false)
  assert.deepEqual(r.history,confirmed)
})

test('Claude cumulative deltas across two steers never repeat the text already displayed', () => {
  const r = {agent:'cc',turn:'t',phase:'running',version:5,live:'before',history:[]} as Room
  const first=previewSteer(r,'a')
  finishSteer(r,first,true)
  r.version++
  r.live+=' during'
  const second=previewSteer(r,'b')
  finishSteer(r,second,true)
  r.live+=' after'
  const view=turnSections(r)
  assert.equal(view.before.get(first.entry)?.text,'before')
  assert.equal(view.before.get(second.entry)?.text,' during')
  assert.equal(liveAfterSteer(r,view.prefix),' after')
  assert.equal(liveAfterSteer({phase:'completed',live:r.live},view.prefix),r.live)
  const old=r.history
  r.history=[{role:'assistant',text:'before',step:2},{role:'user',text:'a',step:3},
    {role:'assistant',text:' during',step:4},{role:'user',text:'b',step:5}]
  reconcileSteers(r,old,false)
  const persisted=turnSections(r)
  assert.equal(liveAfterSteer(r,persisted.prefix),' after')
  assert.ok([...persisted.before.values()].every(section=>!section.text))
})

test('a Claude steer omitted by the host stays between streamed notes and the final answer', () => {
  const prompt = { role:'user' as const, step:0, text:'original' }
  const r = {agent:'cc',turn:'t',phase:'running',version:4,live:'firstsecond',history:[prompt]} as Room
  const echo = previewSteer(r,'guide')
  finishSteer(r,echo,true)
  const note = (step:number,text:string) => ({ role:'assistant' as const, step, text,
    process:{kind:'note' as const,turn:'cc-0'} })
  const prior = r.history
  r.history=[prompt,note(1,'first'),note(3,'second'),note(6,'after'),
    {role:'assistant',step:7,text:'final',process:{kind:'answer',turn:'cc-0'}}]
  reconcileSteers(r,prior,false)
  const view=turnSections(r)
  assert.deepEqual(withSteers(r.history,r.steers).map(e=>e.text),['original','first','second','guide','after','final'])
  assert.equal(view.before.get(echo.entry)?.text,undefined)
  assert.equal(view.prefix,'firstsecond')
  reconcileSteers(r,r.history,false)
  assert.equal(r.steers?.[0].after,3)
})
