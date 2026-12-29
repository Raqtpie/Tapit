import assert from 'node:assert/strict'
import { test, type TestContext } from 'node:test'
import { setImmediate as flush } from 'node:timers/promises'
import { Client, type DeviceSnapshot, type Json } from '../src/data/client.ts'
import { deviceUsage } from '../src/data/deviceUsage.ts'
import { usageLabels } from '../src/data/messageTime.ts'

const now = new Date(2026, 11, 31, 10, 30).getTime()
const short = { window_minutes: 300, remaining: 0, resets_at: now / 1000 + 3600 }
const long = { window_minutes: 10080, remaining: 100, resets_at: now / 1000 + 86400 }
const agent = {
  name: 'codex', available: true,
  capabilities: ['session.list', 'session.history', 'session.read', 'agent.usage'],
}
const snapshot = (...windows: typeof short[]): DeviceSnapshot => ({
  agents: [{ ...agent, ...(windows.length && { usage: { windows } }) }],
})
const reply = (body: DeviceSnapshot) => ({ type: 'device.snapshot', body })

test('usage projects only valid online readings, keeping zero and dropping expired windows independently', () => {
  const sample = { ...short, unrelated: 'private' }
  const expired = { window_minutes: 60, remaining: 30, resets_at: now / 1000 }
  assert.deepEqual(deviceUsage([
    ...snapshot(long, expired, sample).agents,
    { ...agent, name: 'cc', available: false, usage: { windows: [long] } },
    { ...agent, name: 'agy', usage: { windows: [expired] } },
    { ...agent, capabilities: ['session.list'], usage: { windows: [long] } },
    { ...agent, capabilities: ['agent.usage'], usage: { windows: [long] } },
  ], now), [
    { agent: 'codex', minutes: 300, remaining: 0, resetsAt: now + 3600000 },
    { agent: 'codex', minutes: 10080, remaining: 100, resetsAt: now + 86400000 },
  ])
  const invalid = [
    undefined, null, {}, [], [null], [short, short], [short, long, expired, { ...long, window_minutes: 10 }],
    ...[{ remaining: -1 }, { remaining: 101 }, { remaining: 0.5 }, { remaining: undefined },
      { resets_at: now }, { resets_at: 'later' }, { resets_at: 0 }, { window_minutes: 0 },
      { window_minutes: 525601 }, { window_minutes: 0.5 }].map(change => [{ ...short, ...change }, long]),
  ]
  for (const windows of invalid)
    assert.deepEqual(deviceUsage([{ ...agent, usage: { windows } } as any], now), [])
})

test('AGY preserves exact model groups and shows weekly and five-hour balances without inferring unknown fields', () => {
  const first = 'Gemini Models', second = 'Claude and GPT models'
  const weekly = { ...long, model: first, remaining: 80 }
  const hourly = { ...short, model: first, remaining: 100, resets_at: 0 }
  const unknown = { ...hourly, window_minutes: 0, model: 'Model C' }
  const grouped = (windows: typeof weekly[]) =>
    deviceUsage([{ ...agent, name: 'agy', usage: { windows } }], now)
  const rows = grouped([hourly, { ...weekly, model: second, remaining: 95 }, weekly, { ...hourly, model: second }, unknown])
  assert.deepEqual(rows.map(r => [r.model, r.minutes, r.remaining, r.resetsAt]), [
    [first, 10080, 80, now + 86400000], [first, 300, 100, 0],
    [second, 10080, 95, now + 86400000], [second, 300, 100, 0], ['Model C', 0, 100, 0],
  ])
  const many = Array.from({ length: 32 }, (_, n) => ({ ...unknown, model: 'Model ' + n }))
  assert.equal(grouped(many).length, 32)
  assert.deepEqual(grouped([...many, unknown]), [])
  assert.deepEqual(grouped([hourly, hourly]), [])
  assert.deepEqual(grouped([weekly, { ...hourly, model: '' }]), [])
  for (const model of ['', ' leading', 'trailing ', 'line\nbreak', 'abc\u202e', '模型'.repeat(41),
    'example@example.invalid', 'https://example.invalid/'])
    assert.deepEqual(grouped([{ ...weekly, model }]), [])
  assert.deepEqual(deviceUsage(snapshot(weekly).agents, now), [])
})

