import assert from 'node:assert/strict'
import { test, type TestContext } from 'node:test'
import { setImmediate as flush } from 'node:timers/promises'
import { Client, type Json, type Room } from '../src/data/client.ts'

async function setup(t: TestContext, name = 'codex', project = 'code') {
  t.mock.timers.enable({ apis: ['setInterval', 'setTimeout'] })
  const agent = { name, available: true, capabilities: [
    'session.list', 'session.read', 'session.history', 'agent.route', 'message.send', 'message.steer', 'session.predict',
  ] }
  const target = { session_id: 'one', project: project || '@general', turn_id: 'T1' }
  const suggestion = (extra: Json = {}) => ({
    type: 'session.prediction', body: { ...target, text: 'Add a test for that.', ...extra },
  })
  const calls: Json[] = []
  const hooks = {
    turn_id: 'T1',
    state: 'completed',
    predict: async (body: Json): Promise<Json> => suggestion(body),
    history: async (session_id: string): Promise<Json> => ({ type: 'session.page', body: {
      session_id, entries: [{ role: 'assistant', text: 'Done.', step: 1 }],
    } }),
  }
  const c = new Client({
    async call(cmd: any) {
      if (cmd.op === 'list') return { devices: [{ device: 'A', name: 'Desktop', pin: 'test', relay: '' }] }
      if (cmd.op === 'open') return { handle: 'H', snapshot: { agents: [agent] } }
      if (cmd.op !== 'request') return {}
      const session_id = cmd.body.session_id
      if (cmd.type === 'device.hello') return { type: 'device.snapshot', body: { agents: [agent] } }
      if (cmd.type === 'session.list') return { type: 'session.snapshot', body: {
        agent: name, projects: [{ id: project, name: 'Code', can_create: true }],
        sessions: ['one', 'other'].map(id => ({ id, title: id, project })),
      } }
      if (cmd.type === 'session.history') return hooks.history(session_id)
      if (cmd.type === 'session.read') return { type: 'message.delta', body: {
        session_id, turn_id: hooks.turn_id, state: hooks.state, final: hooks.state !== 'running',
        step: 1, offset: 0, text: '',
      } }
      calls.push(cmd)
      return cmd.type === 'session.predict' ? hooks.predict(cmd.body) : { type: 'session.result', body: { accepted: true, code: 'submitted' } }
    },
  })
  t.after(() => c.dispose())
  await c.start()
  const [r, other] = c.all
  c.open(r)
  await flush()
  const p = c.prediction
  const confirm = () => {
    p.open(r, r.turn, r.version)
    const prompt = p.view(r)
    assert.ok(prompt?.state === 'confirm')
    return prompt
  }
  const edit = (value: string) => c.store.getState().actions.setDraft(r, value)
  const read = async (turn: string, state: string, force = false) => {
    hooks.turn_id = turn
    hooks.state = state
    await c.read(r, force)
    await flush()
  }
  const predictions = () => calls.filter(x => x.type === 'session.predict').map(x => (x.body as Json).turn_id)
  return { c, r, other, p, target, calls, hooks, confirm, edit, suggestion, read, predictions }
}

for (const name of ['codex', 'cc']) {
  test(name + ' predicts only after confirmation and inserts a held draft without sending', async t => {
    const { c, r, p, calls, confirm, target, edit } = await setup(t, name, name === 'cc' ? '' : 'code')
    assert.equal(p.view(r)?.state, 'offer')
    const states: (string | undefined)[] = []
    const unsubscribe = c.store.subscribe(() => p.view(r)?.state, value => states.push(value))
    const cancelled = confirm()
    p.dismiss(r, cancelled)
    await p.generate(r, cancelled)
    const yes = confirm()
    assert.deepEqual(calls, [])
    const history = r.history
    const request = p.generate(r, yes)
    assert.equal(p.view(r)?.state, 'loading')
    await p.generate(r, yes)
    await request
    assert.deepEqual(calls, [{ op: 'request', handle: 'H', type: 'session.predict', agent: name, body: target }])
    const ready = p.view(r)
    assert.ok(ready?.state === 'ready')
    c.emit()
    assert.equal(p.view(r), ready)
    assert.equal(c.store.getState().draft.hasText, false)
    assert.equal(r.draft, '')
    assert.equal(r.history, history)
    assert.equal(p.fill(r, { ...ready, text: 'changed' }), false)
    assert.ok(p.fill(r, ready))
    assert.equal(p.fill(r, ready), false)
    unsubscribe()
    assert.deepEqual(states, ['confirm', 'offer', 'confirm', 'loading', 'ready', undefined])
    assert.equal(r.draft, 'Add a test for that.')
    assert.ok(r.heldDraft)
    assert.ok(c.canPost(r))
    assert.equal(p.view(r), undefined)
    r.phase = 'running'
    r.turn = 'T2'
    assert.equal(c.canEnqueue(r), false)
    assert.equal(c.canSteer(r), false)
    assert.equal(await c.steer(r), false)
    c.enqueue(r)
    assert.deepEqual(r.queue, [])
    edit('My own reply')
    assert.equal(r.draft, 'My own reply')
    assert.equal(calls.length, 1)
  })
}

