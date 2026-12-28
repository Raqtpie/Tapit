import assert from 'node:assert/strict'
import { test, type TestContext } from 'node:test'
import { setImmediate as flush } from 'node:timers/promises'
import { Client, type Json } from '../src/data/client.ts'
import { localData } from '../src/data/localData.ts'
import type { PushBridge, PushPreferences } from '../src/data/push.ts'

const enabled: PushPreferences = { enabled: true, approval: true, done: true }
const route = '0123456789abcdef'.repeat(2)
const frame = (type: string, body: Json) => ({ type, body })
const approved = frame('session.result', { code: 'ok' })
const rejected = frame('session.result', { code: 'not_available' })
const target = (session_id = 's') => frame('device.push.target', { agent: 'cc', session_id })
const grant = { platform: 'fcm', state: 'granted', token: 'sample-token' } as const
type Status = Awaited<ReturnType<PushBridge['pushStatus']>>
type Call = { op: string; device: string; handle: string; type: string; body: Json }
type Config = { host: string; prefs?: PushPreferences; locked?: boolean; platforms?: string[] }

async function rig(t: TestContext, config: Config[] = [{ host: 'a' }], cold: string[] = [], initial: Status = grant) {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout', 'setInterval'], now: Date.now() })
  const listeners = new Map<string, () => void>()
  const requested: boolean[] = [], queue = [...cold], calls: Call[] = []
  const status = { current: initial, settings: 0, take: 0 }
  const hooks: Record<string, (q: Call) => Promise<Json> | Json> = {}
  const agents = [{ name: 'cc', available: true,
    capabilities: ['session.list', 'session.history', 'session.read', 'session.start', 'approval.details', 'approval.decision'] }]
  const snapshot = (device: string) => {
    const row = config.find(q => q.host === device)
    return { agents, push: row?.platforms ?? ['fcm', 'apns'] }
  }
  const bridge: PushBridge = {
    async pushStatus(ask) { requested.push(ask); return status.current },
    async openPushSettings() { status.settings++ },
    async takePushRoute() { status.take++; return queue.shift() ?? null },
    addListener(event, fn) { listeners.set(event, fn); return { remove: () => listeners.delete(event) } },
  }
  const c = new Client({
    push: bridge,
    async call(q: any) {
      calls.push(q)
      const key = q.type || q.op
      if (hooks[key]) return hooks[key](q)
      switch (key) {
        case 'list': return { devices: config.map(row => ({ device: row.host, push: row.prefs, locked: row.locked })) }
        case 'open': return { handle: q.device, snapshot: snapshot(q.device) }
        case 'device.hello': return frame('device.snapshot', snapshot(q.handle))
        case 'device.push.register':
        case 'device.push.unregister': return approved
        case 'device.push.resolve': return q.handle === 'a' ? target() : rejected
        case 'session.list': return frame('session.snapshot', {
          agent: 'cc', projects: [{ id: 'p', name: 'Example', can_create: true }],
          sessions: [{ id: 's', project: 'p', title: 'One' }, { id: 'two', project: 'p', title: 'Two' }],
        })
        case 'session.history': return frame('session.page', { session_id: q.body.session_id, entries: [] })
        case 'session.read': return frame('approval.request', { session_id: q.body.session_id,
          approval_id: 'live', call_id: 'check', instance_id: 'i', turn_id: 't', expires_at_ms: Date.now() + 60000,
          details: { operation: 'command', target_kind: 'project', target: 'Example', content: 'sample', negative: 'decline' } })
        default: return {}
      }
    },
  })
  t.after(() => c.dispose())
  const by = (name: string) => calls.filter(q => (q.type || q.op) === name)
  const signal = async (value?: string) => {
    if (value) queue.push(value)
    listeners.get(value ? 'onPushRoute' : 'onPushToken')?.()
    await flush()
  }
  await c.start()
  await flush()
  return { c, status, requested, queue, calls, hooks, by, signal, listeners, bridge }
}

