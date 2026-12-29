import assert from 'node:assert/strict'
import { test, type TestContext } from 'node:test'
import { setImmediate as flush } from 'node:timers/promises'
import { Client, type Json, type Room } from '../src/data/client.ts'
import type { PanelItem } from '../src/data/panel.ts'

const frame = (type: string, body: Json) => ({ type, body })
const unavailable = frame('session.result', { accepted: false, code: 'not_available' })
const link = (id: string, attrs: Partial<PanelItem> = {}): PanelItem => ({
  kind: 'side', id: 'panel-' + id, title: 'Panel title', session_id: id, project: 'p', can_open: true, ...attrs,
})

async function rig(t: TestContext, agent = 'codex', project = 'p') {
  t.mock.timers.enable({ apis: ['Date', 'setInterval', 'setTimeout'], now: Date.now() })
  const devices = ['A', 'B'].map(device => ({ device, name: device, pin: 'test', relay: '' }))
  const agents = [{ name: agent, available: true, capabilities: [
    'agent.route', 'session.panel', 'session.list', 'session.read', 'session.history',
    'message.send', 'message.steer', 'message.model', 'session.stop', 'session.stop.all',
    'session.continue', 'approval.decision', 'question.answer', 'session.task', 'attachment.chunks',
    'model.set', 'permission.set', 'session.commands', 'session.file.read',
  ] }]
  const sessions = [{ id: 'root', project, title: 'Parent' }, { id: 'listed', project, title: 'Listed' }]
  const panels: Record<string, PanelItem[]> = {}
  const calls: { type: string; handle: string; agent: string; body: Json }[] = []
  const hooks: {
    panel?: (body: Json) => Promise<Json>
    history?: (body: Json) => Promise<Json>
    read?: (body: Json) => Json
  } = {}
  const c = new Client({
    async call(cmd: any) {
      if (cmd.op === 'list') return { devices }
      if (cmd.op === 'open') return { handle: cmd.device, snapshot: { agents } }
      if (cmd.op !== 'request') return {}
      calls.push(cmd)
      const { type, body } = cmd
      const { session_id } = body
      switch (type) {
        case 'device.hello': return frame('device.snapshot', { agents })
        case 'session.list': return frame('session.snapshot', { agent, sessions })
        case 'session.panel.read': return hooks.panel?.(body) ??
          frame('session.panel', { ...body, items: panels[session_id] ?? [] })
        case 'session.history': return hooks.history?.(body) ?? frame('session.page', {
          session_id, entries: [{ role: 'user', step: body.before ? 1 : 2, text: session_id }], more: !body.before,
        })
        case 'session.read': return hooks.read?.(body) ?? frame('message.delta', {
          session_id, turn_id: 'turn-' + session_id, step: 3, offset: 0, text: '', reset: true,
          state: 'completed', final: true,
        })
        case 'message.send': return frame('session.result', { accepted: true, code: 'submitted' })
        default: return unavailable
      }
    },
  })
  t.after(() => c.dispose())
  await c.start()
  const [root, listed] = c.all
  c.open(root)
  await flush()
  const offer = async (item: PanelItem, source: Room = c.active!) => {
    panels[source.id] = [item]
    await c.panel.read(source)
    const row = c.panel.snapshot(source)?.panel?.items[0]
    assert.ok(row)
    return row
  }
  const open = async (item: PanelItem) => {
    const origin = c.active!
    assert.equal(c.openRelatedSession(await offer(item), origin), true)
    await flush()
    return c.active!
  }
  return { c, root, listed, agents, sessions, panels, calls, hooks, offer, open }
}

for (const agent of ['codex', 'cc']) test(agent + ' sends only to a selected independent chat and returns with both drafts intact', async t => {
  const { c, root, listed, calls, open } = await rig(t, agent)
  const { setDraft } = c.store.getState().actions
  setDraft(root, 'parent draft')
  root.queue = [{ text: 'parent queue' }]
  await c.history(root, 2)
  const previous = root.history
  root.readingOffset = 212
  const item = link('real-id', { kind: agent === 'cc' ? 'child' : 'side', status: 'attached', can_send: true })
  const side = await open(item)
  assert.equal(side.id, 'real-id')
  assert.equal(side.history[0].text, side.id)
  assert.equal(c.relatedSource(side), root)
  assert.equal(c.relatedItem(side)?.status, 'attached')
  assert.equal(c.readOnly(side), false)
  assert.equal(c.canPost(side), true)
  assert.deepEqual(c.all, [root, listed])
  assert.equal(side.draft, '')
  assert.deepEqual(side.queue, [])
  setDraft(root, 'late callback')
  setDraft(side, 'own message')
  await c.send(side)
  const sent = calls.filter(x => x.type === 'message.send')
  assert.deepEqual(sent.map(x => [x.agent, x.body]), [[agent, { session_id: side.id, text: 'own message' }]])
  setDraft(side, 'side draft')
  c.back()
  await flush()
  assert.equal(c.active, root)
  assert.equal(root.draft, 'parent draft')
  assert.equal(root.queue[0].text, 'parent queue')
  assert.equal(root.paused, true)
  assert.equal(root.history, previous)
  assert.equal(root.readingOffset, 212)
  assert.equal(c.canEdit(side), false)
  c.open(side)
  assert.equal(c.active, root)
  assert.equal(await open(item), side)
  assert.equal(side.draft, 'side draft')
  assert.ok(calls.filter(x => x.type === 'session.history' && x.body.session_id === side.id)
    .every(x => !x.body.wake && x.agent === agent))
  c.backToList()
  assert.equal(c.active, undefined)
})

