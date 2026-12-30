import { isScratchProject } from './projects.ts'
import type { Agent, Client, Group, Json, Project, Reply, Room } from './client.ts'

export function supportsStartRecovery(agent?: Agent) {
  return agent?.name === 'cc' && agent.capabilities.includes('session.prepare-start')
}

export function desktopTarget(agent: Agent, p?: Project): p is Project {
  return supportsStartRecovery(agent) && typeof p?.id === 'string' && !!p.id.trim() &&
    !p.origin
}

export function canOpenDraft(agent: Agent, p: Project) {
  if (isScratchProject(agent.name, p)) return false
  return p.can_create === true ||
    (desktopTarget(agent, p) && p.can_create === false && p.can_prepare === true)
}

// Desktop can start a chat through another project's session. Check the
// whole device snapshot, excluding independent CLI targets and their rows.
export function desktopStartHint(g: Group | undefined, online: boolean) {
  if (!online || !g?.available || g.partial || g.name !== 'cc' ||
      !g.capabilities.includes('session.start')) return
  // With CLI targets, session.start alone doesn't imply Desktop creation.
  if (g.capabilities.includes('session.origins') && !supportsStartRecovery(g)) return
  const cli = new Set<string>()
  for (const p of g.projects) {
    if (p.origin === 'cli') cli.add(p.id)
    else if (canOpenDraft(g, p)) return
  }
  if (g.projects.length && cli.size === g.projects.length) return
  let hasSession = false
  for (const row of g.sessions) {
    if (cli.has(row.project)) continue
    // A busy session can become available without any setup.
    if (row.activity === 'running' || row.activity === 'pending') return
    hasSession = true
  }
  return hasSession ? 'sessions.ccStartUnavailable' : 'sessions.ccNeedsSession'
}

type Host = Pick<Client, 'active' | 'capability' | 'group' | 'project' | 'emit'>
type Snapshot = Extract<Reply, { type: 'session.snapshot' | 'session.result' }>
type Visit = { room: Room; openedAt: number; lastRead: number; reading?: Promise<void> }

// Only New Chat and an explicit retry may change the desktop window.
// Refreshes, app resumes and reconnects only read readiness.
export class StartRecovery {
  private host: Host
  private list: (body: Json) => Promise<Snapshot | undefined>
  private publish: (room: Room, group: Group, project: Project) => void
  private visit?: Visit

  constructor(host: Host, list: StartRecovery['list'], publish: StartRecovery['publish']) {
    this.host = host
    this.list = list
    this.publish = publish
  }
  clear() {
    this.visit = undefined
  }
  pending(r: Room) {
    return this.visit?.room === r ? this.visit.reading : undefined
  }
  async retry(r: Room) {
    const visit = this.visit
    if ((visit && visit.room !== r) || r.noteKey !== 'note.ccDesktopOffline') return
    const version = r.version
    if (visit?.reading) await visit.reading
    if (this.visit !== visit || this.host.active !== r || r.id || r.version !== version ||
        r.action || r.uncertain || r.noteKey !== 'note.ccDesktopOffline') return
    this.clear()
    r.noteKey = undefined
    this.host.emit()
    await this.read(r, 'open')
  }
  async notDispatched(r: Room) {
    const g = this.host.group(r.agent), p = this.host.project(r)
    if (this.host.active !== r || r.id || !g || !desktopTarget(g, p)) return
    // The prior offer failed before reaching Desktop. Keep the local draft
    // and selection, but require a new offer before another tap can send.
    this.clear()
    this.publish(r, g, { ...p, can_create: false, can_prepare: false, start_models: undefined })
    await this.read(r, 'refresh')
  }
  async read(r: Room, intent: 'open' | 'refresh' | 'poll') {
    const g = this.host.group(r.agent), p = this.host.project(r)
    if (this.host.active !== r || r.id || r.action || r.uncertain || !g || !desktopTarget(g, p) ||
        !this.host.capability(r, 'session.list')) return
    const fresh = this.visit?.room !== r
    const now = Date.now()
    if (this.visit?.room !== r)
      this.visit = { room: r, openedAt: now, lastRead: intent === 'poll' ? -Infinity : now }
    const visit = this.visit
    const prepare = fresh && intent === 'open' && p.can_create === false && p.can_prepare === true
    // A ready catalog row may predate an engine restart, a new model menu
    // or a busy parent. Recheck the selected project once without waking it.
    const recheck = fresh && intent === 'open' && p.can_create &&
      (this.host.capability(r, 'message.start-options') || this.host.capability(r, 'permission.start'))
    if (intent === 'open' && !prepare && !recheck) return
    if (visit.reading) return visit.reading
    if (intent === 'poll') {
      // A host may publish readiness a heartbeat before the picker. Keep
      // checking for options, less frequently once a draft can be sent.
      const starting = !p.can_create || !p.start_models?.length
      const delay = starting && visit.lastRead - visit.openedAt < 60000 ? 2000 : 11000
      if (now - visit.lastRead < delay) return
    }
    const version = r.version
    visit.reading = this.list({
      agent: 'cc', project: p.id, offset: 0,
      ...(prepare ? { intent: 'prepare-start' } : this.host.capability(r, 'message.start-options') ? { intent: 'start-options' } : {}),
    }).then(reply => {
      if (this.visit !== visit || this.host.active !== r || r.version !== version ||
          r.id || r.action || r.uncertain ||
          !this.host.capability(r, 'session.list')) return
      // An older in-flight directory request may have replaced the Group
      // object. Apply only to a still-authorized target of this same visit.
      const current = this.host.group('cc')
      const project = this.host.project(r)
      if (!current || !desktopTarget(current, project) || p.id !== project.id ||
          (current !== g && !canOpenDraft(current, project))) return
      if (prepare && reply?.type === 'session.result' && !reply.body.accepted && reply.body.code === 'desktop_offline') {
        r.noteKey = 'note.ccDesktopOffline'
        this.host.emit()
        return
      }
      const projects = reply?.type === 'session.snapshot' && reply.body.agent === 'cc'
        ? reply.body.projects : undefined
      const target = projects?.length === 1 ? projects[0] : undefined
      if (!desktopTarget(g, target) || target.id !== p.id || typeof target.can_create !== 'boolean') {
        if (recheck && current === g)
          this.publish(r, current, { ...project, can_create: false, can_prepare: false, start_models: undefined })
        return
      }
      if (r.noteKey === 'note.ccDesktopOffline' && (target.can_create || !target.can_prepare)) {
        r.noteKey = undefined
        this.host.emit()
      }
      const models = target.can_create ? target.start_models : undefined
      this.publish(r, current, { ...project, can_create: target.can_create, can_prepare: target.can_prepare === true,
        start_permissions: target.can_create ? target.start_permissions : undefined, start_models: models })
    }).finally(() => {
      visit.reading = undefined
      visit.lastRead = Date.now()
    })
    return visit.reading
  }
}
