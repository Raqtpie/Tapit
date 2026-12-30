import assert from 'node:assert/strict'
import { test, type TestContext } from 'node:test'
import { setImmediate as flush } from 'node:timers/promises'
import { Client, type Json, type Room } from '../src/data/client.ts'
import { projectRows } from '../src/data/projects.ts'

const frame = (type: string, body: Json) => ({ type, body })
const unavailable = frame('session.result', { accepted: false, code: 'not_available' })
const projects = [{ id: 'p', name: 'Project', can_create: true }, { id: 'e', name: 'Empty', can_create: true }]
const page = (ids: string[], more = false, scope = projects, agent = 'codex') => frame('session.snapshot', {
  agent, more, projects: scope,
  sessions: ids.map(id => ({ id, title: id, project: 'p' })),
})
const delta = (id: string, text: string, offset: number, final = false, turn = 'one') =>
  frame('message.delta', {
    session_id: id, turn_id: turn, step: 1, offset, text, reset: false,
    state: final ? 'completed' : 'running', final,
  })

function rig(t: TestContext, name = 'codex') {
  t.mock.timers.enable({ apis: ['Date', 'setInterval', 'setTimeout'], now: Date.now() })
  const agents = [{ name, available: true, capabilities: [
    'session.list', 'session.history', 'session.read', 'session.start', 'message.send', 'model.read', 'permission.read',
  ] }]
  const devices = ['A', 'B'].map(device => ({ device, name: device, pin: 'test', relay: '' }))
  const calls: { type: string; handle: string; at: number; body: Json }[] = []
  const hooks: {
    list: (offset: number, handle: string, agent: string) => Json | Promise<Json>
    read: (id: string, offset: number) => Json | Promise<Json>
    history: (id: string) => Json | Promise<Json>
  } = {
    list: () => page(['a', 'b'], false, projects, name),
    read: id => delta(id, 'ready', 5, true),
    history: id => frame('session.page', { session_id: id, entries: [] }),
  }
  const c = new Client({
    async call(cmd: any) {
      if (cmd.op === 'list') return { devices }
      if (cmd.op === 'open') return { handle: cmd.device, snapshot: { agents } }
      if (cmd.op !== 'request') return {}
      const { type, handle, body } = cmd
      calls.push({ type, handle, body, at: Date.now() })
      switch (type) {
        case 'device.hello': return frame('device.snapshot', { agents })
        case 'session.list': return hooks.list(body.offset, handle, body.agent)
        case 'session.history': return hooks.history(body.session_id)
        case 'session.read': return hooks.read(body.session_id, body.offset)
        case 'message.send': return frame('session.result', { accepted: true, code: 'submitted' })
        default: return unavailable
      }
    },
  })
  t.after(() => c.dispose())
  const tick = async (ms: number) => { t.mock.timers.tick(ms); await flush() }
  const requests = (type: string) => calls.filter(x => x.type === type)
  const offsets = () => requests('session.list').map(x => x.body.offset)
  const open = async (r: Room) => { c.open(r); await flush() }
  return { c, agents, hooks, tick, requests, offsets, open }
}

for (const agent of ['cc', 'codex', 'agy']) test(agent + ' serializes stream reads 100ms after each reply, independent of RTT and heartbeat', async t => {
  const { c, hooks, tick, requests, open } = rig(t, agent)
  const telemetry = t.mock.method(c, 'refreshTelemetry')
  hooks.read = id => delta(id, '💡中', 2)
  await c.start()
  const r = c.all[0]
  await open(r)
  assert.equal(telemetry.mock.calls.at(-1)?.arguments[1], true)
  let final = false
  hooks.read = (id, offset) => new Promise<Json>(resolve => {
    setTimeout(() => resolve(delta(id, final ? '文' : '', offset + (final ? 1 : 0), final)), 160)
  })
  const reads = () => requests('session.read')
  for (let i = 0; i < 10; ++i) {
    const replied = Date.now()
    await tick(99)
    assert.equal(reads().length, i + 1)
    await tick(1)
    assert.equal(reads().at(-1)?.at, replied + 100)
    assert.equal(reads().at(-1)?.body.offset, 2)
    await tick(159)
    assert.equal(reads().length, i + 2)
    await tick(1)
    assert.equal(telemetry.mock.calls.at(-1)?.arguments[1], false)
  }
  assert.equal(requests('model.read').length, 1)
  assert.equal(requests('permission.read').length, 1)
  final = true
  await tick(100)
  await tick(160)
  assert.equal(r.live, '💡中文')
  assert.equal(telemetry.mock.calls.at(-1)?.arguments[1], true)
  await tick(500)
  assert.equal(reads().length, 12)
  assert.equal(requests('model.read').length, 2)
  assert.equal(requests('permission.read').length, 2)
})