test('agent visits permit history paging only and never wake, poll or control the agent', async t => {
  const { c, root, calls, open } = await rig(t)
  const agent = await open(link('agent-id', { kind: 'agent' }))
  assert.equal(c.store.getState().transcript?.readOnly, true)
  assert.equal(c.readOnly(agent), true)
  assert.equal(agent.loaded, true)
  await c.history(agent, 2)
  assert.equal(agent.history.length, 2)
  await c.read(agent, true)
  await c.history(agent, 0, true)
  t.mock.timers.tick(7000)
  await flush()
  assert.deepEqual(calls.filter(x => x.body.session_id === agent.id).map(x => x.type), [
    'session.history', 'session.history', 'session.history',
  ])
  assert.equal(c.panel.available(agent), false)
  c.back()
  assert.equal(c.active, root)
})

test('a read-only panel offer also restricts a normal catalog row for the whole visit', async t => {
  const { c, listed, calls, open } = await rig(t, 'cc')
  listed.draft = 'preserve me'
  listed.queue = [{ text: 'only when allowed' }]
  const r = await open(link('listed', { kind: 'child' }))
  assert.equal(r, listed)
  assert.equal(c.readOnly(r), true)
  assert.equal(c.canPost(r), false)
  assert.equal(c.canEdit(r), false)
  assert.equal(c.fillDraft(r, 'blocked'), false)
  c.store.getState().actions.setDraft(r, 'blocked')
  assert.equal(c.uploads.supported(r), false)
  for (const key of ['session.stop', 'session.continue', 'message.send', 'message.steer', 'permission.set',
    'approval.decision', 'question.answer', 'session.commands', 'model.set', 'session.file.read'])
    assert.equal(c.capability(r, key), false, key)
  await c.send(r)
  await c.advance(r)
  r.phase = 'running'
  await c.stop(r)
  assert.equal(c.canStopRelated(r), false)
  assert.equal(await c.steer(r), false)
  c.enqueue(r)
  r.phase = 'cancelled'
  await c.resume(r)
  await c.sync(r, true)
  assert.equal(r.draft, 'preserve me')
  assert.deepEqual(r.queue, [{ text: 'only when allowed' }])
  assert.ok(calls.filter(x => x.body.session_id === r.id)
    .every(x => !x.body.wake && ['session.history', 'session.read'].includes(x.type)))
  c.back()
  c.open(listed)
  await flush()
  assert.equal(c.readOnly(r), false)
  assert.equal(c.canEdit(r), true)
})

test('stale, copied, display-only and conflicting project rows cannot select a target', async t => {
  const { c, root, offer, calls } = await rig(t)
  const stale = await offer(link('old'))
  const current = await offer(link('fresh'))
  assert.equal(c.openRelatedSession(stale, root), false)
  assert.equal(c.openRelatedSession({ ...current, can_send: true }, root), false)
  assert.equal(c.openRelatedSession(await offer({ kind: 'task', id: 'task', title: 'Task' }), root), false)
  assert.equal(c.openRelatedSession(await offer(link('listed', { project: 'wrong' })), root), false)
  const old = await offer(link('new', { can_send: true }))
  await c.select(c.desktops[1])
  c.open(c.all[0])
  await flush()
  assert.equal(c.openRelatedSession(old, root), false)
  assert.equal(c.openRelatedSession(old, c.active!), false)
  assert.ok(calls.every(x => !x.body.session_id || x.body.session_id === 'root'))
})

