import type { ClientRuntime, Room } from './client.ts'
import { GENERAL } from './projects.ts'

export type SessionAction = 'rename' | 'archive' | 'delete'
export type SessionMenu = {
  readonly room: Room
  readonly key: string
  readonly id: string
  readonly project: string
  readonly title: string
  readonly epoch: number
  readonly actions: SessionAction[]
  readonly stage: 'choose' | 'rename' | 'delete' | 'working' | 'desktop' | 'unconfirmed' | 'failed'
}

export function validNewTitle(title: string, previous: string) {
  const next = title.trim()
  return !!next && next !== previous && Array.from(next).length <= 256 && !/[\x00-\x1f\x7f-\x9f]/u.test(next)
}

// Confirmation is scoped to this selection and this connection. No local
// hiding, no guessing from an agent name, no retry after a lost reply.
export class SessionManagement {
  menu?: SessionMenu
  private readonly ctx: ClientRuntime
  private drawer?: { room: Room; agent: 'agy' | 'cc'; busy: boolean; last: number }
  constructor(ctx: ClientRuntime) { this.ctx = ctx }
  watchSessions() {
    // Going back to the list invalidates lastList. A fresh connection
    // already walked it, so don't immediately repeat that read.
    if (this.ctx.client.active || Date.now() - this.ctx.connection.lastList < 1000) return
    let visible = true
    void this.ctx.catalog.refreshVisibleGroup('cc', undefined, () => visible)
    return () => { visible = false }
  }
  watchDrawer(r: Room, selected: string) {
    if (selected !== 'agy' && selected !== 'cc') {
      if (selected === r.agent) void this.refreshDrawer(r)
      return
    }
    const drawer = this.drawer = { room: r, agent: selected, busy: false, last: -Infinity }
    void this.refreshProjects()
    return () => {
      if (this.drawer === drawer) this.drawer = undefined
    }
  }
  async refreshProjects() {
    const d = this.drawer
    if (!d || d.busy || Date.now() - d.last < 9000) return
    d.busy = true
    try {
      await this.ctx.catalog.refreshVisibleGroup(d.agent, d.room, () => this.drawer === d)
    } finally {
      d.busy = false
      d.last = Date.now()
    }
  }
  async refreshDrawer(r: Room) {
    const c = this.ctx.client
    // The start receipt precedes the first idle listing. Opening the drawer
    // must not reset history, wake a sleeping engine or interrupt a live turn.
    if (c.active !== r || !r.id || r.action || r.uncertain || this.menu ||
        !['completed', 'failed', 'cancelled'].includes(r.phase) ||
        !c.capability(r, 'agent.route') || this.available(r).length ||
        !(c.capability(r, 'session.rename') || c.capability(r, 'session.archive') || c.capability(r, 'session.delete'))) return
    await this.ctx.catalog.refreshActions(r)
  }
  pendingDelete(r: Room) {
    if (r.agent !== 'cc') return
    const pending = this.ctx.client.thread(r)?.delete_pending
    if (pending && this.ctx.client.capability(r, 'session.delete-pending')) return pending
  }
  deleteSource(r: Room) {
    const id = this.pendingDelete(r)?.source
    if (!id || id === r.id) return
    return this.ctx.client.group('cc')?.sessions.find(row => row.id === id)?.title
  }
  canOpen(r: Room) {
    return !!this.pendingDelete(r) || this.available(r).length > 0
  }
  available(r: Room): SessionAction[] {
    const c = this.ctx.client
    const row = c.thread(r)
    if (!r.id || !row || row.delete_pending || row.project !== r.project || !c.online || r.action || r.uncertain ||
        r.pending || r.question || r.phase === 'running' || r.phase === 'waiting' || r.phase === 'pending' ||
        !c.capability(r, 'agent.route') || c.permissions.changing(r) || c.modelSettings.changing(r)) return []
    const actions: SessionAction[] = []
    if (row.can_rename === true && c.capability(r, 'session.rename')) actions.push('rename')
    if (row.can_archive === true && c.capability(r, 'session.archive')) actions.push('archive')
    if (row.can_delete === true && c.capability(r, 'session.delete')) actions.push('delete')
    return actions
  }
  open(r: Room) {
    if (this.menu) return
    const actions = this.available(r)
    const waiting = !!this.pendingDelete(r)
    if (!actions.length && !waiting) return
    this.menu = { room: r, key: r.key, id: r.id, project: r.project, title: r.title,
      epoch: this.ctx.connection.generation, actions, stage: waiting ? 'desktop' : 'choose' }
    this.ctx.client.haptic()
    this.ctx.client.emit()
  }
  close(menu: SessionMenu) {
    if (this.menu !== menu || menu.stage === 'working') return
    this.menu = undefined
    this.ctx.client.emit()
  }
  private current(m: SessionMenu, action: SessionAction) {
    const r = m.room
    return this.menu === m && m.epoch === this.ctx.connection.generation &&
      m.id === r.id && m.key === r.key && m.title === r.title && m.project === r.project &&
      m.actions.includes(action) && this.available(r).includes(action)
  }
  choose(m: SessionMenu, action: SessionAction) {
    if (m.stage !== 'choose' || !this.current(m, action)) return
    if (action === 'delete' || action === 'rename') {
      this.menu = { ...m, stage: action }
      this.ctx.client.emit()
      return
    }
    return this.execute(m, 'archive')
  }
  confirmDelete(m: SessionMenu) {
    if (m.stage === 'delete' && this.current(m, 'delete')) return this.execute(m, 'delete')
  }
  async checkDelete(m: SessionMenu) {
    const current = () => this.menu === m && m.epoch === this.ctx.connection.generation &&
      m.room.id === m.id && m.room.key === m.key && m.room.project === m.project
    if (m.stage !== 'desktop' || !current()) return
    const refreshed = await this.ctx.catalog.refreshDeleteStatus(current)
    if (!current() || !refreshed) return
    if (this.ctx.catalog.removed(m.room)) this.close(m)
    else if (!this.pendingDelete(m.room)) {
      this.menu = { ...m, stage: 'unconfirmed' }
      this.ctx.client.emit()
    }
  }
  rename(m: SessionMenu, title: string) {
    if (m.stage === 'rename' && this.current(m, 'rename') && validNewTitle(title, m.title))
      return this.execute(m, 'rename', title.trim())
  }
  private async execute(m: SessionMenu, action: SessionAction, title?: string) {
    const c = this.ctx.client, r = m.room
    const pending: SessionMenu = { ...m, stage: 'working' }
    this.menu = pending
    r.action = 'session.manage'
    ++r.version
    r.historyRequest = undefined
    c.emit()
    const result = await this.ctx.connection.rpc('session.manage', {
      session_id: m.id, project: m.project || GENERAL, action, confirmed: true,
      ...(action === 'rename' && { title }),
    }, r)
    if (this.menu !== pending || this.ctx.connection.generation !== m.epoch) return
    r.action = ''
    const accepted = result?.type === 'session.result' && result.body.accepted === true && result.body.code === 'submitted'
    if (accepted) {
      this.menu = undefined
      if (action === 'rename') this.ctx.catalog.renameConfirmed(r, title!)
      else this.ctx.catalog.removeConfirmed(r)
    } else if (action === 'delete' && r.agent === 'cc' && result?.type === 'session.result' &&
        !result.body.accepted && result.body.code === 'desktop_delete_pending') {
      const waiting: SessionMenu = { ...m, stage: 'desktop', actions: [] }
      this.menu = waiting
      this.ctx.connection.lastList = 0
      c.emit()
      return this.checkDelete(waiting)
    } else {
      const unknown = action === 'delete' && r.agent === 'cc' && result?.type === 'session.result' &&
        result.body.code === 'rejected_or_unknown'
      this.menu = { ...m, stage: unknown ? 'unconfirmed' : 'failed' }
    }
    this.ctx.connection.lastList = 0
    c.emit()
    // A read-only refresh must never interrupt another room's live stream.
    if (!c.active || c.active === r) await c.refresh()
  }
}