test('waiting follows the winning turn, never repeats the send and cancels a stale foreground read', async t => {
  const { c, hooks, tick, requests, open } = rig(t)
  await c.start()
  const r = c.all[0]
  await open(r)
  r.draft = 'once'
  await c.send(r)
  assert.equal(r.phase, 'waiting')
  hooks.read = id => delta(id, 'new', 3, false, 'two')
  await tick(100)
  assert.equal(r.live, 'new')
  const gate = Promise.withResolvers<Json>()
  hooks.read = () => gate.promise
  await tick(100)
  await tick(1750)
  assert.equal(requests('session.read').length, 4)
  c.setForeground(false)
  await tick(500)
  const telemetry = t.mock.method(c, 'refreshTelemetry')
  hooks.read = id => delta(id, 'fresh', 5, false, 'two')
  c.setForeground(true)
  await flush()
  assert.equal(telemetry.mock.calls.at(-1)?.arguments[1], true)
  gate.resolve(delta(r.id, 'stale', 5, true, 'stale'))
  await flush()
  assert.equal(r.live, 'fresh')
  assert.equal(requests('session.read').length, 5)
  hooks.read = id => delta(id, '!', 6, false, 'two')
  await tick(100)
  assert.equal(r.live, 'fresh!')
  c.back()
  await tick(700)
  assert.equal(requests('session.read').length, 6)
  assert.equal(requests('message.send').length, 1)
})

test('a transient history failure heals during a long stream without resetting or waking the live turn', async t => {
  const { c, hooks, tick, requests, open } = rig(t, 'cc')
  hooks.history = () => unavailable
  hooks.read = (id, offset) => delta(id, '文', offset + 1)
  await c.start()
  const r = c.all[0]
  await open(r)
  assert.equal(r.loaded, false)
  hooks.history = id => frame('session.page', { session_id: id, entries: [{ role: 'user', step: 1, text: 'prompt' }] })
  for (let i = 0; i < 23; i++) await tick(100)
  assert.equal(r.history[0].text, 'prompt')
  assert.equal(r.live, '文'.repeat(24))
  assert.equal(r.offset, 24)
  assert.equal(r.loaded, true)
  assert.deepEqual(requests('session.history').map(x => x.body.wake), [true, undefined])
})

test('a second offline agent does not put a catalog walk in front of an active stream on each hello', async t => {
  const { c, agents, hooks, tick, requests, open } = rig(t)
  agents.push({ name: 'cc', available: false, capabilities: [] })
  hooks.read = id => delta(id, '', 0)
  await c.start()
  await open(c.all[0])
  await tick(11550)
  assert.equal(requests('device.hello').length, 1)
  assert.equal(requests('session.list').length, 1)
  agents[0].capabilities = agents[0].capabilities.filter(x => x !== 'message.send')
  await tick(11550)
  assert.equal(requests('session.list').length, 2)
  assert.equal(c.capability(c.active!, 'message.send'), false)
})

test('an older catalog refresh cannot restart the history walk of a different room', async t => {
  const { c, hooks, requests, open } = rig(t)
  await c.start()
  await open(c.all[0])
  const gate = Promise.withResolvers<Json>()
  hooks.list = () => gate.promise
  const refresh = c.refresh()
  await flush()
  const next = c.all[1]
  await open(next)
  gate.resolve(page(['a', 'b']))
  await refresh
  assert.equal(c.active, next)
  assert.deepEqual(requests('session.history').map(x => x.body.session_id), ['a', 'b'])
})