test('on foreground the parent must still offer the exact route before any target read or write', async t => {
  const { c, root, calls, panels, open } = await rig(t, 'cc')
  const r = await open(link('s', { can_send: true }))
  r.draft = 'stays local'
  c.setForeground(false)
  assert.equal(c.readOnly(r), true)
  panels.root = [link('s')]
  calls.length = 0
  c.setForeground(true)
  await flush()
  assert.equal(c.active, r)
  assert.equal(c.readOnly(r), true)
  assert.equal(r.draft, 'stays local')
  assert.equal(calls.find(x => x.body.session_id)?.type, 'session.panel.read')
  await c.send(r)
  assert.ok(!calls.some(x => x.type === 'message.send'))
  panels.root = [link('s', { id: 'different-link', can_send: true })]
  calls.length = 0
  await c.refresh()
  assert.equal(c.active, root)
  assert.equal(c.canPost(r), false)
  assert.ok(!calls.some(x => x.body.session_id === 's'))
})

test('Codex side input requires a fresh exact offer after loading and ignores late responses', async t => {
  const { c, root, calls, offer, hooks } = await rig(t)
  const item = await offer(link('side'))
  const pending = Promise.withResolvers<Json>()
  hooks.panel = () => pending.promise
  assert.equal(c.openRelatedSession(item, root), true)
  const r = c.active!
  await flush()
  assert.equal(c.readOnly(r), true)
  assert.equal(calls.at(-1)?.type, 'session.panel.read')
  pending.resolve(frame('session.panel', { session_id: 'root', project: 'p', items: [link('side', { can_send: true })] }))
  await flush()
  assert.equal(c.canPost(r), true)
  c.back()
  await flush()
  hooks.panel = undefined
  const next = await offer(link('side'))
  const late = Promise.withResolvers<Json>()
  hooks.panel = () => late.promise
  c.openRelatedSession(next, root)
  await flush()
  c.back()
  late.resolve(frame('session.panel', { session_id: 'root', project: 'p', items: [link('side', { can_send: true })] }))
  await flush()
  assert.equal(c.active, root)
  assert.equal(c.canPost(r), false)
})

test('nested links unwind one level at a time, including a general-project parent item', async t => {
  const { c, root, calls, open } = await rig(t, 'cc', '')
  const a = await open(link('a', { project: '@general', can_send: true }))
  const b = await open(link('b', { project: '@general', can_send: true }))
  assert.equal(c.relatedSource(b), a)
  c.back()
  await flush()
  assert.equal(c.active, a)
  assert.equal(await open(link('root', { kind: 'parent', project: '@general', can_send: true })), root)
  assert.ok(calls.filter(x => x.type === 'session.panel.read').every(x => x.body.project === '@general'))
  c.back()
  assert.equal(c.active, undefined)
})

test('a running side chat keeps its own queue and sends steering only to its observed turn', async t => {
  const { c, root, hooks, calls, open } = await rig(t)
  hooks.read = ({ session_id }) => frame('message.delta', {
    session_id, turn_id: 'side-turn', step: 3, offset: 0, text: '', reset: true, state: 'running', final: false,
  })
  const side = await open(link('side', { can_send: true }))
  side.draft = 'queued'
  c.enqueue(side)
  assert.deepEqual(side.queue, [{ text: 'queued', pick: undefined }])
  assert.deepEqual(root.queue, [])
  side.draft = 'steering'
  await c.steer(side)
  assert.deepEqual(calls.find(x => x.type === 'message.steer')?.body, {
    session_id: side.id, turn_id: 'side-turn', text: 'steering',
  })
  c.back()
  assert.equal(side.paused, true)
  assert.equal(root.draft, '')
})

test('a closed preview discards its in-flight page and cannot inject a late history result', async t => {
  const { c, root, offer, hooks } = await rig(t)
  const item = await offer(link('preview', { kind: 'agent' }))
  const page = Promise.withResolvers<Json>()
  hooks.history = () => page.promise
  c.openRelatedSession(item, root)
  const preview = c.active!
  c.back()
  page.resolve(frame('session.page', {
    session_id: preview.id, entries: [{ step: 1, text: 'late', role: 'assistant' }],
  }))
  await flush()
  assert.deepEqual(preview.history, [])
  assert.equal(c.active, root)
  assert.equal(root.history[0].text, root.id)
  hooks.history = async () => unavailable
  const again = await offer(link('preview', { kind: 'agent' }))
  c.openRelatedSession(again, root)
  await flush()
  assert.equal(preview.noteKey, 'note.stateUnavailable')
})

test('losing the root binding or routed capability blocks even a cached child without reusing its offer', async t => {
  for (const change of ['project', 'route'] as const) await t.test(change, async ctx => {
    const { c, calls, agents, sessions, open } = await rig(ctx, 'cc')
    const side = await open(link('hidden', { can_send: true }))
    side.draft = 'private'
    assert.ok(!c.current!.trail?.[side.key])
    if (change === 'project') sessions[0] = { ...sessions[0], project: 'elsewhere' }
    else agents[0].capabilities = agents[0].capabilities.filter(s => s !== 'agent.route')
    calls.length = 0
    await c.refresh()
    assert.notEqual(c.active, side)
    assert.equal(c.canEdit(side), false)
    c.open(side)
    await c.send(side)
    assert.ok(!calls.some(x => x.type === 'session.panel.read' || x.body.session_id === side.id))
  })
})