test('push preferences store exactly three per-computer booleans and forget only the chosen computer', async () => {
  const data = new Map<string, string>()
  const local = localData({
    getItem: async key => data.get(key) ?? null,
    setItem: async (key, value) => { data.set(key, value) },
    multiRemove: async keys => { keys.forEach(key => data.delete(key)) },
  })
  const list = { devices: [{ device: 'a' }, { device: 'b' }] }
  await local.save({ op: 'metadata', device: 'a', push: { ...enabled, route, ...grant, gateway_url: 'https://example.invalid' } })
  await local.save({ op: 'metadata', device: 'b', push: { ...enabled, enabled: false } })
  assert.deepEqual([...data.values()].map(raw => JSON.parse(raw)), [enabled, { ...enabled, enabled: false }])
  assert.deepEqual((await local.load(list)).devices[0].push, enabled)
  await local.forget('a')
  assert.equal(data.size, 1)
  assert.equal((await local.load(list)).devices[0].push, undefined)
  for (const invalid of [[1], 'true', { ...enabled, enabled: 1 }, { ...enabled, approval: false, done: false }]) {
    data.set('tapit.ui.v1/a/push', JSON.stringify(invalid))
    assert.equal((await local.load(list)).devices[0].push, undefined)
  }
})

test('no auto opt-in, independent event changes, last off unregisters and master restores both', async t => {
  const { c, by, requested } = await rig(t)
  const host = c.current!
  assert.deepEqual(requested, [false])
  assert.equal(c.push.view.enabled, false)
  assert.equal(by('device.push.register').length, 0)
  await c.push.change(host, 'approval', true)
  assert.equal(by('device.push.register').length, 0)
  await c.push.change(host, 'enabled', true)
  assert.equal(c.push.view.enabled, true)
  assert.deepEqual(requested, [false, true])
  assert.deepEqual(by('device.push.register')[0].body, { platform: 'fcm', token: grant.token, events: ['approval', 'done'] })
  await c.push.change(host, 'approval', false)
  assert.deepEqual(by('device.push.register').at(-1)!.body.events, ['done'])
  await c.push.change(host, 'enabled', false)
  assert.deepEqual(by('device.push.unregister')[0].body, { platform: 'fcm', token: grant.token })
  await c.push.change(host, 'enabled', true)
  assert.equal(c.push.view.approval, false)
  await c.push.change(host, 'done', false)
  assert.equal(c.push.view.enabled, false)
  await c.push.change(host, 'enabled', true)
  assert.deepEqual(by('device.push.register').at(-1)!.body.events, ['approval', 'done'])
  assert.equal(by('device.push.unregister').length, 2)
  assert.ok(!JSON.stringify(by('metadata')).includes(grant.token))
  assert.ok(!JSON.stringify(c.store.getState()).includes(grant.token))
})

test('unsuitable host, absent provider and denied system permission lock the switches without requesting permission', async t => {
  const cfg = [{ host: 'a', platforms: ['apns'] }]
  const { c, requested, status, signal, by } = await rig(t, cfg)
  const host = c.current!
  assert.equal(c.push.view.state, 'unsupported')
  await c.push.change(host, 'enabled', true)
  cfg[0].platforms = ['fcm']
  status.current = { platform: 'fcm', state: 'unavailable' }
  await c.refresh()
  await flush()
  assert.equal(c.push.view.state, 'unavailable')
  await c.push.change(host, 'enabled', true)
  status.current = { platform: 'fcm', state: 'denied' }
  await signal()
  assert.equal(c.push.view.state, 'denied')
  await c.push.change(host, 'enabled', true)
  c.push.openSettings()
  assert.equal(status.settings, 1)
  assert.ok(requested.every(v => !v))
  assert.equal(by('device.push.register').length, 0)
})

test('only a manual enable may display a system prompt, including when it briefly backgrounds the app', async t => {
  const { c, requested, status, bridge, by } = await rig(t, undefined, [], { platform: 'fcm', state: 'prompt' })
  const answer = Promise.withResolvers<Status>()
  const read = bridge.pushStatus
  bridge.pushStatus = ask => ask ? answer.promise : read(false)
  const enable = c.push.change(c.current!, 'enabled', true)
  await flush()
  assert.ok(c.push.view.busy)
  c.setForeground(false)
  status.current = grant
  answer.resolve(grant)
  await enable
  assert.equal(by('device.push.register').length, 0)
  c.setForeground(true)
  await flush()
  assert.equal(by('device.push.register').length, 1)
  assert.equal(c.push.view.enabled, true)
  assert.ok(requested.every(v => !v))
})

