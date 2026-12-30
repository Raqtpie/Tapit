import { canOpenDraft, desktopTarget, StartRecovery } from './startRecovery.ts'
import { t } from '../i18n.ts'
import { GENERAL, generalRoom, isGeneral, hasHostTitle } from './projects.ts'
import { type Agent, type Project, type Thread, type Group, type Room, roomKey, room, validPick, draftDefault } from './session.ts'
import type { Client, ClientRuntime } from './client.ts'

const listable = (agent: Agent) => agent.available && agent.capabilities.includes('session.list')

// Device snapshots and per-project readiness share the catalog, but have independent requests.
export class SessionCatalog {
  private readonly ctx: ClientRuntime
  private readonly client: Client
  readonly startRecovery: StartRecovery
  constructor(ctx: ClientRuntime) {
    this.ctx = ctx
    this.client = ctx.client
    this.startRecovery = new StartRecovery(ctx.client, async body => {
      const ticket = ++this.readinessRequest
      const catalogAtRequest = this.catalogRequest
      const page = await this.ctx.connection.rpc('session.list', body)
      if (ticket !== this.readinessRequest || this.appliedCatalog > catalogAtRequest) return
      return page?.type === 'session.snapshot' || page?.type === 'session.result' ? page : undefined
    }, (r, g, p) => this.updateDraft(r, g, p))
  }
  private readonly threads = new WeakMap<Thread[], Map<string, Thread>>()
  private readonly projects = new WeakMap<Project[], Map<string, Project>>()
  private catalogRooms?: { groups: Group[]; version: number; rows: Room[] }
  snapshots = new Map<string, Group[]>()
  creationVersion = 0
  // A global catalog and a project-specific readiness check can overlap.
  // Only the newest request may change the active project's offer.
  private catalogRequest = 0
  private loading?: number
  private appliedCatalog = 0
  private readinessRequest = 0
  private readonly offers = new WeakMap<Room, number>()
  foldVersion = 0
  toggledGroups = new Map<string, Set<string>>()
  remember(r: Room) {
    const h = this.client.current
    if (!h || r !== this.client.active || !r.id || !this.inScope(r)) return
    const row = this.thread(r)
    if (!row) return
    const steps = row.steps
    if (r.seenSteps === steps && h.trail?.[r.key]?.seen === r.seen) return
    r.seenSteps = steps
    const history = { ...h.trail, [r.key]: { seen: r.seen ?? Date.now(), steps } }
    // Read-only markers must not compete with the most recent visits.
    const visited = Object.keys(history).filter(key => history[key].seen)
      .sort((a, b) => history[b].seen - history[a].seen)
    for (const key of visited.slice(80)) delete history[key]
    h.trail = history
    void this.ctx.io.call({ op: 'metadata', device: h.device, trail: h.trail }).catch(() => {})
  }
  group(name: string) {
    return this.client.groups.find((g) => g.name === name)
  }
  changed(agents: Agent[]) {
    // The device snapshot also contains offline installations. Compare the
    // same projection as load() so they don't force a full walk every hello.
    const visible = agents.filter(listable)
    return visible.length !== this.client.groups.length || visible.some((agent, i) => {
      const current = this.client.groups[i]
      return agent.name !== current.name || agent.capabilities.length !== current.capabilities.length ||
        agent.capabilities.some(cap => !current.capabilities.includes(cap))
    })
  }
  // Catalog arrays are replaced on refresh and acknowledged creation. Index by
  // array identity so a late catalog cannot bleed into a different desktop.
  thread(r: Room) {
    const rows = this.group(r.agent)?.sessions
    if (!rows || !r.id) return
    let index = this.threads.get(rows)
    if (!index) {
      index = new Map(rows.map((row) => [row.id, row]))
      this.threads.set(rows, index)
    }
    return index.get(r.id)
  }
  projectById(g: Group, id: string) {
    let index = this.projects.get(g.projects)
    if (!index) {
      index = new Map(g.projects.map((p) => [p.id, p]))
      this.projects.set(g.projects, index)
    }
    return index.get(id)
  }
  removed(r: Room) {
    const host = this.client.current
    if (!host || !r.id || roomKey(host.device, r.agent, 'chat', r.id) !== r.key) return false
    const group = this.group(r.agent)
    return !!group?.available && !group.partial && !this.thread(r)
  }
  project(r: Room) {
    const id = isGeneral(r.project) ? GENERAL : r.project
    const g = this.group(r.agent)
    return g && this.projectById(g, id)
  }
  projectName(r: Room) {
    return generalRoom(this, r) ? t('project.general') : this.project(r)?.name || t('project.fallback')
  }
  capability(r: Room, key: string) {
    const g = this.group(r.agent)
    return this.client.online && !!g?.available && g.capabilities.includes(key) && this.inScope(r) &&
      this.ctx.related.permits(r, key) &&
      (key !== 'session.start' || this.project(r)?.can_create === true)
  }
  inScope(r: Room): boolean {
    if (!this.client.current || this.ctx.state.rooms.get(r.key) !== r ||
        r.key !== roomKey(this.client.current.device, r.agent, r.id ? 'chat' : 'draft', r.id || r.project)) return false
    if (this.ctx.related.contains(r)) return this.ctx.related.inScope(r)
    if (r.id) {
      const row = this.thread(r)
      return !!row && row.project === r.project
    }
    const group = this.group(r.agent), project = this.project(r)
    return !!group?.available && group.capabilities.includes('session.start') && !!project &&
      (canOpenDraft(group, project) || (this.client.active === r && desktopTarget(group, project)))
  }
  canCreate(g: Group, p: Project) {
    return (this.client.online &&
        this.group(g.name) === g &&
        g.available &&
        g.capabilities.includes('session.start') &&
        !!p.id &&
        this.projectById(g, p.id) === p && canOpenDraft(g, p))
  }
  get all() {
    const cached = this.catalogRooms
    if (cached?.groups === this.client.groups && cached.version === this.creationVersion) return cached.rows
    const rows = this.client.groups.flatMap((g) =>
      g.sessions.map((t) => this.find(g, t)).filter((r): r is Room => !!r),
    )
    this.catalogRooms = { groups: this.client.groups, version: this.creationVersion, rows }
    return rows
  }
  // The session list starts with folded projects. The side drawer starts open.
  expanded(view: 'agent' | 'sessions' | 'drawer', agent: string, project = '') {
    const changed =
      this.client.current &&
      this.toggledGroups.get(this.client.current.device)?.has(JSON.stringify([view, agent, project]))
    return view === 'sessions' ? !!changed : !changed
  }
  toggleGroup(view: 'agent' | 'sessions' | 'drawer', agent: string, project = '') {
    if (!this.client.current) return
    const key = JSON.stringify([view, agent, project])
    const changed = this.toggledGroups.get(this.client.current.device) ?? new Set<string>()
    if (changed.has(key)) changed.delete(key)
    else changed.add(key)
    this.toggledGroups.set(this.client.current.device, changed)
    ++this.foldVersion
    this.client.emit()
  }
  find(g: Group, t: Thread) {
    return this.ctx.state.rooms.get(roomKey(this.client.current!.device, g.name, 'chat', t.id))
  }
  get recent() {
    return this.all
      .filter((r) => r.seen)
      .sort((a, b) => b.seen! - a.seen!)
      .slice(0, 4)
  }
  renameConfirmed(r: Room, title: string) {
    const host = this.client.current
    if (!host || this.ctx.state.rooms.get(r.key) !== r) return
    ++this.creationVersion
    r.title = title
    r.initialTitle = false
    this.client.groups = this.client.groups.map(g => g.name === r.agent ? {
      ...g, sessions: g.sessions.map(s => s.id === r.id && s.project === r.project ? { ...s, title } : s),
    } : g)
    this.snapshots.set(host.device, this.client.groups)
  }
  removeConfirmed(r: Room) {
    const h = this.client.current
    if (!h || this.ctx.state.rooms.get(r.key) !== r) return
    // Invalidate pre-mutation requests, including the same key in a stale page.
    ++this.creationVersion
    if (this.client.active === r) this.ctx.state.leaveActive()
    this.client.uploads.discard(r)
    this.ctx.state.rooms.delete(r.key)
    this.client.groups = this.client.groups.map(g => g.name !== r.agent ? g : {
      ...g, sessions: g.sessions.filter(row => row.id !== r.id || row.project !== r.project),
    })
    this.snapshots.set(h.device, this.client.groups)
    if (h.trail?.[r.key]) {
      const trail = { ...h.trail }
      delete trail[r.key]
      h.trail = trail
      void this.ctx.io.call({ op: 'metadata', device: h.device, trail }).catch(() => {})
    }
  }
  markRead() {
    if (!this.client.current || !this.client.online) return
    const h = this.client.current
    const trail = { ...h.trail }
    const listed = new Set<string>()
    for (const r of this.all) {
      listed.add(r.key)
      const steps = this.thread(r)?.steps
      if (steps == null) continue
      r.seenSteps = steps
      // Zero records a read position without adding an unvisited chat to Recents.
      if (trail[r.key]?.steps !== steps) trail[r.key] = { seen: r.seen ?? 0, steps }
    }
    if (!this.client.groups.some(g => g.partial)) {
      for (const key of Object.keys(trail)) if (!trail[key].seen && !listed.has(key)) delete trail[key]
    }
    h.trail = trail
    void this.ctx.io.call({ op: 'metadata', device: h.device, trail }).catch(() => {})
    this.client.emit()
  }
  unread(r: Room) {
    const step = this.thread(r)?.steps
    return step == null || r.seenSteps == null ? undefined : step > r.seenSteps
  }
  get actionsKnown() {
    return (
      this.client.online &&
      this.client.groups.length > 0 &&
      !this.client.groups.some((g) => g.partial) &&
      this.all.every((r) => r.phase !== 'unknown' && Date.now() - r.lastSync < 30000)
    )
  }
  get unreadKnown() {
    return (
      this.client.online &&
      this.client.groups.length > 0 &&
      !this.client.groups.some((g) => g.partial) &&
      this.all.every((r) => this.unread(r) !== undefined)
    )
  }
  // Every agent can reorder a live list during paging. Rebuild a suspect
  // walk from zero: two offset walks must never be spliced together.
  private async collect(agent: Agent, current: () => boolean) {
    const { name, available, capabilities } = agent
    const group: Group = { name, available, capabilities, projects: [], sessions: [], models: [] }
    const byId = new Map<string, Thread>()
    this.threads.set(group.sessions, byId)
    const activity = agent.capabilities.includes('session.activity')
    const repeatsProjects = name === 'codex' || name === 'agy'
    let failed = false
    let offset = 0
    for (;;) {
      const page = await this.ctx.connection.rpc('session.list', {
        agent: agent.name,
        offset,
        ...(agent.capabilities.includes('message.start-options') && { intent: 'start-options' }),
      })
      if (!page || !current()) return
      if (page.type !== 'session.snapshot' || page.body.agent !== agent.name) {
        failed = true
        group.partial = true
        // A temporary listing failure is not a new authorization. Keep
        // only the open local draft editable until the next good snapshot.
        const draft = this.client.active
        if (!offset && draft && !draft.id && draft.agent === agent.name) {
          const target = this.project(draft)
          if (desktopTarget(agent, target))
            group.projects = [{ ...target, can_create: false, can_prepare: false, start_models: undefined }]
        }
        break
      }
      if (!offset) {
        group.projects = page.body.projects ?? []
        group.models = page.body.models ?? []
        group.startDefault = draftDefault(agent, page.body)
      } else if (repeatsProjects) {
        // Both agents repeat the complete project scope on every page. A changed
        // scope invalidates the earlier rows and their creation permissions.
        const projects = page.body.projects ?? []
        if (group.projects.length !== projects.length || projects.some(p => {
          const first = this.projectById(group, p.id)
          return !first || first.can_create !== p.can_create || first.name !== p.name
        })) {
          group.partial = true
          group.projects = []
          group.sessions = []
          break
        }
      }
      if (activity && page.body.summary) {
        group.summaryTime = Math.min(group.summaryTime ?? Infinity, page.body.summary.as_of_ms)
        if (page.body.summary.incomplete && !offset && !page.body.more && !page.body.summary.unknown)
          group.partial = true
      }
      const previousCount = group.sessions.length
      for (const t of page.body.sessions) {
        if (!activity || !page.body.summary) t.activity = 'unknown'
        const previous = byId.get(t.id)
        if (previous) {
          if (previous.project !== t.project) {
            // The same session cannot authorize two project bindings.
            return { group: { ...group, sessions: [], projects: [], partial: true }, verify: true }
          }
          if (previous.activity !== t.activity) previous.activity = 'unknown'
          group.partial = true
        } else {
          byId.set(t.id, t)
          group.sessions.push(t)
        }
      }
      if (!page.body.more) break
      // Follow the host's actual row count even on short pages. Stop a
      // repeated page without arbitrarily truncating a large catalog.
      if (previousCount === group.sessions.length) {
        group.partial = true
        break
      }
      offset += page.body.sessions.length
    }
    const prior = this.group(agent.name)
    const lost = offset > 0 && prior?.sessions.some(row => !byId.has(row.id))
    // A usable but incomplete first visit can render immediately and heal
    // on the next heartbeat. Verify before replacing an existing catalog.
    const unstable = failed || (!!group.partial && (!group.sessions.length || !!prior))
    const verify = lost || ((offset > 0 || repeatsProjects) && unstable)
    return { group, verify }
  }
  private async verifiedGroup(agent: Agent, current: () => boolean) {
    let result = await this.collect(agent, current)
    if (!result || !current()) return
    if (result.verify) result = await this.collect(agent, current)
    if (result && current()) return result.group
  }
  // The drawer may show a different provider while a chat stays live.
  // Refresh only its listing, without resetting the active transcript.
  async refreshVisibleGroup(name: 'agy' | 'cc', room: Room | undefined, visible: () => boolean) {
    const agent = this.group(name)
    // A full walk already covers this agent. Do not race its uncommitted
    // pages or let an older snapshot replace a newer drawer offer.
    if (this.loading !== undefined || !agent || !listable(agent) ||
        !this.client.online || !this.ctx.connection.foreground) return
    const epoch = this.ctx.connection.generation, ticket = this.catalogRequest
    const created = this.creationVersion, version = room?.version
    const current = () => epoch === this.ctx.connection.generation && ticket === this.catalogRequest &&
      created === this.creationVersion
    const showing = () => current() && visible() && this.client.active === room && room?.version === version &&
      !room?.action && !this.ctx.management.menu && this.group(name) === agent
    if (!showing()) return
    const fresh = await this.verifiedGroup(agent, showing)
    if (!fresh || !showing()) return
    // A background refresh must not evict an open chat that just moved
    // under its parent, or replace a draft's project-specific model menu.
    if (name === 'cc' && (fresh.partial || room?.agent === name &&
        (!room.id || !fresh.sessions.some(row => row.id === room.id && row.project === room.project)))) return
    const groups = this.client.groups.map(g => g === agent ? fresh : g)
    await this.publish(groups, new Set(), current, fresh)
  }
  // Only reload the Claude catalog. A pending Desktop prompt can outlive
  // the originating request, including while another room is streaming.
  async refreshDeleteStatus(visible: () => boolean) {
    const agent = this.group('cc')
    if (this.loading !== undefined || !agent || !listable(agent) || !this.client.online) return
    const ticket = this.catalogRequest, created = this.creationVersion
    const current = () => visible() && ticket === this.catalogRequest && created === this.creationVersion
    const collecting = () => current() && this.group('cc') === agent
    const fresh = await this.verifiedGroup(agent, collecting)
    if (!fresh || fresh.partial || !collecting()) return
    const groups = this.client.groups.map(g => g === agent ? fresh : g)
    return this.publish(groups, new Set(), current, fresh)
  }
  async refreshActions(room: Room) {
    const agent = this.group(room.agent)
    if (!agent || !this.capability(room, 'session.list')) return
    const epoch = this.ctx.connection.generation, visit = room.version
    const current = () => this.client.active === room && room.version === visit && !room.action &&
      this.ctx.connection.generation === epoch && this.group(room.agent) === agent && this.inScope(room)
    const result = await this.collect(agent, current)
    if (!result || !current() || result.group.partial || result.verify) return
    const offer = result.group.sessions.find(t => t.id === room.id && t.project === room.project)
    if (!offer || !(offer.can_archive || offer.can_delete || offer.can_rename || offer.delete_pending)) return
    const sessions = agent.sessions.map(t => t.id === room.id && t.project === room.project ?
      { ...t, can_archive: offer.can_archive, can_delete: offer.can_delete, can_rename: offer.can_rename,
        delete_pending: offer.delete_pending } : t)
    this.client.groups = this.client.groups.map(g => g === agent ? { ...g, sessions } : g)
    this.snapshots.set(this.client.current!.device, this.client.groups)
    this.client.emit()
  }
  async load(agents: Agent[]) {
    const ticket = this.loading = ++this.catalogRequest
    try {
      return await this.loadCatalog(agents, ticket)
    } finally {
      if (this.loading === ticket) this.loading = undefined
    }
  }
  private async loadCatalog(agents: Agent[], ticket: number) {
    const epoch = this.ctx.connection.generation
    const readinessAtRequest = this.readinessRequest
    const createdBeforeList = this.creationVersion
    // Superseded walks must not issue their next offset against a new
    // device, or remove a creation acknowledged while the list was loading.
    const current = () => epoch === this.ctx.connection.generation && ticket === this.catalogRequest &&
      createdBeforeList === this.creationVersion
    const list: Group[] = []
    const unavailable = new Set(agents.filter(a => a.available === false).map(a => a.name))
    for (const agent of agents.filter(listable)) {
      const group = await this.verifiedGroup(agent, current)
      if (!group || !current()) return
      list.push(group)
    }
    if (!current()) return
    this.appliedCatalog = ticket
    // CLI model discovery is scoped to the open draft. A periodic global
    // snapshot omits that list, and must not reset an in-progress selection.
    const draft = this.client.active
    if (draft && !draft.id && this.isCLI(draft)) {
      const old = this.project(draft)
      const fresh = list.find(g => g.name === 'cc' && g.capabilities.includes('session.origins'))
        ?.projects.find(p => p.id === draft.project && p.origin === 'cli' && p.can_create)
      if (fresh && fresh.start_models === undefined) fresh.start_models = old?.start_models
    }
    // A newer project read owns just this draft's readiness. Keep the
    // rest of the global result, including removals and revoked access.
    if (draft && !draft.id && (this.offers.get(draft) ?? 0) > readinessAtRequest) {
      const offer = this.project(draft)
      const fresh = list.find(g => g.name === 'cc' && !g.partial)
      const project = fresh?.projects.find(p => p.id === draft.project)
      if (offer && fresh && desktopTarget(fresh, project) && canOpenDraft(fresh, project)) {
        project.can_create = offer.can_create
        project.can_prepare = offer.can_prepare
        project.start_models = offer.start_models
        project.start_permissions = offer.start_permissions
      }
    }
    return this.publish(list, unavailable, current)
  }
  private async publish(list: Group[], unavailable: Set<string>, current: () => boolean, updated?: Group) {
    this.client.groups = list
    this.catalogRooms = undefined
    this.snapshots.set(this.client.current!.device, list)
    for (const g of updated ? [updated] : list)
      for (const t of g.sessions) {
        const key = roomKey(this.client.current!.device, g.name, 'chat', t.id)
        let r = this.ctx.state.rooms.get(key)
        if (!r || r.project !== t.project) {
          r = room(key, g.name, t.project, t.id, t.title)
          const visited = this.client.current!.trail?.[key]
          if (visited) {
            r.seen = visited.seen || undefined
            r.seenSteps = visited.steps
          } else r.seenSteps = t.steps
          this.ctx.state.rooms.set(key, r)
        }
        // Preserve the host’s creation label while its catalog still has a placeholder.
        if (!r.initialTitle || hasHostTitle(t.title)) {
          r.title = t.title
          r.initialTitle = false
        }
        if (!g.capabilities.includes('question.answer')) {
          r.question = undefined
          this.ctx.actions.suspendedQuestions.delete(r)
        }
        if (!g.capabilities.includes('approval.expiry') || !g.capabilities.includes('session.continue'))
          r.expiredApprovalTurn = undefined
        if (r !== this.client.active || !this.ctx.actions.supportsDesktopPrompt(r)) r.desktopApprovalTurn = undefined
        if (r !== this.client.active && !r.action) {
          r.pending = undefined
          r.phase = t.activity === 'idle' ? 'completed' : (t.activity ?? 'unknown')
          r.lastSync = Date.now()
        }
        if (r.pick && !validPick(this.client.modelSettings.snapshot(r)?.models ?? g.models, r.pick)) r.noteKey = 'note.modelsUpdated'
      }
    if (updated && this.client.active?.agent !== updated.name) {
      this.client.emit()
      return true
    }
    if (this.client.active && this.ctx.related.contains(this.client.active)) {
      await this.ctx.related.revalidate(current)
      if (!current()) return
    }
    if (this.client.active && !this.inScope(this.client.active)) {
      const r = this.client.active
      // Keep only the current view while the installed agent or its list
      // is unavailable. No cached thread is added to the new catalog.
      // inScope stays false until the same agent, project and ID return.
      if (r.id && !this.thread(r) && (unavailable.has(r.agent) || this.group(r.agent)?.partial)) {
        this.ctx.state.suspendRoom(r)
        if (!r.uncertain) r.noteKey = this.isClaudeDesktop(r) ? 'note.ccSyncPending' : 'note.stateUnavailable'
        this.client.permissions.clear()
        this.client.modelSettings.clear()
      } else {
        // A revoked AGY creation offer closes the composer, but its unsent
        // draft stays local to this device and project until offered again.
        if (!this.ctx.related.back()) this.ctx.state.leaveActive(!r.id && r.agent === 'agy')
        const menu = this.ctx.management.menu
        if (menu?.stage !== 'desktop' || menu.room !== r) this.ctx.noticeKey = 'notice.sessionUnauthorized'
      }
    }
    if (this.client.active && !this.client.active.id) this.checkDraftPick(this.client.active)
    if (!this.client.active || !this.client.permissions.readable(this.client.active)) this.client.permissions.clear()
    if (!this.client.active || !this.client.modelSettings.readable(this.client.active)) this.client.modelSettings.clear()
    if (!updated) this.ctx.connection.lastList = Date.now()
    this.client.emit()
    return true
  }
  newRoom(g: Group, p: Project) {
    if (!this.canCreate(g, p)) return
    const key = roomKey(this.client.current!.device, g.name, 'draft', p.id)
    if (this.client.active?.key === key) return
    this.toggledGroups.get(this.client.current!.device)?.delete(JSON.stringify(['drawer', g.name, p.id]))
    if (!this.ctx.state.rooms.has(key)) this.ctx.state.rooms.set(key, room(key, g.name, p.id, '', t('chat.newDraftTitle')))
    const draft = this.ctx.state.rooms.get(key)!
    this.ctx.state.open(draft)
    void this.startRecovery.read(draft, 'open')
  }
  private updateDraft(r: Room, group: Group, project: Project) {
    this.offers.set(r, this.readinessRequest)
    const old = this.projectById(group, project.id)
    if (old && old.can_create === project.can_create && !!old.can_prepare === !!project.can_prepare &&
        JSON.stringify(old.start_models) === JSON.stringify(project.start_models) &&
        JSON.stringify(old.start_permissions) === JSON.stringify(project.start_permissions)) return
    const projects = group.projects.map(p => p.id === project.id ? project : p)
    this.client.groups = this.client.groups.map(g => g === group ? { ...g, projects } : g)
    if (this.client.current) this.snapshots.set(this.client.current.device, this.client.groups)
    this.checkDraftPick(r)
    this.client.emit()
  }
  draftPickUnavailable(r: Room) {
    const g = this.group(r.agent), p = this.project(r)
    return !!r.pick && !r.id && !!g && desktopTarget(g, p) && p.can_create &&
      (!g.capabilities.includes('message.model') || !g.capabilities.includes('message.start-options') ||
        !validPick(p.start_models ?? [], r.pick))
  }
  private checkDraftPick(r: Room) {
    if (!r.pick || r.action || r.uncertain || (r.noteKey && r.noteKey !== 'note.modelsUpdated')) return
    const g = this.group(r.agent)
    if (g && desktopTarget(g, this.project(r)))
      r.noteKey = this.draftPickUnavailable(r) ? 'note.modelsUpdated' : undefined
  }
  isCLI(r: Room) {
    return r.agent === 'cc' && this.project(r)?.origin === 'cli' &&
      !!this.group('cc')?.capabilities.includes('session.origins')
  }
  // Legacy Claude projects have no origin. Only an explicitly negotiated CLI
  // origin changes their routing. Individual operations still need their offers.
  isClaudeDesktop(r: Room) {
    return r.agent === 'cc' && !this.isCLI(r)
  }
  async refreshModels(r: Room) {
    const group = this.group(r.agent)
    if (r !== this.client.active || !group || !this.capability(r, 'session.list')) return
    if (!r.id && desktopTarget(group, this.project(r))) return this.startRecovery.read(r, 'refresh')
    void this.client.modelSettings.read(r)
    const start = group.capabilities.includes('message.start-options')
    const cli = this.isCLI(r)
    const page = await this.ctx.connection.rpc('session.list', {
      agent: r.agent, offset: 0, ...(start && { intent: 'start-options' }),
      ...(cli && { project: r.project }),
    })
    if (this.client.active !== r || this.group(r.agent) !== group || page?.type !== 'session.snapshot' ||
      page.body.agent !== r.agent) return
    if (cli) {
      const entry = page.body.projects?.find(p => p.id === r.project && p.origin === 'cli')
      const projects = group.projects.map(p => p.id !== r.project ? p : {
        ...p, start_models: entry?.can_create ? entry.start_models : undefined,
      })
      this.client.groups = this.client.groups.map(g => g === group ? { ...group, projects } : g)
      if (this.client.current) this.snapshots.set(this.client.current.device, this.client.groups)
      this.client.emit()
      return
    }
    const projects = start || group.capabilities.includes('permission.start') ? group.projects.map(p => {
      const offer = page.body.projects?.find(x => x.id === p.id)
      return { ...p, start_models: offer?.start_models, start_permissions: offer?.start_permissions }
    }) : group.projects
    const next = { ...group, projects, models: page.body.models ?? [], startDefault: draftDefault(group, page.body) }
    this.client.groups = this.client.groups.map(g => g === group ? next : g)
    if (this.client.current) this.snapshots.set(this.client.current.device, this.client.groups)
    this.client.emit()
  }
}