test('a read-only parent item cannot restore write access and the restriction ends on leaving the visit', async t => {
  const { c, root, open } = await rig(t, 'agy')
  await open(link('side'))
  assert.equal(await open(link('root', { kind: 'parent' })), root)
  assert.equal(c.readOnly(root), true)
  assert.equal(c.canPost(root), false)
  c.back()
  c.open(root)
  await flush()
  assert.equal(c.canPost(root), true)
})

test('same-link authorization checks preserve every draft edit and hold writes until revalidated', async t => {
  const { c, root, open, calls, hooks } = await rig(t)
  const item = link('side', { can_send: true })
  const side = await open(item)
  const { setDraft } = c.store.getState().actions
  setDraft(side, 'original')
  const next = Promise.withResolvers<Json>()
  hooks.panel = () => next.promise
  const refresh = c.refresh()
  await flush()
  assert.equal(c.store.getState().transcript?.checkingRelated, true)
  assert.equal(c.store.getState().transcript?.readOnly, false)
  assert.equal(c.canEdit(side), true)
  setDraft(side, 'original first')
  setDraft(side, 'original first and second edit')
  assert.equal(side.draft, 'original first and second edit')
  assert.equal(c.canPost(side), false)
  await c.send(side)
  assert.ok(!calls.some(x => x.type === 'message.send'))
  next.resolve(frame('session.panel', { session_id: root.id, project: root.project, items: [item] }))
  await refresh
  assert.equal(c.active, side)
  assert.equal(c.store.getState().draft.text, 'original first and second edit')
  assert.equal(c.store.getState().transcript?.checkingRelated, false)
  assert.equal(c.canPost(side), true)
  assert.ok(!calls.some(x => x.type === 'message.send'))
})

for (const kind of ['fork', 'parent'] as const) test('Codex ' + kind + ' can gain input only from a matching fresh offer', async t => {
  const { c, root, offer, panels, calls } = await rig(t)
  const item = await offer(link('other', { kind }))
  panels.root = [{ ...item, can_send: true }]
  c.openRelatedSession(item, root)
  assert.equal(c.readOnly(c.active!), true)
  await flush()
  assert.equal(c.canPost(c.active!), true)
  await c.sync(c.active!)
  assert.equal(calls.filter(x => x.type === 'session.panel.read').length, 2)
})

test('an incomplete optional input probe leaves a read-only chat intact, a changed target closes it', async t => {
  const { c, root, offer, hooks } = await rig(t)
  const row = await offer(link('other'))
  hooks.panel = async body => frame('session.panel', { ...body, incomplete: true, items: [] })
  c.openRelatedSession(row, root)
  await flush()
  assert.equal(c.active!.id, 'other')
  assert.equal(c.readOnly(c.active!), true)
  c.back()
  await flush()
  hooks.panel = undefined
  const second = await offer(row)
  hooks.panel = async body => frame('session.panel', { ...body, items: [
    { ...row, session_id: 'another', can_send: true },
  ] })
  c.openRelatedSession(second, root)
  await flush()
  assert.equal(c.active, root)
})

for (const kind of ['side', 'child'] as const) {
  test('explicitly opening a dormant Claude ' + kind + ' wakes only that ID and rechecks its own input grant', async t => {
    const { c, calls, offer, hooks, root } = await rig(t, 'cc')
    calls.length = 0 // exclude the explicit open of the root chat in rig()
    const item = await offer(link(kind, { kind, status: 'notLoaded' }))
    assert.ok(!calls.some(x => x.body.wake))
    const pending = Promise.withResolvers<Json>()
    hooks.panel = () => pending.promise
    assert.ok(c.openRelatedSession(item, root))
    await flush()
    assert.deepEqual(calls.filter(x => x.body.wake).map(x => x.body.session_id), [kind])
    assert.ok(!c.all.some(row => row.id === kind))
    assert.equal(c.readOnly(c.active!), true)
    pending.resolve(frame('session.panel', { session_id: 'root', project: 'p', items: [link(kind, { kind, can_send: true })] }))
    await flush()
    assert.equal(c.canPost(c.active!), true)
    assert.equal(calls.filter(x => x.body.wake).length, 1)
    assert.ok(!c.all.some(row => row.id === kind))
    assert.ok(!c.recent.some(row => row.id === kind))
    c.back()
    assert.equal(c.active, root)
  })
}
