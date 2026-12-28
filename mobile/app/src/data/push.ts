import type { ClientRuntime, Desktop, Reply } from './client.ts'
import { PushRoutes, temporaryPushRequest } from './pushRoutes.ts'

type Platform = 'apns' | 'fcm'
type Permission = 'unavailable' | 'denied' | 'prompt' | 'granted'
type Token = { platform: Platform; token: string }
type Status = { platform: Platform; state: Permission; token?: string }
export type PushBridge = {
  pushStatus(requestPermission: boolean): Promise<Status>
  takePushRoute(): Promise<string | null>
  openPushSettings(): Promise<void>
  addListener(event: 'onPushRoute' | 'onPushToken', listener: () => void): { remove(): void }
}

export type PushPreferences = { enabled: boolean; approval: boolean; done: boolean }
const defaults: PushPreferences = { enabled: false, approval: true, done: true }

// The only part of a subscription which may cross the storage boundary.
export function pushPreferences(value: unknown): PushPreferences | undefined {
  if (!value || typeof value !== 'object') return
  const { enabled, approval, done } = value as PushPreferences
  if (typeof enabled === 'boolean' && typeof approval === 'boolean' && typeof done === 'boolean' &&
      (!enabled || approval || done)) return { enabled, approval, done }
}

function changed(p: PushPreferences, key: keyof PushPreferences, value: boolean) {
  const next = { ...p, [key]: value }
  if (!next.approval && !next.done) {
    if (key === 'enabled' && value) return { ...defaults, enabled: true }
    next.enabled = false
  }
  return next
}

function tokenOf(status?: Status): Token | undefined {
  if (!status) return
  const { platform, token } = status
  if (typeof token !== 'string' || !/^[!-~]{1,4096}$/.test(token) || token.includes('://')) return
  if (platform === 'fcm' || (platform === 'apns' && /^(?:[a-f0-9]{2})+$/i.test(token)))
    return { platform, token }
}

const events = (p: PushPreferences) => [p.approval && 'approval', p.done && 'done'].filter(Boolean)
const ok = (reply?: Reply) => reply?.type === 'session.result' && reply.body.code === 'ok'
type Registration = Token & { prefs: PushPreferences }