test('a Codex catalog follows every full and short page beyond 5000 sessions', async t => {
  const { c, hooks, offsets } = rig(t)
  const rows = Array.from({ length: 5147 }, (_, i) => 'id-' + i)
  hooks.list = offset => {
    const end = offset + (offset ? 32 : 17)
    return page(rows.slice(offset, end), end < rows.length)
  }
  await c.start()
  assert.equal(c.group('codex')?.partial, undefined)
  assert.deepEqual(c.group('codex')?.projects, projects)
  assert.deepEqual(c.all.map(r => r.id), rows)
  assert.equal(offsets()[1], 17)
  assert.ok(Number(offsets().at(-1)) > 5000)
})

for (const gap of ['overlap', 'missing', 'unavailable', 'scope']) test('a Codex ' + gap + ' is checked before publishing a replacement walk', async t => {
  const { c, hooks, open, offsets, requests } = rig(t)
  await c.start()
  const r = c.all[1]
  await open(r)
  r.draft = 'local'
  let walk = 0
  hooks.list = offset => {
    if (!offset) ++walk
    if (walk > 1) return offset ? page(['a', 'b']) : page(['c'], true)
    if (!offset) return page(['a'], true)
    if (gap === 'unavailable') return unavailable
    if (gap === 'scope') return page(['b'], false, projects.slice(0, 1))
    return page(gap === 'missing' ? ['c'] : ['a', 'c'])
  }
  const visible: string[][] = []
  t.after(c.subscribe(() => visible.push(c.all.map(row => row.id))))
  await c.refresh()
  assert.deepEqual(offsets(), [0, 0, 1, 0, 1])
  assert.ok(visible.every(ids => ids.includes('b')))
  assert.equal(c.active, r)
  assert.equal(r.draft, 'local')
  assert.equal(c.group('codex')?.partial, undefined)
  assert.deepEqual(c.all.map(row => row.id), ['c', 'a', 'b'])
  assert.equal(requests('message.send').length, 0)
})

test('persistent repeated pages freeze the missing room until a complete, authorized snapshot', async t => {
  const { c, hooks, offsets, requests, open, tick } = rig(t)
  await c.start()
  const r = c.all[1]
  await open(r)
  r.draft = 'local'
  r.queue = [{ text: 'held' }]
  hooks.list = () => page(['a'], true)
  await c.refresh()
  assert.deepEqual(offsets(), [0, 0, 1, 0, 1])
  assert.equal(c.group('codex')?.partial, true)
  assert.equal(c.active, r)
  assert.equal(c.thread(r), undefined)
  assert.equal(c.canPost(r), false)
  assert.ok(r.paused)
  hooks.list = () => page(['a', 'b'])
  await tick(11550)
  assert.equal(c.active, r)
  assert.equal(r.draft, 'local')
  assert.equal(c.canPost(r), true)
  hooks.list = () => page(['a'])
  await c.refresh()
  assert.equal(c.active, undefined)
  assert.equal(requests('message.send').length, 0)
})

test('a superseded catalog cannot fetch another offset on the newly selected device', async t => {
  const { c, hooks, requests } = rig(t)
  await c.start()
  const gate = Promise.withResolvers<Json>()
  hooks.list = (_, handle) => handle === 'A' ? gate.promise : page(['other'])
  const old = c.refresh()
  await flush()
  await c.select(c.desktops[1])
  gate.resolve(page(['late'], true))
  await old
  assert.deepEqual(c.all.map(r => r.id), ['other'])
  assert.deepEqual(requests('session.list').map(x => [x.handle, x.body.offset]), [['A', 0], ['A', 0], ['B', 0]])
})

for (const agent of ['cc', 'agy']) test(agent + ' retries a reordered catalog before removing a session', async t => {
  const { c, hooks, offsets } = rig(t, agent)
  await c.start()
  let pass = 0
  hooks.list = offset => {
    if (!offset) ++pass
    const ids = pass === 1 ? (offset ? ['a'] : ['a', 'c']) : (offset ? ['b'] : ['c', 'a'])
    return page(ids, !offset, projects, agent)
  }
  await c.refresh()
  assert.deepEqual(offsets(), [0, 0, 2, 0, 2])
  assert.deepEqual(c.all.map(r => r.id), ['c', 'a', 'b'])
  assert.equal(c.group(agent)?.partial, undefined)
})

