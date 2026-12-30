import { type Json, type DeviceSnapshot, type Reply, type Room, errorKey } from './session.ts'
import { deviceUsage, type UsageRow } from './deviceUsage.ts'
import type { Client, ClientRuntime } from './client.ts'

const pollDelay = 100
const frameDelay = 8
const quietDelay = 32
const streaming = (r: Room) => r.phase === 'running' || r.phase === 'waiting'

// The native link can outlive a foreground visit. RPCs, approvals and
// confirmation dialogs belong to one visit even when the handle is reused.
export class Connection {
  private readonly ctx: ClientRuntime
  private readonly client: Client
  constructor(ctx: ClientRuntime) {
    this.ctx = ctx
    this.client = ctx.client
  }
  handle = ''
  transport?: 'lan' | 'relay'
  private routePending = false
  // A route notification can arrive during a native download. Count batches
  // on this generation only, including concurrent attachment previews.
  private downloads = 0
  routeChanged() {
    // Re-open through normal recovery. Never move an RPC or upload from
    // one handle to another, even if the OS delivers several path events.
    this.routePending = true
    this.nextRetry = 0
  }
  generation = 0
  private retained?: { device: string; handle: string; at: number; reload: boolean }
  private probing = false
  private passive = false
  private waiting?: Room
  private timer?: ReturnType<typeof setInterval>
  private stream?: { timer: ReturnType<typeof setTimeout>; due: number }
  private polling = false
  private pulseBusy = false
  private lastHello = 0
  private helloRequest = 0
  private usageExpiry?: ReturnType<typeof setTimeout>
  deviceAgents: readonly { name: string; available: boolean }[] = []
  usage?: readonly UsageRow[]
  lastList = 0
  private nextRetry = 0
  retries = 0
  foreground = true
  private refreshing = false
  private closeHandle(handle: string) {
    if (handle) void this.ctx.io.call({ op: 'close', handle }).catch(() => {})
  }
  disconnect() {
    this.waiting = undefined
    this.close()
  }
  private close() {
    this.transport = undefined
    this.closeHandle(this.retained?.handle ?? this.handle)
    this.retained = undefined
    this.suspend()
  }
  private suspend() {
    this.cancelStream()
    if (this.ctx.management.menu?.stage === 'working') this.ctx.noticeKey = 'notice.manageUnknown'
    this.ctx.management.menu = undefined
    this.ctx.catalog.startRecovery.clear()
    this.client.modelSettings.clear()
    this.client.permissions.clear()
    ++this.generation
    this.downloads = 0
    this.probing = false
    this.handle = ''
    this.client.latency = undefined
    this.helloRequest = 0
    this.setDeviceAgents([])
    this.client.status = 'offline'
    this.pulseBusy = false
    this.refreshing = false
    for (const r of this.ctx.state.rooms.values()) {
      // A batch can still be in flight after leaving its room. Close the
      // link to release all staging slots without sending chunks or cancels.
      if (this.retained && r.upload) {
        this.closeHandle(this.retained.handle)
        this.retained = undefined
      }
      if (this.retained && r.action) this.retained.reload = true
      this.ctx.state.suspendRoom(r)
    }
  }
  setPolling(enabled: boolean) {
    this.polling = enabled
    if (!enabled || !this.foreground) {
      this.cancelStream()
      if (this.timer !== undefined) clearInterval(this.timer)
      this.timer = undefined
    } else if (this.timer === undefined) {
      this.timer = setInterval(() => void this.pulse(), 350)
    }
  }
  cancelStream() {
    if (this.stream) clearTimeout(this.stream.timer)
    this.stream = undefined
  }
  canFollow(r: Room) {
    if (!this.polling || !this.foreground || !this.client.online || this.client.active !== r ||
        r.phase !== 'running' || !r.turn || r.turn === 'idle' || r.action || r.uncertain ||
        r.receiptKey === 'receipt.stopSubmitted' || r.receiptKey === 'receipt.stopAllSubmitted' ||
        r.pending || r.question || this.client.desktopApprovalPending(r) ||
        this.client.permissions.changing(r) || this.client.modelSettings.changing(r)) return false
    const caps = this.ctx.catalog.group(r.agent)?.capabilities
    return !!caps?.includes('agent.route') && caps.includes('session.stream') &&
      this.ctx.catalog.capability(r, 'session.read')
  }
  // Follow cursors can consume an already-pushed frame. Yield to gestures
  // between frames and back off on empty heartbeats. Normal polls keep their
  // response-relative delay, including while waiting for a new turn ID.
  scheduleStream(r: Room, quiet = false) {
    if (this.client.active !== r || !this.polling || !this.foreground || !this.client.online) return
    this.cancelStream()
    if (!streaming(r) || r.action || r.uncertain) return
    const waiting = r.phase === 'waiting' && r.requestedAt !== undefined ? Date.now() - r.requestedAt : 0
    const delay = this.canFollow(r) ? (quiet ? quietDelay : frameDelay)
      : waiting > 10_000 ? 1200 : waiting > 2500 ? 500 : pollDelay
    const timer = setTimeout(() => {
      if (this.stream?.timer !== timer) return
      this.stream = undefined
      this.pullStream(r)
    }, delay)
    this.stream = { timer, due: Date.now() + delay }
  }
  private pullStream(r: Room) {
    if (this.polling && this.foreground && this.client.online && !this.refreshing &&
        this.client.active === r && streaming(r) && !r.action && !r.uncertain && !this.ctx.state.reading(r))
      void this.ctx.state.read(r)
  }
  setForeground(value: boolean) {
    if (this.foreground === value) return
    this.foreground = value
    this.setPolling(this.polling)
    if (!this.client.current) return
    if (value) {
      this.ctx.push.foreground()
      void this.connect(true)
    }
    else {
      const r = this.client.active
      if (r?.phase === 'waiting' && (!r.uncertain || r.noteKey === 'note.submittedWaitSync')) this.waiting = r
      if (this.handle) {
        this.retained = {
          device: this.client.current.device, handle: this.handle, at: Date.now(),
          reload: !this.client.online || this.refreshing || !!this.ctx.management.menu ||
            !r?.id || !!r.uncertain || !!r.pending || !!r.question,
        }
      }
      this.suspend()
      this.client.emit()
    }
  }
  private down(err: unknown) {
    const r = this.client.active
    if (r?.phase === 'waiting' && !r.uncertain) this.waiting = r
    this.close()
    this.ctx.issueKey = errorKey(err)
    this.nextRetry = Date.now() + Math.min(30000, 1500 * 2 ** Math.min(this.retries++, 5))
    this.client.emit()
    this.ctx.push.offline()
  }
  async rpc(type: string, body: Json, room?: Room): Promise<Reply | undefined> {
    const epoch = this.generation,
      handle = this.handle
    if (!this.foreground || !handle) return
    // A queued UI callback may fire while the foreground probe owns the
    // native link. Never forward a write or an engine wake during recovery.
    if (this.passive && (!['device.hello', 'session.list', 'session.history', 'session.read', 'session.panel.read'].includes(type) ||
        body.wake || body.intent === 'prepare-start')) return
    try {
      const started = Date.now()
      // session.start, like session.list, already names the agent in its
      // body. Only requests about existing rooms use the frame's route.
      const agent = type === 'session.start' ? undefined : room?.agent
      const res = await this.ctx.io.call({ op: 'request', handle, type, body, ...(agent && { agent }) })
      if (this.generation !== epoch) return
      if (type === 'device.hello' || type === 'session.list') this.client.latency = Date.now() - started
      if (!res.type || !res.body) throw new Error('invalid_frame')
      return res as unknown as Reply
    } catch (e) {
      // Business refusals arrive as session.result. The native bridge drops
      // the request handle on a transport error, including invalid_frame.
      if (epoch === this.generation) {
        if (this.probing) await this.connect(true)
        else this.down(e)
      }
    }
  }
  async downloadFile(room: Room, body: import('./replyFiles.ts').FileDownloadRequest) {
    const epoch = this.generation,
      handle = this.handle
    if (!this.foreground || !handle || this.passive) return
    ++this.downloads
    try {
      const res = await this.ctx.io.call({ op: 'download', handle, agent: room.agent, ...body })
      if (this.generation !== epoch) return
      return res as unknown as import('./replyFiles.ts').FileDownloadBatch
    } catch (e) {
      if (epoch === this.generation) {
        if (this.probing) await this.connect(true)
        else this.down(e)
      }
    } finally {
      if (epoch === this.generation) --this.downloads
    }
  }
  async connect(passive = false) {
    const device = this.client.current?.device
    if (!device || !this.foreground) {
      if (this.retained && this.retained.device !== device) this.disconnect()
      return
    }
    const kept = passive && !this.routePending && this.retained?.device === device ? this.retained : undefined
    this.routePending = false
    if (kept) {
      this.retained = undefined
      this.handle = kept.handle
      this.probing = true
    } else this.close()
    this.passive = passive
    if (!passive && this.waiting !== this.client.active) this.waiting = undefined
    const epoch = this.generation
    this.client.status = kept ? 'syncing' : 'connecting'
    this.ctx.issueKey = undefined
    this.client.emit()
    try {
      let agents: DeviceSnapshot['agents'], push: string[] | undefined
      if (kept) {
        const snap = await this.rpc('device.hello', { device_id: device, after: 0 })
        if (epoch !== this.generation) return
        if (snap?.type !== 'device.snapshot' || !Array.isArray(snap.body.agents)) throw Error('invalid_frame')
        agents = snap.body.agents
        push = snap.body.push
      } else {
        const res = await this.ctx.io.call({ op: 'open', device, prefer_lan: this.client.preferences.preferLAN !== false })
        if (epoch !== this.generation) {
          this.closeHandle(String(res.handle))
          return
        }
        this.handle = String(res.handle)
        this.transport = res.transport === 'lan' || res.transport === 'relay' ? res.transport : undefined
        this.client.status = 'syncing'
        this.client.emit()
        const snapshot = res.snapshot as DeviceSnapshot
        agents = snapshot.agents
        push = snapshot.push
      }
      this.lastHello = Date.now()
      this.setDeviceAgents(agents)
      const active = this.client.active
      // A brief picker visit shouldn't walk thousands of unchanged sessions.
      // Revalidate new drafts, changed capabilities and incomplete catalogs.
      if (!kept || kept.reload || this.lastHello - kept.at >= 9000 || !active?.id ||
          !this.ctx.catalog.inScope(active) || this.client.groups.some(g => g.partial) || this.ctx.catalog.changed(agents))
        await this.ctx.catalog.load(agents)
      if (epoch !== this.generation) return
      const r = this.client.active
      if (r && this.ctx.catalog.inScope(r) && r.id) {
        if (r === this.waiting) {
          // The host accepted a send but hasn't published its new turn yet.
          // Keep readFrame's previous-turn guard, even across a failed probe.
          const version = r.version
          r.phase = 'waiting'
          r.uncertain = false
          r.lastSync = Date.now()
          await this.ctx.state.history(r)
          if (epoch === this.generation && version === r.version && this.client.active === r)
            await this.ctx.state.read(r, true)
        } else if (passive) await this.ctx.state.sync(r)
        else await this.ctx.state.resync(r)
      }
      if (epoch !== this.generation) return
      this.waiting = undefined
      this.passive = false
      this.probing = false
      this.client.status = 'online'
      this.ctx.push.connected(push, true)
      this.retries = 0
      if (r?.id && this.client.active === r && this.ctx.catalog.inScope(r)) {
        this.scheduleStream(r)
        this.ctx.state.refreshSettings(r)
        this.client.refreshTelemetry(r, true)
      }
      this.client.emit()
    } catch (e) {
      if (epoch !== this.generation) return
      if (kept) await this.connect(true)
      else this.down(e)
    }
  }
  private setDeviceAgents(agents: DeviceSnapshot['agents']) {
    // A configured but offline installation has no sessions. Its status
    // must still replace the previous online row before a catalog walk.
    this.deviceAgents = agents.filter(a => !a.available || a.capabilities.includes('session.list'))
      .map(({ name, available }) => ({ name, available }))
    this.setUsage(deviceUsage(agents))
  }
  // Expire individual windows at reset. A stalled heartbeat also ages out
  // the entire observation without scheduling another network request.
  private setUsage(rows: readonly UsageRow[], until = Date.now() + 30000) {
    if (this.usageExpiry !== undefined) clearTimeout(this.usageExpiry)
    this.usage = rows.length ? rows : undefined
    if (!rows.length) return
    const next = Math.min(until, ...rows.map(row => row.resetsAt || until))
    this.usageExpiry = setTimeout(() => {
      if (this.usage !== rows) return
      const now = Date.now()
      this.setUsage(now < until ? rows.filter(row => !row.resetsAt || row.resetsAt > now) : [], until)
      this.client.emit()
    }, Math.max(0, next - Date.now()))
  }
  private async hello() {
    const epoch = this.generation, ticket = ++this.helloRequest
    const res = await this.rpc('device.hello', { device_id: this.client.current!.device, after: 0 })
    if (epoch !== this.generation || ticket !== this.helloRequest) return
    const snapshot = res?.type === 'device.snapshot' ? res.body : undefined
    this.setDeviceAgents(snapshot?.agents ?? [])
    if (snapshot) {
      this.lastHello = Date.now()
      this.ctx.push.connected(snapshot.push)
    }
    this.client.emit()
    return snapshot
  }
  async refresh() {
    if (!this.client.online) {
      if (this.client.status === 'syncing' || this.client.status === 'connecting') return
      await this.connect()
      return
    }
    if (this.refreshing || this.client.active?.action) return
    const epoch = this.generation
    const active = this.client.active, visit = active?.version
    this.refreshing = true
    try {
      const snapshot = await this.hello()
      if (snapshot && epoch === this.generation) {
        if (!await this.ctx.catalog.load(snapshot.agents)) return
        if (epoch === this.generation && active?.id && active === this.client.active &&
            active.version === visit && this.ctx.catalog.inScope(active)) await this.ctx.state.resync(active)
      }
    } finally {
      if (epoch === this.generation) this.refreshing = false
    }
  }
  refreshDevices() {
    if (!this.client.online || this.client.active) return
    // The initial handshake can finish while a provider is still loading.
    // Let the first visit collect that result, then coalesce rapid visits.
    const pending = !this.helloRequest && this.client.groups.some(g =>
      g.capabilities.includes('agent.usage') && !this.usage?.some(row => row.agent === g.name))
    if (pending || Date.now() - this.lastHello >= 3000) return this.pulse(true)
  }
  private async pulse(enteringDevices = false) {
    if (this.pulseBusy || !this.foreground || this.refreshing) return
    if (this.client.status === 'offline' && this.client.current && Date.now() >= this.nextRetry) {
      await this.connect(this.passive)
      return
    }
    if (!this.client.online || !this.client.current || this.client.active?.action) return
    if (this.routePending && !this.downloads) {
      const current = this.client.active
      if (current?.upload || current?.sendingDraft || this.ctx.management.menu?.stage === 'working') return
      if (current?.phase === 'waiting' && !current.uncertain) this.waiting = current
      await this.connect(true)
      return
    }
    const epoch = this.generation
    this.pulseBusy = true
    try {
      const now = Date.now()
      this.ctx.state.sweep(now)
      if (enteringDevices || now - this.lastHello > 11000) {
        const snapshot = await this.hello()
        if (!snapshot || epoch !== this.generation || enteringDevices && this.client.active) return
        const changed = this.ctx.catalog.changed(snapshot.agents)
        // A recovering CC draft can outlive the desktop process. Keep the
        // drawer's other projects current even when its capabilities don't change.
        const browsing = !this.client.active || (!this.client.active.id && this.client.active.agent === 'cc' && !this.ctx.catalog.isCLI(this.client.active) &&
          this.ctx.catalog.capability(this.client.active, 'session.prepare-start'))
        const suspended = this.client.active?.id && !this.ctx.catalog.inScope(this.client.active) ? this.client.active : undefined
        const repair = this.ctx.catalog.group('codex')?.partial && (!this.client.active || !streaming(this.client.active))
        if (changed || suspended || repair || (browsing && now - this.lastList > 9000)) {
          if (!await this.ctx.catalog.load(snapshot.agents)) return
        } else void this.ctx.management.refreshProjects()
        if (epoch !== this.generation || enteringDevices) return
        if (suspended && this.client.active === suspended && this.ctx.catalog.inScope(suspended)) await this.ctx.state.sync(suspended)
      }
      if (epoch !== this.generation) return
      const r = this.client.active
      if (r && !r.id) void this.ctx.catalog.startRecovery.read(r, 'poll')
      if (r?.id && !r.action && !this.ctx.related.historyOnly(r)) {
        if (streaming(r)) {
          // Recover a delayed native timer or a poll skipped during a write.
          if (!this.stream || this.stream.due <= now) this.pullStream(r)
        } else if (this.ctx.state.reading(r)) return
        else if ((!r.loaded || r.phase === 'unknown') && !this.ctx.state.repairHistory(r)) {
          if (now - r.lastSync > 2200 && !r.uncertain && !r.historyRequest) await this.ctx.state.sync(r)
        } else if (!r.uncertain && now - r.lastSync > 1200) {
          await this.ctx.state.read(r)
        }
        if (epoch !== this.generation || this.client.active !== r || r.action) return
        // An explicit Plan exit can require confirmation during a running
        // turn. Only that outstanding interaction still needs permission.read.
        if (!streaming(r)) this.ctx.state.refreshSettings(r, false)
        else if (this.client.permissions.snapshot(r)?.plan_exit === 'waiting' ||
                 this.client.permissions.planExitConfirmation(r)) void this.client.permissions.read(r, false)
      }
    } finally {
      if (epoch === this.generation) this.pulseBusy = false
    }
  }
}