// The native module owns the OS token. Keep only the latest acknowledged
// registration per paired computer in memory, never in a published view.
export class PushSync {
  private readonly ctx: ClientRuntime
  private readonly routes: PushRoutes
  private listeners: { remove(): void }[] = []
  private platforms: Platform[] = []
  private status?: Status
  private registrations = new WeakMap<Desktop, Registration | null>()
  private forgetting = new WeakSet<Desktop>()
  private pending?: { host: Desktop; prefs: PushPreferences }
  private failed?: Desktop
  private active = false
  private tokenChanged = false
  private work: Promise<void> = Promise.resolve()
  private rotations: Promise<void> = Promise.resolve()
  private epoch = 0
  constructor(ctx: ClientRuntime) {
    this.ctx = ctx
    this.routes = new PushRoutes(ctx)
  }
  get canResolve() { return this.platforms.length > 0 }
  cancelRoute() { this.routes.cancel() }
  switching() {
    // An OS prompt or token read started on another device cannot change
    // the new selection, even if the user immediately switches back.
    this.epoch++
    this.pending = this.failed = undefined
  }
  get visit() { return this.routes.visit }
  get view() {
    const c = this.ctx.client, host = c.current
    const state = !this.status || this.status.state === 'unavailable' ? 'unavailable'
      : !c.online ? 'offline'
      : !this.platforms.includes(this.status.platform) ? 'unsupported'
      : this.status.state
    const prefs = host && this.registrations.get(host)?.prefs
    const enabled = state === 'granted' && !!prefs?.enabled
    return {
      state, enabled, approval: enabled && !!prefs?.approval, done: enabled && !!prefs?.done,
      busy: !!host && (this.pending?.host === host || this.forgetting.has(host)),
      failed: !!host && this.failed === host,
    } as const
  }
  start() {
    const bridge = this.ctx.io.push
    if (!bridge || this.active) return
    this.active = true
    try {
      this.listeners.push(bridge.addListener('onPushRoute', () => this.routes.drain()))
      this.listeners.push(bridge.addListener('onPushToken', () => this.refresh(true)))
      // A token can change while the process is dead. Check other opted-in
      // computers once after launch, even when no signal was delivered.
      this.tokenChanged = true
      this.routes.start()
    } catch {
      this.dispose()
    }
  }
  dispose() {
    this.active = false
    this.epoch++
    this.listeners.forEach(s => s.remove())
    this.listeners = []
    this.routes.stop()
    this.pending = this.status = this.failed = undefined
    this.work = this.rotations = Promise.resolve()
    this.tokenChanged = false
    this.registrations = new WeakMap()
  }
  connected(push?: string[], reconnect = false) {
    if (!this.active) return
    const next = (['fcm', 'apns'] as const).filter(p => Array.isArray(push) && push.includes(p))
    const different = next.join() !== this.platforms.join()
    this.platforms = next
    if (reconnect || different) {
      this.refresh()
      this.ctx.client.emit()
    }
    this.routes.resume()
  }
  foreground() {
    if (!this.active) return
    this.tokenChanged = true
    this.routes.drain()
  }
  offline() {
    if (!this.active) return
    if (this.tokenChanged) this.refresh()
    this.routes.resume()
  }
  openSettings() {
    if (this.view.state === 'denied') void this.ctx.io.push?.openPushSettings().catch(() => {})
  }
  // A permission sheet can background React Native. Its result belongs to
  // this desktop only. A later online snapshot completes the pending change.
  change(host: Desktop, key: keyof PushPreferences, value: boolean) {
    const view = this.view
    if (!this.active || this.ctx.client.current !== host || view.busy ||
        (view.state !== 'granted' && view.state !== 'prompt') ||
        (key !== 'enabled' && !view.enabled) || view[key] === value) return
    const prefs = changed(host.push ?? defaults, key, value)
    this.pending = { host, prefs }
    this.failed = undefined
    this.ctx.client.emit()
    return this.enqueue(host, key === 'enabled' && value)
  }
  private refresh(rotated = false) {
    if (rotated) this.tokenChanged = true
    const host = this.ctx.client.current
    if (host && this.active && this.ctx.connection.foreground) void this.enqueue(host, false)
  }
  // Serialize token changes with edits. A delayed registration must not
  // undo an opt-out or overwrite a more recent notification preference.
  private enqueue(host: Desktop, request: boolean) {
    const epoch = this.epoch, edit = this.pending
    this.work = this.work.then(async () => {
      if (epoch !== this.epoch || !this.active || !this.ctx.connection.foreground ||
          host !== this.ctx.client.current || this.forgetting.has(host)) return
      const status = await this.ctx.io.push!.pushStatus(request)
      if (epoch !== this.epoch || this.forgetting.has(host) || host !== this.ctx.client.current) return
      const previous = this.status
      this.status = status
      if (previous?.token && previous.token !== status.token) this.tokenChanged = true
      // A passive read started before a tap must not consume the tap or
      // clear the pending OS prompt before its own result arrives.
      if (edit !== this.pending && this.pending) return
      if (status.state !== 'granted') this.pending = undefined
      if (!this.ctx.connection.foreground) return
      if (this.tokenChanged && status.state === 'granted') {
        const token = tokenOf(status)
        if (token) {
          this.tokenChanged = false
          this.rotations = this.rotations.then(() => this.rotateOthers(host, token, epoch)).catch(() => {})
        }
      }
      if (!this.ctx.client.online) return
      if (!this.platforms.includes(status.platform)) {
        this.pending = undefined
        return
      }
      const prefs = this.pending?.host === host ? this.pending.prefs : host.push
      if (prefs) await this.sync(host, prefs, status, epoch)
    }).catch(() => {
      if (epoch !== this.epoch) return
      this.failed = host
      if (this.pending === edit) this.pending = undefined
    }).finally(() => {
      if (epoch === this.epoch) this.ctx.client.emit()
    })
    return this.work
  }
  private async sync(host: Desktop, prefs: PushPreferences, status: Status, epoch: number) {
    const last = this.registrations.get(host)
    const edit = this.pending?.host === host && this.pending.prefs === prefs
    const enable = prefs.enabled && status.state === 'granted'
    if (!edit && (!prefs.enabled || status.state === 'unavailable' || (!enable && last === null))) return
    const token = enable ? tokenOf(status) : (last ?? tokenOf(status))
    if (!token) {
      if (edit) this.pending = undefined
      if (enable) this.failed = host
      return
    }
    if (!edit && enable && last?.token === token.token && last.platform === token.platform &&
        last.prefs === prefs) return
    const body = { platform: token.platform, token: token.token }
    const reply = enable
      ? await this.ctx.connection.rpc('device.push.register', { ...body, events: events(prefs) })
      : await this.ctx.connection.rpc('device.push.unregister', body)
    if (epoch !== this.epoch || this.forgetting.has(host) || host !== this.ctx.client.current) return
    if (!reply && !this.ctx.client.online) return
    if (edit) this.pending = undefined
    if (!ok(reply)) {
      this.failed = host
      return
    }
    this.failed = undefined
    this.registrations.set(host, enable ? { ...body, prefs } : null)
    if (edit) {
      host.push = prefs
      await this.ctx.io.call({ op: 'metadata', device: host.device, push: prefs }).catch(() => {
        this.ctx.noticeKey = 'notice.settingsSessionOnly'
      })
    }
  }
  private async rotateOthers(selected: Desktop, token: Token, epoch: number) {
    for (const host of this.ctx.client.desktops) {
      if (host === selected || host.locked || !host.push?.enabled || this.forgetting.has(host)) continue
      const prefs = host.push, last = this.registrations.get(host)
      if (last?.token === token.token && last.platform === token.platform && last.prefs === prefs) continue
      const current = () => this.active && this.epoch === epoch && this.ctx.connection.foreground && selected === this.ctx.client.current &&
        !this.forgetting.has(host) && this.ctx.client.desktops.includes(host) && host.push === prefs &&
        this.status?.state === 'granted' && this.status.token === token.token
      if (!current()) return
      const reply = await temporaryPushRequest(this.ctx, host, 'device.push.register',
        { ...token, events: events(prefs) }, current)
      if (ok(reply) && current()) this.registrations.set(host, { ...token, prefs })
    }
  }
  async forget(host: Desktop) {
    this.routes.cancel()
    if (!this.active || host.locked || (!host.push?.enabled && this.pending?.host !== host)) return
    this.forgetting.add(host)
    if (this.pending?.host === host) this.pending = undefined
    const epoch = this.epoch
    let timer: ReturnType<typeof setTimeout> | undefined
    const current = () => this.active && this.epoch === epoch && this.forgetting.has(host) &&
      this.ctx.connection.foreground && this.ctx.client.desktops.includes(host)
    const remove = async () => {
      // Do not race a registration currently on this same native link.
      if (this.ctx.client.current === host) await this.work
      const token = this.registrations.get(host) ?? tokenOf(this.status) ??
        tokenOf(await this.ctx.io.push!.pushStatus(false))
      if (!token || !current()) return
      const body = { platform: token.platform, token: token.token }
      if (host !== this.ctx.client.current)
        await temporaryPushRequest(this.ctx, host, 'device.push.unregister', body, current)
      else if (this.ctx.client.online && this.platforms.includes(token.platform))
        await this.ctx.connection.rpc('device.push.unregister', body)
    }
    try {
      // Local unpairing must remain possible even with an unreachable host.
      await Promise.race([remove().catch(() => {}), new Promise<void>(resolve => {
        timer = setTimeout(resolve, 1800)
      })])
    } finally {
      if (timer !== undefined) clearTimeout(timer)
      this.registrations.delete(host)
      this.forgetting.delete(host)
    }
  }
}
