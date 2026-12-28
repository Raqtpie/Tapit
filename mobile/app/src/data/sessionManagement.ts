import type { ClientRuntime, Room } from './client.ts'
import { GENERAL } from './projects.ts'

export type SessionAction = 'archive' | 'delete'
export type SessionMenu = {
  readonly room: Room
  readonly key: string
  readonly id: string
  readonly project: string
  readonly title: string
  readonly epoch: number
  readonly actions: SessionAction[]
  readonly stage: 'choose' | 'delete' | 'working' | 'failed'
}

// Confirmation is scoped to this selection and this connection. No local
// hiding, no guessing from an agent name, no retry after a lost reply.
export class SessionManagement {
  menu?: SessionMenu
  private readonly ctx: ClientRuntime
  constructor(ctx: ClientRuntime) { this.ctx = ctx }
  async refreshDrawer(r: Room) {
    const c = this.ctx.client
    // The start receipt precedes the first idle listing. Opening the drawer
    // must not reset history, wake a sleeping engine or interrupt a live turn.
    if (c.active !== r || !r.id || r.action || r.uncertain || this.menu ||
        !['completed', 'failed', 'cancelled'].includes(r.phase) ||
        !c.capability(r, 'agent.route') || this.available(r).length ||
        !(c.capability(r, 'session.archive') || c.capability(r, 'session.delete'))) return
    await this.ctx.catalog.refreshActions(r)
  }
  available(r: Room): SessionAction[] {
    const c = this.ctx.client
    const row = c.thread(r)
    if (!r.id || !row || row.project !== r.project || !c.online || r.action || r.uncertain ||
        r.pending || r.question || r.phase === 'running' || r.phase === 'waiting' || r.phase === 'pending' ||
        !c.capability(r, 'agent.route') || c.permissions.changing(r) || c.modelSettings.changing(r)) return []
    const actions: SessionAction[] = []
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
    if (action === 'delete') {
      this.menu = { ...m, stage: 'delete' }
      this.ctx.client.emit()
      return
    }
    return this.execute(m, 'archive')
  }
  confirmDelete(m: SessionMenu) {
    if (m.stage === 'delete' && this.current(m, 'delete')) return this.execute(m, 'delete')
  }
  private async execute(m: SessionMenu, action: SessionAction) {
    const c = this.ctx.client, r = m.room
    const pending: SessionMenu = { ...m, stage: 'working' }
    this.menu = pending
    r.action = 'session.manage'
    ++r.version
    r.historyRequest = undefined
    c.emit()
    const result = await this.ctx.connection.rpc('session.manage', {
      session_id: m.id, project: m.project || GENERAL, action, confirmed: true,
    }, r)
    if (this.menu !== pending || this.ctx.connection.generation !== m.epoch) return
    r.action = ''
    const accepted = result?.type === 'session.result' && result.body.accepted === true && result.body.code === 'submitted'
    if (accepted) {
      this.menu = undefined
      this.ctx.catalog.removeConfirmed(r)
    } else {
      this.menu = { ...m, stage: 'failed' }
    }
    this.ctx.connection.lastList = 0
    c.emit()
    // A read-only refresh must never interrupt another room's live stream.
    if (!c.active || c.active === r) await c.refresh()
  }
}