test('missing capabilities, read-only rooms, nonterminal turns and occupied composers have no prediction action', async t => {
  const { c, r, p, calls } = await setup(t)
  const blocked = (room: Room) => {
    assert.equal(p.view(room), undefined)
    p.open(room, room.turn, room.version)
    assert.equal(p.view(room), undefined)
  }
  const caps = c.groups[0].capabilities
  for (const key of ['session.predict', 'agent.route', 'message.send', 'session.read']) {
    c.groups[0].capabilities = caps.filter(x => x !== key)
    blocked(r)
  }
  c.groups[0].capabilities = caps
  for (const patch of [
    ...['unknown', 'running', 'pending', 'waiting', 'failed', 'cancelled'].map(phase => ({ phase })),
    { loaded: false }, { id: '' }, { turn: '' }, { turn: 'idle' }, { turn: ' ' }, { turn: 't'.repeat(257) },
    { draft: ' ' }, { draft: '/' }, { heldDraft: true }, { attachments: [{}] }, { upload: {} }, { picking: true },
    { question: {} }, { pending: {} }, { queue: [{ text: 'next' }] }, { outgoing: 'posted' },
    { sendingDraft: true }, { uncertain: true }, { action: 'session.stop' }, { historyRequest: { before: 0 } },
    { expiredApprovalTurn: r.turn }, { desktopApprovalTurn: r.turn },
  ]) {
    const key = Object.keys(patch)[0] as keyof Room
    const prior = r[key]
    Object.assign(r, patch)
    blocked(r)
    Object.assign(r, { [key]: prior })
  }
  assert.equal(p.view(r)?.state, 'offer')
  t.mock.method(c, 'readOnly', () => true)
  blocked(r)
  assert.deepEqual(calls, [])
})

test('a host advertising prediction for Antigravity cannot enable it', async t => {
  const { p, r, calls } = await setup(t, 'agy')
  p.open(r, r.turn, r.version)
  assert.equal(p.view(r), undefined)
  assert.deepEqual(calls, [])
})

test('a late result cannot replace input even after erasing, restarting a turn or returning to the same room', async t => {
  const { c, r, other, p, calls, hooks, confirm, edit, suggestion } = await setup(t)
  for (const invalidate of [
    () => { edit('拼'); edit('') },
    () => p.dismiss(r), // Native key event before the first composing text change.
    () => { r.picking = true; c.emit(); r.picking = false; c.emit() },
    () => { r.phase = 'running'; c.emit(); r.phase = 'completed'; c.emit() },
    () => { r.turn = 'T2'; c.emit(); r.turn = 'T1'; c.emit() },
    async () => { c.open(other); await flush(); c.open(r); await flush() },
  ]) {
    const delayed = Promise.withResolvers<Json>()
    hooks.predict = () => delayed.promise
    const pending = p.generate(r, confirm())
    await invalidate()
    p.open(r, r.turn, r.version)
    assert.equal(p.view(r), undefined)
    delayed.resolve(suggestion())
    await pending
    assert.equal(p.view(r)?.state, 'offer')
    assert.equal(r.draft, '')
    assert.equal(other.draft, '')
  }
  assert.equal(calls.length, 6)
})

test('stale confirmations, old buttons and lost capabilities cannot generate or fill', async t => {
  const { c, r, p, confirm, calls, edit } = await setup(t)
  const dialog = confirm()
  edit('message')
  edit('')
  await p.generate(r, dialog)
  p.open(r, 'older', r.version)
  p.open(r, r.turn, r.version - 1)
  assert.equal(p.view(r)?.state, 'offer')
  assert.deepEqual(calls, [])
  for (const invalidate of [
    () => { edit('change'); edit('') },
    () => { r.version++ },
    () => { r.turn = 'different' },
    () => { c.groups[0].capabilities = ['agent.route', 'message.send', 'session.read'] },
  ]) {
    await p.generate(r, confirm())
    const ready = p.view(r)
    assert.ok(ready?.state === 'ready')
    invalidate()
    assert.equal(p.fill(r, ready), false)
    assert.equal(r.draft, '')
    r.turn = 'T1'
    c.emit()
  }
})

