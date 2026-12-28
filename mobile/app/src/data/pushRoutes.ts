import type { ClientRuntime, Desktop, Json, Reply } from './client.ts'

// A wake carries no device ID. Probe only other subscribed, unlocked
// pairings. Their short-lived authenticated links cannot replace the active
// handle or disturb its in-flight RPCs.
export async function temporaryPushRequest(
  ctx: ClientRuntime, host: Desktop,
  type: 'device.push.resolve' | 'device.push.register' | 'device.push.unregister',
  body: Json, current: () => boolean,
): Promise<Reply | undefined> {
  if (host.locked || !host.push?.enabled || !current()) return
  let handle: string | undefined, timer: ReturnType<typeof setTimeout> | undefined
  let expired = false
  function close() {
    if (handle) void ctx.io.call({ op: 'close', handle }).catch(() => {})
    handle = undefined
  }
  async function send() {
    const opened = await ctx.io.call({ op: 'open', device: host.device })
    if (typeof opened.handle !== 'string' || !opened.handle) return
    handle = opened.handle
    try {
      const push = (opened.snapshot as Json)?.push
      if (expired || !current() || !Array.isArray(push) ||
          !(body.platform ? push.includes(body.platform) : push.some(p => p === 'apns' || p === 'fcm'))) return
      const response = await ctx.io.call({ op: 'request', handle, type, body })
      if (!expired && current()) return response as unknown as Reply
    } finally {
      close()
    }
  }
  try {
    return await Promise.race([send().catch(() => undefined), new Promise<undefined>(resolve => {
      timer = setTimeout(() => resolve(undefined), type === 'device.push.unregister' ? 1500 : 6000)
    })])
  } finally {
    expired = true
    if (timer !== undefined) clearTimeout(timer)
    close()
  }
}

type Wake = { route: string; until: number }

export class PushRoutes {
  private readonly ctx: ClientRuntime
  private active = false
  private draining = false
  private signalled = false
  private wake?: Wake
  private resolving = false
  private generation = 0
  visit = 0
  constructor(ctx: ClientRuntime) { this.ctx = ctx }
  start() {
    this.active = true
    this.drain()
  }
  cancel() {
    this.generation++
    this.wake = undefined
  }
  stop() {
    this.active = false
    this.cancel()
  }
  // Native events are signals only. Pull on startup and foreground too, so
  // a tap before listener installation is handled exactly like a warm tap.
  drain() {
    if (!this.active || !this.ctx.connection.foreground) return
    this.signalled = true
    if (!this.draining) void this.take()
  }
  private async take() {
    this.draining = true
    // Both native queues are bounded. A broken provider returning a
    // constant non-null result must not starve the event loop.
    let remaining = 33
    try {
      do {
        this.signalled = false
        const generation = this.generation
        const route = await this.ctx.io.push!.takePushRoute()
        if (!this.active) return
        if (route === null) break
        if (generation === this.generation && typeof route === 'string' && route.length === 32 && /^[a-f0-9]+$/.test(route))
          this.wake = { route, until: Date.now() + 120_000 }
      } while (this.ctx.connection.foreground && --remaining)
    } catch {
      // A missing or stopped native provider must not break startup.
    } finally {
      this.draining = false
      if (this.signalled) this.drain()
      else this.resume()
    }
  }
  resume() {
    const { client: c, connection } = this.ctx, wake = this.wake
    if (!this.active || !wake || this.resolving || !connection.foreground ||
        (!c.online && c.status !== 'offline') || c.active?.action || this.ctx.management.menu?.stage === 'working') return
    if (Date.now() > wake.until) return this.cancel()
    this.resolving = true
    void this.resolve(wake).catch(() => {}).finally(() => {
      this.resolving = false
      if (this.wake !== wake) this.resume()
    })
  }
  private async resolve(wake: Wake) {
    const { client: c, connection, catalog } = this.ctx
    const prior = c.current, active = c.active
    const valid = () => this.active && this.wake === wake && connection.foreground &&
      Date.now() <= wake.until && !c.active?.action && this.ctx.management.menu?.stage !== 'working'
    const unchanged = () => valid() && prior === c.current && active === c.active
    const body = { route: wake.route }
    let unresolved = false
    const hosts = [prior, ...c.desktops.filter(h => h !== prior)]
    for (const host of hosts) {
      if (!unchanged()) return
      if (!host || host.locked || !host.push?.enabled) continue
      const reply = host === prior
        ? c.online && this.ctx.push.canResolve ? await connection.rpc('device.push.resolve', body) : undefined
        : await temporaryPushRequest(this.ctx, host, 'device.push.resolve', body, unchanged)
      if (!unchanged()) return
      if (!reply) { unresolved = true; continue }
      if (reply.type !== 'device.push.target') continue
      const { agent, session_id } = reply.body
      if (typeof agent !== 'string' || !agent || typeof session_id !== 'string' || !session_id) continue
      if (host !== prior) await c.select(host, true)
      if (!valid() || c.current !== host || !c.online) return
      const lookup = () => {
        const group = catalog.group(agent)
        const row = group?.sessions.find(s => s.id === session_id)
        return group && row && catalog.find(group, row)
      }
      // A retained foreground link can have skipped the directory walk.
      if (!lookup()) await connection.refresh()
      if (!valid() || c.current !== host || !c.online) return
      const room = lookup()
      this.wake = undefined
      if (!room || !catalog.inScope(room) || !catalog.capability(room, 'session.read') || room.action) return
      this.visit++
      this.ctx.management.menu = undefined
      c.justPaired = false
      if (room.queue.length) room.paused = true
      this.ctx.state.open(room, true)
      return
    }
    if (!unresolved && this.wake === wake) this.wake = undefined
  }
}