test('an open AGY drawer discovers empty projects without disturbing a draft or granting creation from a label', async t => {
  const { c, hooks, tick, requests } = rig(t, 'agy')
  await c.start()
  const before = c.groups[0]
  c.newRoom(before, before.projects[0])
  const draft = c.active!
  const edit = c.store.getState().actions.setDraft
  edit(draft, 'unsent')
  const fresh = { id: 'new', name: 'New project', can_create: true }
  const locked = { id: 'locked', name: 'Shared', can_create: false }
  let scope = [...projects, fresh]
  hooks.list = () => page(['a', 'b'], false, scope, 'agy')
  const close = c.management.watchDrawer(draft, 'agy')!
  await flush()
  assert.equal(c.active, draft)
  assert.equal(draft.draft, 'unsent')
  const updated = c.group('agy')!
  const rows = projectRows(c, updated, false, true)
  assert.equal(rows.find(p => p.id === fresh.id)?.rooms.length, 0)
  assert.equal(c.canCreate(updated, c.projectById(updated, fresh.id)!), true)
  assert.equal(c.canCreate(before, before.projects[0]), false)
  assert.equal(c.projectById(updated, '@general'), undefined)
  assert.ok(!projectRows(c, updated, true).some(p => p.id === fresh.id))
  scope = [...scope, locked]
  edit(draft, 'unsent, still typing')
  await tick(11550)
  const current = c.group('agy')!
  assert.equal(c.canCreate(current, c.projectById(current, locked.id)!), false)
  assert.equal(c.active, draft)
  assert.equal(draft.draft, 'unsent, still typing')
  close()
  await tick(11550)
  assert.equal(requests('session.list').length, 3)
  assert.equal(requests('session.start').length + requests('session.history').length, 0)
})

test('returning to sessions refreshes Claude roots without inferring relationships from names', async t => {
  const { c, hooks, open, requests } = rig(t, 'cc')
  hooks.list = () => page(['parent', 'btw: side', 'btw: independent'], false, projects, 'cc')
  await c.start()
  c.management.watchSessions()
  assert.equal(requests('session.list').length, 1)
  const side = c.all[1]
  await open(side)
  c.backToList()
  hooks.list = () => page(['parent', 'btw: independent'], false, projects, 'cc')
  const stop = c.management.watchSessions()!
  await flush()
  stop()
  assert.deepEqual(c.all.map(r => r.title), ['parent', 'btw: independent'])
  assert.equal(c.recent.includes(side), false)
  assert.equal(requests('session.list').length, 2)
  assert.equal(requests('session.history').length, 1)
})

test('Claude drawer reloads the list even with unchanged capabilities and leaves the active stream alone', async t => {
  const { c, hooks, open, requests } = rig(t, 'cc')
  hooks.read = id => delta(id, 'working', 7)
  await c.start()
  const r = c.all[0]
  await open(r)
  const history = r.history
  hooks.list = () => page(['a'], false, projects, 'cc')
  const stop = c.management.watchDrawer(r, 'cc')!
  await flush()
  stop()
  assert.deepEqual(c.all.map(row => row.id), ['a'])
  assert.equal(c.active, r)
  assert.equal(r.history, history)
  assert.equal(requests('session.history').length, 1)
  hooks.list = () => page(['b'], false, projects, 'cc')
  const close = c.management.watchDrawer(r, 'cc')!
  await flush()
  close()
  assert.equal(c.active, r)
  assert.equal(c.thread(r)?.id, 'a')
})