test('periods and reset times use the local calendar across midnight and year boundaries', () => {
  assert.deepEqual(usageLabels(300, 0, now + 3600000, 'zh-CN', now),
    { period: '5 小时', remaining: '剩余 0%', reset: '11:30 重置' })
  assert.deepEqual(usageLabels(10080, 100, now + 86400000, 'en-US', now),
    { period: 'Weekly', remaining: '100% left', reset: 'Resets 1/1 10:30' })
  assert.equal(usageLabels(10080, 100, now + 86400000, 'zh-CN', now).reset, '1月1日 10:30 重置')
  assert.deepEqual(usageLabels(300, 100, 0, 'en-US', now),
    { period: '5 hours', remaining: '100% left', reset: '' })
  assert.deepEqual(usageLabels(0, 42, 0, 'zh-CN', now),
    { period: '', remaining: '剩余 42%', reset: '' })
  assert.equal(usageLabels(60, 10, now + 1000, 'en-US', now).period, '1 hour')
  assert.equal(usageLabels(90, 10, now + 1000, 'en-US', now).period, '90 minutes')
})

async function setup(t: TestContext, initial = snapshot(short)) {
  t.mock.timers.enable({ apis: ['Date', 'setInterval', 'setTimeout'], now })
  const log: Json[] = []
  const host = { open: initial, hello: (): Json | Promise<Json> => reply(initial) }
  const c = new Client({
    async call(q: any) {
      log.push(q)
      switch (q.type || q.op) {
        case 'list': return { devices: [{ device: 'A' }, { device: 'B' }] }
        case 'open': return { handle: q.device, snapshot: host.open }
        case 'device.hello': return host.hello()
        case 'session.list': return { type: 'session.snapshot', body: {
          agent: q.body.agent, sessions: [{ id: 's', title: 'Demo', project: 'p', steps: 1 }],
        } }
        case 'session.history': return { type: 'session.page', body: { session_id: 's', entries: [] } }
        case 'session.read': return { type: 'message.delta', body: {
          session_id: 's', turn_id: 't', state: 'running', step: 1, offset: 0, text: '', final: false,
        } }
        default: return {}
      }
    },
  })
  t.after(() => c.dispose())
  await c.start()
  log.length = 0
  const tick = async (ms: number) => { t.mock.timers.tick(ms); await flush() }
  return { c, host, log, tick }
}

test('opening Devices reuses recent and in-flight hellos without walking sessions or disturbing a chat', async t => {
  const { c, host, log, tick } = await setup(t)
  const groups = c.groups
  assert.equal(c.store.getState().workspace.usage?.[0].remaining, 0)
  assert.ok(!('usage' in groups[0]))
  await c.refreshDevices()
  assert.equal(log.length, 0)
  await tick(3500)
  host.hello = () => reply(snapshot(long))
  await Promise.all([c.refreshDevices(), c.refreshDevices()])
  assert.deepEqual(log.map(q => q.type), ['device.hello'])
  assert.equal(c.store.getState().workspace.usage?.[0].remaining, 100)
  assert.equal(c.groups, groups)
  c.markRead()
  assert.ok(!JSON.stringify(log).includes('remaining'))
  await tick(3500)
  c.open(c.all[0])
  await flush()
  const room = c.active
  assert.equal(room?.phase, 'running')
  log.length = 0
  await c.refreshDevices()
  assert.equal(log.length, 0)
  host.hello = () => reply(snapshot())
  await tick(12000)
  assert.equal(c.usage, undefined)
  assert.equal(c.active, room)
  assert.equal(c.groups, groups)
  assert.equal(log.filter(q => q.type === 'device.hello').length, 1)
  assert.ok(!log.some(q => q.type === 'session.history'))
})