test('rotation and permission revocation update the subscription, duplicate native signals are harmless', async t => {
  const { c, status, by, signal } = await rig(t, [{ host: 'a', prefs: enabled }])
  await signal()
  assert.equal(by('device.push.register').length, 1)
  status.current = { ...grant, token: 'rotated' }
  await signal()
  assert.deepEqual(by('device.push.register').map(q => q.body.token), [grant.token, 'rotated'])
  status.current = { platform: 'fcm', state: 'denied' }
  c.setForeground(false)
  c.setForeground(true)
  await flush()
  await signal()
  assert.deepEqual(by('device.push.unregister').map(q => q.body.token), ['rotated'])
  assert.equal(c.push.view.enabled, false)
  status.current = { ...grant, token: 'rotated' }
  c.setForeground(false)
  c.setForeground(true)
  await flush()
  assert.equal(c.push.view.enabled, true)
  assert.equal(by('device.push.register').length, 3)
})

test('APNs rejects malformed tokens and refuses to claim a rejected registration succeeded', async t => {
  const { c, status, by, hooks } = await rig(t, undefined, [], { platform: 'apns', state: 'granted', token: 'odd' })
  const host = c.current!
  await c.push.change(host, 'enabled', true)
  assert.equal(by('device.push.register').length, 0)
  status.current = { platform: 'apns', state: 'granted', token: '4e'.repeat(32) }
  hooks['device.push.register'] = () => rejected
  await c.push.change(host, 'enabled', true)
  assert.equal(c.push.view.failed, true)
  assert.equal(c.push.view.enabled, false)
  assert.equal(host.push, undefined)
  delete hooks['device.push.register']
  await c.push.change(host, 'enabled', true)
  assert.equal(c.push.view.enabled, true)
  assert.ok(by('device.push.register').every(q => q.body.platform === 'apns' && q.body.token === status.current.token))
})

test('cold tap drains opaque routes and shows the live approval without submitting, waking or replaying any message', async t => {
  const { c, by, status, calls } = await rig(t, [{ host: 'a', prefs: enabled }], ['bad',route])
  assert.equal(status.take, 3)
  assert.deepEqual(by('device.push.resolve').map(q => q.body), [{ route }])
  assert.equal(c.active?.pending?.approval_id, 'live')
  assert.equal(c.store.getState().route.pushVisit, 1)
  assert.equal(by('session.history')[0].body.wake, undefined)
  const allowed = ['session.list', 'session.history', 'session.read', 'device.push.register', 'device.push.resolve']
  assert.ok(calls.every(q => q.op !== 'request' || allowed.includes(q.type)))
  assert.ok(!JSON.stringify(c.store.getState()).includes(route))
  assert.ok(!JSON.stringify(by('metadata')).includes(route))
})

test('background taps wait for foreground authentication and invalid, expired or unlisted targets never navigate', async t => {
  const { c, signal, hooks, by } = await rig(t, [{ host: 'a', prefs: enabled }])
  for (const value of [route.toUpperCase(), route.slice(1), route + '0', route + '\n', 'https://example.invalid']) await signal(value)
  assert.equal(by('device.push.resolve').length, 0)
  hooks['device.push.resolve'] = () => rejected
  await signal(route)
  hooks['device.push.resolve'] = () => target('not-listed')
  await signal(route)
  assert.equal(c.active, undefined)
  assert.equal(by('session.history').length, 0)
  delete hooks['device.push.resolve']
  c.setForeground(false)
  await signal(route)
  assert.equal(by('device.push.resolve').length, 2)
  c.setForeground(true)
  await flush()
  assert.equal(c.active?.id, 's')
  assert.equal(by('device.push.resolve').length, 3)
})

test('only another unlocked subscribed desktop may claim a route, never a same-ID chat on the wrong computer', async t => {
  const { c, signal, hooks, by } = await rig(t, [
    { host: 'a', prefs: enabled }, { host: 'b', prefs: enabled }, { host: 'c' }, { host: 'd', locked: true, prefs: enabled },
  ])
  hooks['device.push.resolve'] = q => q.handle === 'b' ? target() : rejected
  const a = c.all[0]
  await signal(route)
  assert.deepEqual(by('device.push.resolve').map(q => q.handle), ['a','b'])
  assert.deepEqual(by('open').map(q => q.device), ['a','b','b','b'])
  assert.deepEqual(by('close').map(q => q.handle), ['b','b','a'])
  assert.equal(c.current?.device, 'b')
  assert.equal(c.active?.id, 's')
  assert.notEqual(c.active, a)
  assert.deepEqual(by('session.history').map(q => q.handle), ['b'])
  assert.equal(by('approval.decision').length, 0)
})