test('selecting AGY in another agent’s drawer refreshes only AGY and keeps the live transcript', async t => {
  const { c, agents, hooks, open, requests } = rig(t)
  agents.push({ ...agents[0], name: 'agy' })
  const fresh = { id: 'fresh', name: 'Fresh', can_create: false }
  hooks.list = (_, __, agent) => page(['same'], false, projects, agent)
  await c.start()
  const r = c.all[0]
  await open(r)
  const history = r.history, original = c.group('codex')
  hooks.list = (_, __, agent) => page(['same', 'extra'], false, [...projects, fresh], agent)
  const close = c.management.watchDrawer(r, 'agy')!
  await flush()
  close()
  assert.equal(c.group('codex'), original)
  assert.equal(c.active, r)
  assert.equal(r.history, history)
  assert.deepEqual(c.all.map(row => [row.agent, row.id]), [['codex', 'same'], ['agy', 'same'], ['agy', 'extra']])
  assert.equal(c.group('agy')!.projects.at(-1)?.id, fresh.id)
  assert.deepEqual(requests('session.list').map(x => x.body.agent), ['codex', 'agy', 'agy'])
  assert.equal(requests('session.history').length, 1)
})

for (const change of ['closed', 'device', 'refresh']) test('AGY drawer discards a late page after ' + change, async t => {
  const { c, hooks, open, requests } = rig(t, 'agy')
  await c.start()
  await open(c.all[0])
  const slow = Promise.withResolvers<Json>()
  hooks.list = () => slow.promise
  const close = c.management.watchDrawer(c.active!, 'agy')!
  hooks.list = () => page(['a'], false, projects, 'agy')
  if (change === 'closed') close()
  if (change === 'device') await c.select(c.desktops[1])
  if (change === 'refresh') await c.refresh()
  slow.resolve(page(['late'], true, [...projects, { id: 'late', name: 'Late', can_create: true }], 'agy'))
  await flush()
  close()
  assert.ok(!c.group('agy')!.projects.some(p => p.id === 'late'))
  assert.ok(!c.all.some(r => r.id === 'late'))
  assert.ok(requests('session.list').every(q => q.body.offset === 0))
})

test('AGY retries from zero when the project list changes between otherwise consistent pages', async t => {
  const { c, hooks, offsets } = rig(t, 'agy')
  const fresh = { id: 'added', name: 'Added', can_create: true }
  const next = [...projects, fresh]
  let pass = 0
  hooks.list = offset => {
    if (!offset) ++pass
    return page([offset ? 'b' : 'a'], !offset, pass === 1 && !offset ? projects : next, 'agy')
  }
  await c.start()
  assert.deepEqual(offsets(), [0, 1, 0, 1])
  assert.deepEqual(c.group('agy')!.projects, next)
  assert.deepEqual(c.all.map(r => r.id), ['a', 'b'])
  assert.equal(c.group('agy')!.partial, undefined)
})

test('AGY withdraws a revoked project but keeps its local draft until that exact project returns', async t => {
  const { c, hooks, requests } = rig(t, 'agy')
  await c.start()
  c.newRoom(c.groups[0], c.groups[0].projects[0])
  const draft = c.active!
  draft.draft = 'not submitted'
  hooks.list = () => page([], false, [projects[1]], 'agy')
  const close = c.management.watchDrawer(draft, 'agy')!
  await flush()
  close()
  assert.equal(c.active, undefined)
  assert.equal(c.canPost(draft), false)
  await c.send(draft)
  assert.equal(requests('session.start').length, 0)
  hooks.list = () => page([], false, projects, 'agy')
  await c.refresh()
  c.newRoom(c.groups[0], c.groups[0].projects[0])
  assert.equal(c.active, draft)
  assert.equal(draft.draft, 'not submitted')
})

test('an AGY drawer reuses an in-flight catalog and verifies a transient first-page miss before touching a draft', async t => {
  const { c, hooks, offsets } = rig(t, 'agy')
  await c.start()
  c.newRoom(c.groups[0], c.groups[0].projects[0])
  const draft = c.active!
  draft.draft = 'protected'
  const gate = Promise.withResolvers<Json>()
  let reads = 0
  hooks.list = () => ++reads === 1 ? unavailable : gate.promise
  const refresh = c.refresh()
  await flush()
  const close = c.management.watchDrawer(draft, 'agy')!
  await flush()
  assert.deepEqual(offsets(), [0, 0, 0])
  const scope = [...projects, { id: 'fresh', name: 'Fresh', can_create: true }]
  gate.resolve(page([], false, scope, 'agy'))
  await refresh
  close()
  assert.equal(c.active, draft)
  assert.equal(c.store.getState().draft.text, 'protected')
  assert.equal(c.group('agy')!.projects.at(-1)?.id, 'fresh')
})