test('the previous connection cannot overwrite a newer suggestion for the same turn', async t => {
  const { c, r, p, hooks, confirm, suggestion } = await setup(t)
  const delayed = Promise.withResolvers<Json>()
  hooks.predict = () => delayed.promise
  const pending = p.generate(r, confirm())
  c.setForeground(false)
  assert.equal(p.view(r), undefined)
  c.setForeground(true)
  await flush()
  hooks.predict = async () => suggestion({ text: 'New' })
  await p.generate(r, confirm())
  delayed.resolve(suggestion({ text: 'Old' }))
  await pending
  assert.deepEqual(p.view(r), { state: 'ready', text: 'New' })
})

test('reject wrong targets, control characters, slash commands, invalid lengths and transport failures', async t => {
  const { r, p, hooks, confirm, suggestion } = await setup(t)
  for (const reply of [
    { type: 'session.result', body: { accepted: false, code: 'not_available' } },
    suggestion({ session_id: 'other' }), suggestion({ project: 'other' }), suggestion({ turn_id: 'other' }),
    ...[false, ' ', '  /compact', '/review', '／compact', 'two\nlines', 'x\u2028y', 'x\u202ey', '🙂'.repeat(129)]
      .map(text => suggestion({ text })),
  ]) {
    hooks.predict = async () => reply
    await p.generate(r, confirm())
    const view = p.view(r)
    assert.ok(view?.state === 'unavailable')
    assert.equal(p.fill(r, view), false)
    assert.equal(r.draft, '')
    p.dismiss(r, view)
  }
  hooks.predict = async () => suggestion({ text: undefined })
  await p.generate(r, confirm())
  assert.equal(p.view(r)?.state, 'empty')
  p.dismiss(r)
  hooks.predict = async () => suggestion({ text: '🙂'.repeat(128) })
  await p.generate(r, confirm())
  assert.equal(p.view(r)?.state, 'ready')
  p.dismiss(r)
  hooks.predict = async () => { throw Error('offline') }
  await p.generate(r, confirm())
  assert.equal(p.view(r), undefined)
  assert.equal(r.draft, '')
  assert.equal(r.uncertain, undefined)
})

for (const name of ['codex', 'cc']) {
  test(name + ' only auto-suggests once per new observed turn after explicit consent', async t => {
    const { c, r, p, read, confirm, predictions, calls } = await setup(t, name)
    assert.equal(p.automatic(r), false)
    const cancelled = confirm()
    p.dismiss(r, cancelled)
    assert.equal(p.setAutomatic(r, cancelled, true), false)
    await read('before', 'running')
    await read('before', 'completed')
    assert.deepEqual(predictions(), [])
    assert.ok(p.setAutomatic(r, confirm(), true))
    assert.equal(p.automatic(r), true)
    assert.deepEqual(predictions(), [])
    for (const turn of ['T1', 'before']) {
      await read(turn, 'running')
      await read(turn, 'completed')
    }
    await read('skipped', 'completed')
    await read('cancelled', 'running')
    await read('cancelled', 'cancelled')
    await read('failed', 'running')
    await read('failed', 'failed')
    assert.deepEqual(predictions(), [])
    for (const turn of ['new', 'newer']) {
      await read(turn, 'running')
      await read(turn, 'running')
      await read(turn, 'completed')
      assert.equal(p.view(r)?.state, 'ready')
      assert.equal(c.store.getState().draft.hasText, false)
      p.dismiss(r)
      await read(turn, 'completed')
      await read(turn, 'running')
      await read(turn, 'completed')
    }
    assert.deepEqual(predictions(), ['new', 'newer'])
    assert.ok(p.setAutomatic(r, confirm(), false))
    await read('later', 'running')
    await read('later', 'completed')
    assert.equal(p.automatic(r), false)
    assert.deepEqual(predictions(), ['new', 'newer'])
    assert.equal(calls.length, 2)
  })
}

test('automatic requests wait for final history and do not catch up after edits, errors or disabling', async t => {
  const { c, r, p, read, hooks, confirm, edit, predictions } = await setup(t)
  assert.ok(p.setAutomatic(r, confirm(), true))
  const history = hooks.history
  for (const turn of ['edited', 'key', 'error', 'ready', 'disabled']) {
    await read(turn, 'running')
    const delayed = Promise.withResolvers<Json>()
    hooks.history = () => delayed.promise
    const completed = read(turn, 'completed')
    await flush()
    assert.ok(r.historyRequest)
    assert.deepEqual(predictions(), turn === 'disabled' ? ['ready'] : [])
    if (turn === 'edited') { edit('typing'); edit('') }
    if (turn === 'key') p.dismiss(r)
    if (turn === 'disabled') p.stopAutomatic(r)
    hooks.history = history
    delayed.resolve(turn === 'error' ? { type: 'session.result', body: { accepted: false } } : await history(r.id))
    await completed
    assert.deepEqual(predictions(), ['ready', 'disabled'].includes(turn) ? ['ready'] : [])
    if (turn === 'error') await c.history(r)
  }
})