test('configured offline agents stay visible on Devices without cached usage or list access', async t => {
  const { c, host, tick, log } = await setup(t)
  const offline = { name: 'codex', available: false, capabilities: [] }
  host.hello = () => reply({ agents: [offline] })
  await tick(3500)
  await c.refreshDevices()
  assert.equal(c.online, true)
  assert.deepEqual(c.store.getState().workspace.deviceAgents, [{ name: 'codex', available: false }])
  assert.equal(c.usage, undefined)
  assert.deepEqual(c.groups, [])
  assert.deepEqual(log.map(q => q.type), ['device.hello'])
  host.hello = () => reply({ agents: [] })
  await tick(3500)
  await c.refreshDevices()
  assert.deepEqual(c.store.getState().workspace.deviceAgents, [])
  host.hello = () => reply(snapshot(long))
  await c.refresh()
  assert.deepEqual(c.deviceAgents, [{ name: 'codex', available: true }])
  assert.equal(c.usage?.[0].remaining, 100)
  assert.equal(c.groups[0].name, 'codex')
})

test('repeated tab visits do not postpone a due session catalog refresh', async t => {
  const { c, tick, log } = await setup(t)
  for (let i = 0; i < 3; i++) {
    await tick(4000)
    await c.refreshDevices()
  }
  assert.deepEqual(log.map(q => q.type), ['device.hello', 'device.hello', 'device.hello', 'session.list'])
})

test('the first visit picks up usage calculated after connect and a newer manual refresh wins a race', async t => {
  const { c, host, log } = await setup(t, snapshot())
  assert.equal(c.usage, undefined)
  const pending = Promise.withResolvers<Json>()
  host.hello = () => pending.promise
  const visit = c.refreshDevices()
  assert.deepEqual(log.map(q => q.type), ['device.hello'])
  host.hello = () => reply(snapshot(long))
  await c.refresh()
  pending.resolve(reply(snapshot(short)))
  await visit
  assert.equal(c.usage?.[0].remaining, 100)
  await c.refreshDevices()
  assert.equal(log.filter(q => q.type === 'device.hello').length, 2)
})

test('expired windows and a stalled link clear the display without extra requests', async t => {
  const initial = snapshot({ ...short, resets_at: now / 1000 + 2 }, long)
  initial.agents.push({ ...agent, name: 'agy', usage: { windows: [{ ...short, model: 'Group', resets_at: 0 }] } })
  const { c, host, log, tick } = await setup(t, initial)
  const pending = Promise.withResolvers<Json>()
  host.hello = () => pending.promise
  await tick(2000)
  assert.deepEqual(c.usage?.map(w => w.minutes), [10080, 300])
  assert.equal(log.length, 0)
  await tick(28000)
  assert.equal(c.store.getState().workspace.usage, undefined)
  assert.deepEqual(log.map(q => q.type), ['device.hello'])
  pending.resolve(reply(snapshot()))
  await flush()
})

test('a late hello cannot restore usage across a device switch, a legacy peer or backgrounding', async t => {
  const { c, host, tick } = await setup(t)
  const pending = Promise.withResolvers<Json>()
  host.hello = () => pending.promise
  await tick(4000)
  const first = c.refreshDevices()
  host.open = snapshot(long)
  await c.select(c.desktops[1])
  pending.resolve(reply(snapshot(short)))
  await first
  assert.equal(c.usage?.[0].remaining, 100)
  host.open = { agents: [{ ...agent, capabilities: ['session.list'] }] }
  await c.select(c.desktops[0])
  assert.equal(c.usage, undefined)
  assert.equal(c.online, true)
  host.hello = () => reply(snapshot(short))
  await c.refresh()
  assert.equal(c.usage?.[0].remaining, 0)
  c.setForeground(false)
  assert.equal(c.store.getState().workspace.usage, undefined)
  host.hello = () => reply(snapshot(long))
  c.setForeground(true)
  await flush()
  assert.equal(c.usage?.[0].remaining, 100)
  host.hello = () => { throw Error('offline') }
  await c.refresh()
  assert.equal(c.online, false)
  assert.equal(c.usage, undefined)
})