test('an explicit Claude visit reports offline, retries only by tap and restores a sleeping session', async t => {
  const { c, hooks, tick, requests, open } = rig(t, 'cc')
  const ready = { ...hooks }
  hooks.read = () => unavailable
  hooks.history = () => frame('session.result', { accepted: false, code: 'desktop_offline' })
  await c.start()
  const r = c.all[0]
  const wakes = () => requests('session.history').filter(q => q.body.wake).map(q => q.body.session_id)
  r.draft = 'unsent'
  r.queue = [{ text: 'for later' }]
  await open(r)
  assert.equal(r.noteKey, 'note.ccDesktopOffline')
  assert.deepEqual(wakes(), [r.id])
  hooks.history = () => unavailable
  await tick(3200)
  assert.equal(r.noteKey, 'note.ccDesktopOffline')
  assert.deepEqual(wakes(), [r.id])
  hooks.history = () => frame('session.result', { accepted: false, code: 'desktop_waking' })
  await c.resync(r)
  assert.equal(r.noteKey, 'note.ccWaking')
  hooks.history = () => unavailable
  for (let i = 0; i < 5; i++) await tick(3100)
  assert.equal(r.noteKey, 'note.ccWaking')
  assert.ok(requests('session.history').length > 3)
  assert.equal(r.loaded, false)
  hooks.read = ready.read
  hooks.history = id => frame('session.page', { session_id: id, entries: [{ step: 1, role: 'user', text: 'before' }] })
  await tick(3200)
  assert.equal(r.noteKey, undefined)
  assert.equal(r.loaded, true)
  assert.equal(r.phase, 'completed')
  assert.equal(r.history[0].text, 'before')
  assert.equal(r.draft, 'unsent')
  assert.ok(r.paused && r.queue.length === 1)
  assert.deepEqual(wakes(), [r.id, r.id])
  assert.ok(requests('model.read').length && requests('permission.read').length)
  assert.ok(!requests('message.send').length && !requests('session.start').length)
})

test('a stale Claude wake reply and reconnect cannot reactivate the prior visit', async t => {
  const { c, hooks, requests, open } = rig(t, 'cc')
  const prior = Promise.withResolvers<Json>()
  hooks.history = id => id === 'a' ? prior.promise : frame('session.page', { session_id: id, entries: [] })
  await c.start()
  const [a,b] = c.all
  await open(a)
  await open(b)
  prior.resolve(frame('session.result', { accepted: false, code: 'desktop_waking' }))
  await flush()
  assert.equal(c.active, b)
  assert.equal(b.noteKey, undefined)
  assert.equal(a.noteKey, undefined)
  c.setForeground(false)
  c.setForeground(true)
  await flush()
  assert.deepEqual(requests('session.history').filter(q => q.body.wake).map(q => q.body.session_id), [a.id, b.id])
})

test('Claude wake receipts do not change the behavior of other hosts', async t => {
  const { c, hooks, requests, open } = rig(t, 'agy')
  hooks.history = () => frame('session.result', { accepted: false, code: 'desktop_offline' })
  hooks.read = () => unavailable
  await c.start()
  const r = c.all[0]
  await open(r)
  assert.equal(c.isClaudeDesktop(r), false)
  assert.equal(r.noteKey, 'note.stateUnavailable')
  assert.ok(!requests('session.history').some(q => q.body.wake))
})

test('an uncertain write cannot wake Claude or lose its warning during recovery', async t => {
  const { c, hooks, requests, open } = rig(t, 'cc')
  hooks.read = hooks.history = () => unavailable
  await c.start()
  const r = c.all[0]
  r.uncertain = true
  r.noteKey = 'note.actionUnconfirmed'
  await open(r)
  await c.resync(r)
  assert.equal(r.noteKey, 'note.actionUnconfirmed')
  assert.equal(r.uncertain, true)
  assert.ok(!requests('session.history').some(q => q.body.wake))
  assert.ok(!requests('message.send').length)
})
