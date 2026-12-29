import type { ClientRuntime } from './client.ts'
import { type PanelItem, isChat, parsePanel } from './panel.ts'
import { GENERAL } from './projects.ts'
import { type Room, room, roomKey } from './session.ts'

type Visit = { source: Room; target: Room; item: PanelItem; generation: number; probed?: number }

// A panel can authorize an exact destination without making it a root chat.
// Keep the link for this navigation path only. The normal room cache still
// owns drafts, pending receipts and queues for the device + agent + real ID.
export class RelatedSessions {
  private readonly ctx: ClientRuntime
  private path: Visit[] = []
  private check?: { path: Visit[] }
  private readonly restrictedParents = new Set<Room>()
  constructor(ctx: ClientRuntime) { this.ctx = ctx }

  clear() {
    this.path = []
    this.check = undefined
    this.restrictedParents.clear()
  }
  private visit(r: Room) { return this.path.find(v => v.target === r) }
  item(r: Room) { return this.visit(r)?.item }
  source(r: Room) { return this.visit(r)?.source }
  contains(r: Room) { return !!this.visit(r) }
  checking(r: Room) { return this.check?.path === this.path && this.contains(r) }
  keeps(r: Room) { return this.path[0]?.source === r || this.contains(r) }
  historyOnly(r: Room) {
    const v = this.visit(r)
    return !!v && (v.item.kind === 'agent' || !this.ctx.catalog.group(r.agent)?.capabilities.includes('session.read'))
  }
  readOnly(r: Room) {
    if (this.restrictedParents.has(r)) return true
    const v = this.visit(r)
    return !!v && (v.item.can_send !== true || this.historyOnly(r) || !this.inScope(r) ||
      !this.ctx.catalog.group(r.agent)?.capabilities.includes('message.send'))
  }
  permits(r: Room, key: string) {
    if (!this.readOnly(r) && !this.checking(r)) return true
    return key === 'agent.route' || key === 'session.history' ||
      (!this.historyOnly(r) && (key === 'session.read' || key === 'session.panel'))
  }
  private bound(v: Visit) {
    const { source, target, item } = v
    const { catalog, state } = this.ctx
    const caps = catalog.group(source.agent)?.capabilities
    const row = catalog.thread(target)
    return !!caps?.includes('agent.route') && caps.includes('session.panel') && caps.includes('session.history') &&
      target.agent === source.agent && state.rooms.get(target.key) === target &&
      item.session_id === target.id && item.project === (target.project || GENERAL) &&
      (!row || row.project === target.project) && catalog.inScope(source)
  }
  inScope(r: Room): boolean {
    const v = this.visit(r)
    return !!v && v.generation === this.ctx.connection.generation && this.bound(v)
  }
  open(item: PanelItem, source: Room) {
    const { client, catalog, connection, state, panel } = this.ctx
    const host = client.current
    if (!host || source !== client.active || !source.id || this.checking(source) || !panel.allows(source, item) ||
        !catalog.capability(source, 'agent.route') || !catalog.capability(source, 'session.panel') ||
        !catalog.capability(source, 'session.history')) return false
    const id = item.session_id, project = item.project
    if (!id || id === source.id || !project || (!isChat(item.kind) && item.kind !== 'agent')) return false
    const key = roomKey(host.device, source.agent, 'chat', id)
    const target = state.rooms.get(key) ?? room(key, source.agent, project, id, item.title)
    if ((target.project || GENERAL) !== project || target.action || target.sendingDraft || target.picking) return false
    // A link back to the parent should unwind a visit, not create a cycle.
    if (this.path.some(v => v.source === target)) {
      if (item.kind !== 'parent' || this.path.at(-1)?.source !== target) return false
      // Honor a read-only parent link even when returning to a listed chat.
      if (!item.can_send) this.restrictedParents.add(target)
      client.back()
      return client.active === target
    }
    if (!state.rooms.has(key)) state.rooms.set(key, target)
    const visit = { source, target, item, generation: connection.generation }
    if (!this.bound(visit)) return false
    this.restrictedParents.delete(target)
    if (!catalog.thread(target)) target.title = item.title
    if (target.queue.length) target.paused = true
    client.push.cancelRoute()
    this.path = [...this.path, visit]
    state.open(target, false, 'related')
    return true
  }
  back() {
    const { client, catalog, state } = this.ctx
    if (this.path.at(-1)?.target !== client.active) return false
    while (this.path.length) {
      const { source, target } = this.path.at(-1)!
      this.restrictedParents.delete(target)
      this.path = this.path.slice(0, -1)
      if (catalog.inScope(source)) {
        state.open(source, false, 'return')
        return true
      }
    }
    return false
  }
  private async lookup({ source, item }: Visit) {
    const reply = await this.ctx.connection.rpc('session.panel.read', {
      session_id: source.id, project: source.project || GENERAL,
    }, source)
    if (reply?.type !== 'session.panel') return
    const panel = parsePanel(reply.body, source)
    if (!panel) return
    const row = panel.items.find(v => v.kind === item.kind && v.id === item.id)
    if (!row && panel.incomplete) return
    return row?.session_id === item.session_id && row?.project === item.project && row?.can_open === true ? row : null
  }
  // A fresh list can remove the root, change projects or drop capabilities.
  // Re-establish each hop in order before reading the target on a new link.
  async revalidate(current: () => boolean) {
    const path = this.path
    // On the same link keep the local editor alive while writes are
    // disabled. A new connection still has no grant until each hop passes.
    const check = this.check = { path }
    this.ctx.client.emit()
    try {
      for (const visit of path) {
        if (path !== this.path || !current()) return
        const item = this.bound(visit) && await this.lookup(visit)
        if (path !== this.path || !current() || this.check !== check) return
        if (!item) {
          visit.generation = -1
          return
        }
        visit.item = item
        visit.generation = this.ctx.connection.generation
      }
    } finally {
      if (this.check === check) {
        this.check = undefined
        this.ctx.client.emit()
      }
    }
  }
  // Only a tap on an explicitly indexed, unloaded Claude conversation
  // can request Desktop activation. Agents and parent links stay passive.
  canWakeRelated(r: Room) {
    const item = this.item(r)
    return r.agent === 'cc' && (item?.kind === 'side' || item?.kind === 'child') && item.status === 'notLoaded' &&
      item.can_open === true && !item.can_send && this.inScope(r) && !this.checking(r)
  }
  // Hosts can omit direct input on an unloaded chat. Only a fresh
  // explicit offer for this same destination may enable its composer.
  async afterLoad(r: Room) {
    const visit = this.path.at(-1)
    if (!visit || visit.target !== r || this.checking(r) || (r.agent !== 'codex' && !this.canWakeRelated(r)) || !isChat(visit.item.kind) ||
        visit.item.can_send || !r.loaded || r.phase === 'unknown' || !this.inScope(r) || visit.probed === visit.generation) return
    visit.probed = visit.generation
    const version = r.version, offer = visit.item
    const item = await this.lookup(visit)
    if (this.path.at(-1) !== visit || this.checking(r) || version !== r.version || visit.item !== offer || !this.inScope(r)) return
    // An incomplete index cannot revoke the already authorized read or
    // infer write access. A confirmed missing or changed link revokes both.
    if (item === undefined) return
    if (item === null) {
      this.ctx.noticeKey = 'notice.sessionUnauthorized'
      this.back()
      return
    }
    visit.item = item
  }
}