test('a manual visit supersedes late resolution, and a later push preserves a local first draft', async t => {
  const { c, hooks, signal } = await rig(t, [{ host: 'a', prefs: enabled }])
  const late = Promise.withResolvers<Json>()
  hooks['device.push.resolve'] = () => late.promise
  await signal(route)
  c.open(c.all[1])
  late.resolve(target())
  await flush()
  assert.equal(c.active?.id, 'two')
  delete hooks['device.push.resolve']
  const group = c.group('cc')!, project = group.projects[0]
  c.newRoom(group, project)
  const draft = c.active!
  draft.draft = 'unsent'
  await signal(route)
  assert.equal(c.active?.id, 's')
  c.newRoom(group, project)
  assert.equal(c.active, draft)
  assert.equal(draft.draft, 'unsent')
})

test('forget unregisters using the paired handle before closing and never blocks indefinitely on an unavailable device', async t => {
  const { c, hooks, calls, by, listeners } = await rig(t, [
    { host: 'a', prefs: enabled }, { host: 'b', prefs: enabled },
  ])
  await c.forget(c.desktops[1])
  assert.deepEqual(by('device.push.unregister').map(q => q.handle), ['b'])
  assert.equal(c.current?.device, 'a')
  hooks['device.push.unregister'] = () => new Promise(() => {})
  const forget = c.forget(c.current!)
  await flush()
  t.mock.timers.tick(2000)
  await forget
  assert.equal(c.status, 'unpaired')
  const first = calls.findIndex(q => q.type === 'device.push.unregister' && q.handle === 'a')
  assert.ok(first > -1 && first < calls.findIndex(q => q.op === 'close' && q.handle === 'a'))
  assert.equal(by('forget').length, 2)
  c.dispose()
  assert.equal(listeners.size, 0)
})

test('a stale passive permission query cannot discard a new explicit prompt', async t => {
  const { c, signal, bridge, by } = await rig(t, undefined, [], { platform: 'fcm', state: 'prompt' })
  const passive = Promise.withResolvers<Status>()
  bridge.pushStatus = ask => ask ? Promise.resolve(grant) : passive.promise
  await signal()
  const edit = c.push.change(c.current!, 'enabled', true)
  passive.resolve({ platform: 'fcm', state: 'prompt' })
  await edit
  assert.equal(by('device.push.register').length, 1)
  assert.equal(c.push.view.enabled, true)
})

test('a background token signal rotates only subscribed computers, even when the selected one lacks support', async t => {
  const { c, signal, status, by } = await rig(t, [
    { host: 'a', platforms: [] }, { host: 'b', prefs: { ...enabled, done: false } },
    { host: 'c', prefs: { ...enabled, enabled: false } }, { host: 'd', locked: true, prefs: enabled },
  ])
  assert.deepEqual(by('device.push.register').map(q => q.handle), ['b'])
  c.setForeground(false)
  status.current = { ...grant, token: 'new-token' }
  await signal()
  assert.equal(by('device.push.register').length, 1)
  c.setForeground(true)
  await flush()
  await signal()
  const sends = by('device.push.register')
  assert.deepEqual(sends.map(q => q.handle), ['b','b'])
  assert.deepEqual(sends[1].body, { platform: 'fcm', token: 'new-token', events: ['approval'] })
  assert.equal(c.current?.device, 'a')
  assert.deepEqual(by('close').map(q => q.handle), ['b','b'])
})

test('a late system prompt cannot enroll a different desktop or reappear when switching back', async t => {
  const { c, bridge, by } = await rig(t, [{ host: 'a' }, { host: 'b' }])
  const ready = Promise.withResolvers<Status>()
  bridge.pushStatus = ask => ask ? ready.promise : Promise.resolve(grant)
  const change = c.push.change(c.current!, 'enabled', true)
  await flush()
  await c.select(c.desktops[1])
  await c.select(c.desktops[0])
  ready.resolve(grant)
  await change
  await flush()
  assert.equal(by('device.push.register').length, 0)
  assert.equal(c.push.view.busy, false)
})
