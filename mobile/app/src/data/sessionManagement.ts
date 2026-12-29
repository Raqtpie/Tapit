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
  readonly stage: 'choose' | 'rename' | 'delete' | 'working' | 'failed'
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
  private agyDrawer?: { room: Room; busy: boolean; last: number }
  constructor(ctx: ClientRuntime) { this.ctx = ctx }
  watchDrawer(r: Room, selected: string) {
    if (selected !== 'agy') {
      if (selected === r.agent) void this.refreshDrawer(r)
      return
    }
    const drawer = this.agyDrawer = { room: r, busy: false, last: -Infinity }
    void this.refreshProjects()
    return () => {
      if (this.agyDrawer === drawer) this.agyDrawer = undefined
    }
  }
  async refreshProjects() {
    const d = this.agyDrawer
    if (!d || d.busy || Date.now() - d.last < 9000) return
    d.busy = true
    try {
      await this.ctx.catalog.refreshAGY(d.room, () => this.agyDrawer === d)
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
  available(r: Room): SessionAction[] {
    const c = this.ctx.client
    const row = c.thread(r)
    if (!r.id || !row || row.project !== r.project || !c.online || r.action || r.uncertain ||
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
    if (!actions.length) return
    this.menu = { room: r, key: r.key, id: r.id, project: r.project, title: r.title,
      epoch: this.ctx.connection.generation, actions, stage: 'choose' }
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
    } else {
      this.menu = { ...m, stage: 'failed' }
    }
    this.ctx.connection.lastList = 0
    c.emit()
    // A read-only refresh must never interrupt another room's live stream.
    if (!c.active || c.active === r) await c.refresh()
  }
}
