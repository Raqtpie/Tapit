import assert from 'node:assert/strict'
import { test, type TestContext } from 'node:test'
import { setImmediate as flush } from 'node:timers/promises'
import { Client, type Json } from '../src/data/client.ts'

async function setup(t: TestContext, name = 'codex', project = 'code') {
  t.mock.timers.enable({ apis: ['setInterval', 'setTimeout'] })
  const agent = { name, available: true, capabilities: [
    'session.list', 'session.read', 'session.history', 'agent.route', 'message.send', 'message.steer', 'session.prompt-suggestion',
  ] }
  const calls: Json[] = []
  const hooks = {
    turn_id: 'T1',
    state: 'completed',
    hint: undefined as string | undefined,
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
        step: 1, offset: 0, text: '', prompt_suggestion: hooks.hint,
      } }
      calls.push(cmd)
      return { type: 'session.result', body: { accepted: true, code: 'submitted' } }
    },
  })
  t.after(() => c.dispose())
  await c.start()
  const [r, other] = c.all
  c.open(r)
  await flush()
  const read = async (hint?: string, turn = 'T1', state = 'completed') => {
    hooks.hint = hint
    hooks.turn_id = turn
    hooks.state = state
    await c.read(r)
    await flush()
    return c.promptHint.view(r)
  }
  const edit = (value: string) => c.store.getState().actions.setDraft(r, value)
  return { c, r, other, read, edit, calls, agent, hooks }
}

const hint = '请补一个回归测试'

for (const name of ['codex', 'cc']) {
  test(name + ' is quiet until an existing native hint is delivered, and inserts without sending', async t => {
    const { c, r, read, edit, calls } = await setup(t, name, name === 'cc' ? '' : 'code')
    assert.equal(c.promptHint.view(r), undefined)
    assert.equal(await read(), undefined)
    const history = r.history
    const states: (string | undefined)[] = []
    const unsubscribe = c.store.subscribe(() => c.promptHint.view(r)?.text, text => states.push(text))
    const ready = await read(hint)
    assert.ok(ready)
    assert.equal(ready.text, hint)
    assert.equal(await read(hint), ready)
    assert.equal(r.draft, '')
    assert.equal(c.store.getState().draft.hasText, false)
    assert.equal(history, r.history)
    assert.equal(c.promptHint.fill(r, { ...ready, text: 'changed' }), false)
    assert.equal(c.promptHint.fill(r, ready), true)
    assert.equal(c.promptHint.fill(r, ready), false)
    unsubscribe()
    assert.deepEqual(states, [hint, undefined])
    assert.equal(r.draft, hint)
    assert.ok(r.heldDraft)
    assert.equal(c.promptHint.view(r), undefined)
    r.phase = 'running'
    r.turn = 'T2'
    assert.equal(c.canEnqueue(r), false)
    assert.equal(c.canSteer(r), false)
    assert.equal(await c.steer(r), false)
    c.enqueue(r)
    assert.deepEqual(r.queue, [])
    edit('My own reply')
    assert.equal(r.draft, 'My own reply')
    assert.deepEqual(calls, [])
  })

  test(name + ' drops a withdrawn, replaced or dismissed hint on identical history cursors', async t => {
    const { c, r, read, calls } = await setup(t, name)
    const first = await read(hint)
    assert.ok(first)
    const replacement = await read('检查一下布局')
    assert.ok(replacement)
    assert.equal(c.promptHint.fill(r, first), false)
    assert.equal(await read(), undefined)
    assert.equal(c.promptHint.fill(r, replacement), false)
    const next = await read(hint)
    assert.ok(next)
    c.promptHint.dismiss(r, next)
    assert.equal(await read(hint), undefined)
    assert.equal(await read(hint, 'T2', 'running'), undefined)
    assert.equal((await read(hint, 'T2'))?.text, hint)
    assert.equal(await read(hint, 'T3', 'failed'), undefined)
    assert.deepEqual(calls, [])
  })

  test(name + ' ignores a delayed insert after typing, switching conversations or losing the host', async t => {
    const { c, r, other, read, edit, calls } = await setup(t, name)
    const ready = await read(hint)
    assert.ok(ready)
    edit('mine')
    assert.equal(c.promptHint.view(r), undefined)
    assert.equal(await read(hint), undefined)
    edit('')
    assert.equal(await read(hint), undefined)
    assert.equal(c.promptHint.fill(r, ready), false)
    const next = await read(hint, 'T2')
    assert.ok(next)
    c.open(other)
    assert.equal(c.promptHint.fill(r, next), false)
    assert.equal(c.promptHint.view(r), undefined)
    await flush()
    c.setForeground(false)
    assert.equal(c.promptHint.view(other), undefined)
    assert.deepEqual(calls, [])
  })

  test(name + ' never refreshes a hint expiry on repeated reads', async t => {
    const { c, r, read, calls } = await setup(t, name)
    const ready = await read(hint)
    assert.ok(ready)
    t.mock.timers.tick(20000)
    await flush()
    assert.equal(await read(hint), ready)
    t.mock.timers.tick(10001)
    await flush()
    assert.equal(c.promptHint.view(r), undefined)
    assert.equal(await read(hint), undefined)
    assert.deepEqual(calls, [])
  })
}

test('AGY ignores a stray hint even if the capability was advertised', async t => {
  const agy = await setup(t, 'agy')
  assert.equal(await agy.read(hint), undefined)
  assert.deepEqual(agy.calls, [])
})

test('only a negotiated, safe single-line hint can appear in a writable empty composer', async t => {
  const { c, r, read, calls } = await setup(t)
  for (const text of ['', ' ', '/compact', '／compact', '!cmd', 'a\nb', 'a\u2028b', 'abc\u202d', '文'.repeat(171)]) {
    assert.equal(await read(text), undefined)
  }
  assert.equal(await read(hint, 'idle'), undefined)
  const ready = await read(hint)
  assert.ok(ready)
  const group = c.groups[0]
  group.capabilities = group.capabilities.filter(x => x !== 'session.prompt-suggestion')
  assert.equal(c.promptHint.fill(r, ready), false)
  assert.equal(await read(hint), undefined)
  assert.deepEqual(calls, [])
})