test('normal sends retain consent but a running state from outside the live read path cannot authorize a call', async t => {
  const { c, r, p, read, hooks, confirm, edit, predictions, calls } = await setup(t)
  assert.ok(p.setAutomatic(r, confirm(), true))
  r.turn = 'restored'
  r.phase = 'running'
  c.emit()
  await read('restored', 'completed')
  assert.deepEqual(predictions(), [])
  edit('Review this')
  hooks.turn_id = 'new'
  hooks.state = 'running'
  // A host can publish the submitted prompt in history only at completion.
  hooks.history = async session_id => ({ type: 'session.page', body: {
    session_id, entries: hooks.state === 'running' ? [] : [
      { role: 'user', text: 'Review this', step: 2 }, { role: 'assistant', text: 'Done.', step: 3 },
    ],
  } })
  await c.send(r)
  assert.equal(r.phase, 'running')
  assert.equal(r.outgoing, 'Review this')
  assert.equal(p.automatic(r), true)
  await read('new', 'completed')
  assert.equal(r.outgoing, undefined)
  assert.deepEqual(calls.map(x => x.type), ['message.send', 'session.predict'])
  assert.deepEqual(predictions(), ['new'])
  assert.equal(p.view(r)?.state, 'ready')
  assert.equal(r.draft, '')
})

test('queued delivery takes precedence and a later empty draft does not trigger a skipped turn', async t => {
  const { c, r, p, read, confirm, edit, predictions, calls } = await setup(t)
  assert.ok(p.setAutomatic(r, confirm(), true))
  await read('draft', 'running')
  edit(' ')
  await read('draft', 'completed')
  edit('')
  await read('draft', 'completed')
  await read('file', 'running')
  r.picking = true
  await read('file', 'completed')
  r.picking = false
  await read('file', 'completed')
  await read('queue', 'running')
  edit('Next')
  c.enqueue(r)
  assert.equal(r.queue.length, 1)
  await read('queue', 'completed')
  assert.deepEqual(predictions(), [])
  assert.deepEqual(calls.map(x => x.type), ['message.send'])
  assert.equal(r.queue.length, 0)
})

test('switching off during a request discards the result and cannot retry the same turn', async t => {
  const { r, p, read, hooks, confirm, predictions, suggestion } = await setup(t)
  const delayed = Promise.withResolvers<Json>()
  hooks.predict = () => delayed.promise
  assert.ok(p.setAutomatic(r, confirm(), true))
  await read('new', 'running')
  await read('new', 'completed')
  assert.equal(p.view(r)?.state, 'loading')
  p.stopAutomatic(r)
  delayed.resolve(suggestion({ turn_id: 'new' }))
  await flush()
  assert.equal(p.view(r)?.state, 'offer')
  assert.equal(r.draft, '')
  assert.ok(p.setAutomatic(r, confirm(), true))
  await read('new', 'running')
  await read('new', 'completed')
  await read('off', 'running')
  p.stopAutomatic(r)
  await read('off', 'completed')
  assert.deepEqual(predictions(), ['new'])
})

test('refreshes, re-entry and reconnects never generate, and leaving forgets consent', async t => {
  const { c, r, p, other, read, confirm, predictions } = await setup(t)
  assert.ok(p.setAutomatic(r, confirm(), true))
  await read('remote', 'running', true)
  await read('remote', 'completed')
  await read('refresh', 'running')
  await c.sync(r)
  await read('refresh', 'completed')
  assert.deepEqual(predictions(), [])
  await read('switch', 'running')
  c.open(other)
  await flush()
  c.open(r)
  await flush()
  assert.equal(p.automatic(r), false)
  await read('switch', 'completed')
  assert.ok(p.setAutomatic(r, confirm(), true))
  await read('background', 'running')
  c.setForeground(false)
  assert.equal(p.automatic(r), false)
  c.setForeground(true)
  await flush()
  assert.equal(p.automatic(r), false)
  await read('background', 'completed')
  await read('later', 'running')
  await read('later', 'completed')
  assert.deepEqual(predictions(), [])
})
