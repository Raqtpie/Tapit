import type { Approval, ApprovalChoice } from './approval.ts'
import { type QuestionForm } from './questions.ts'
import { setLanguage, t, type CopyKey } from '../i18n.ts'
import { type Bridge, type Desktop, type Prefs, type Pick, type Project, type Thread, type Entry, type Group, type Room, errorKey, validPick } from './session.ts'
export { details, isLiveApproval, ref, type Approval, type ApprovalChoice, type Details, type Ref } from './approval.ts'
import { ModelSync } from './modelSettings.ts'
import { PermissionSync } from './permissions.ts'
import { createViewStore, publishViews, type ViewStore } from './viewStore.ts'
export * from './session.ts'
import { Connection } from './connection.ts'
import { PushSync } from './push.ts'
import { Uploads } from './uploads.ts'
import { WorktreeSync } from './worktree.ts'
import { SlashCommands } from './slashCommands.ts'
import { SessionManagement } from './sessionManagement.ts'
import { SessionCatalog } from './sessionCatalog.ts'
import { RoomSync } from './roomSync.ts'
import { ApprovalQueue } from './approvalQueue.ts'
import { Telemetry, type ChangeScope } from './telemetry.ts'
import { PanelSync, type PanelItem } from './panel.ts'
import { RelatedSessions } from './related.ts'
import { PromptHint } from './promptHint.ts'

// Each client gets a separate set of services. Only Client is exposed to views.
export class ClientRuntime {
  readonly client: Client
  readonly io: Bridge
  issueKey?: CopyKey
  noticeKey?: CopyKey
  readonly connection: Connection
  readonly push: PushSync
  readonly catalog: SessionCatalog
  readonly management: SessionManagement
  readonly slashCommands: SlashCommands
  readonly uploads: Uploads
  readonly worktree: WorktreeSync
  readonly state: RoomSync
  readonly actions: ApprovalQueue
  readonly telemetry: Telemetry
  readonly panel: PanelSync
  readonly related: RelatedSessions
  constructor(client: Client, io: Bridge) {
    this.client = client
    this.io = io
    this.connection = new Connection(this)
    this.push = new PushSync(this)
    this.catalog = new SessionCatalog(this)
    this.management = new SessionManagement(this)
    this.slashCommands = new SlashCommands(this)
    this.uploads = new Uploads(this)
    this.worktree = new WorktreeSync(this)
    this.state = new RoomSync(this)
    this.actions = new ApprovalQueue(this)
    this.telemetry = new Telemetry(this)
    this.panel = new PanelSync(this)
    this.related = new RelatedSessions(this)
  }
}

export class Client {
  private readonly ctx: ClientRuntime
  readonly modelSettings = new ModelSync(this, (type, body, room) => this.ctx.connection.rpc(type, body, room))
  readonly permissions = new PermissionSync(this, (type, body, room) => this.ctx.connection.rpc(type, body, room))
  readonly promptHint = new PromptHint(this)
  readonly store: ViewStore
  private systemLocale?: string
  desktops: Desktop[] = []
  current?: Desktop
  groups: Group[] = []
  active?: Room
  status: 'boot' | 'offline' | 'connecting' | 'syncing' | 'online' | 'unpaired' = 'boot'
  get issue(): string {
    return this.ctx.issueKey ? t(this.ctx.issueKey) : ''
  }
  get notice(): string {
    return this.ctx.noticeKey ? t(this.ctx.noticeKey) : ''
  }
  clearNotice() {
    this.ctx.noticeKey = undefined
    this.emit()
  }
  preferences: Prefs = { mode: 'system', language: 'zh', haptics: true, midTurn: 'queue' }
  latency?: number
  setSystemLocale(tag: string) {
    if (this.systemLocale === tag) return
    this.systemLocale = tag
    if (this.preferences.language === 'system') {
      setLanguage('system', tag)
      this.emit()
    }
  }
  change(next: Partial<Prefs>) {
    const lanChange = next.preferLAN !== undefined && next.preferLAN !== (this.preferences.preferLAN ?? true)
    this.preferences = { ...this.preferences, ...next }
    if (lanChange) this.ctx.connection.routeChanged()
    if (next.language) setLanguage(this.preferences.language, this.systemLocale)
    void this.ctx.io.call({ op: 'settings', value: this.preferences }).catch(() => {
      this.ctx.noticeKey = 'notice.settingsSessionOnly'
      this.emit()
    })
    this.emit()
  }
  async rename(host: Desktop, name: string) {
    await this.ctx.io.call({ op: 'metadata', device: host.device, name })
    host.name = name
    this.desktops = [...this.desktops]
    this.emit()
  }
  haptic() {
    if (this.preferences.haptics) void this.ctx.io.call({ op: 'haptic' }).catch(() => {})
  }
  copy(text: string) {
    return this.ctx.io.call({ op: 'copy', text })
  }
  constructor(transport: Bridge) {
    this.ctx = new ClientRuntime(this, transport)
    this.store = createViewStore(this)
  }
  subscribe = (listener: () => void) => this.store.subscribe(listener)
  emit() {
    this.ctx.worktree.reconcile()
    this.ctx.telemetry.reconcile()
    this.ctx.panel.reconcile()
    publishViews(this.store, this)
  }
  get push() { return this.ctx.push }
  get panel() { return this.ctx.panel }
  get uploads() { return this.ctx.uploads }
  get worktree() { return this.ctx.worktree }
  get management() { return this.ctx.management }
  get slashCommands() { return this.ctx.slashCommands }
  get online() {
    return this.status === 'online'
  }
  async start() {
    this.ctx.connection.setPolling(true)
    const initial = this.ctx.connection.generation
    try {
      const list = await this.ctx.io.call({ op: 'list' })
      if (initial !== this.ctx.connection.generation) return
      this.desktops = list.devices as Desktop[]
      if (list.settings) {
        this.preferences = { ...this.preferences, ...(list.settings as Prefs) }
      }
      setLanguage(this.preferences.language, this.systemLocale)
      this.ctx.push.start()
      const ready = this.desktops.find(d => !d.locked)
      if (ready) await this.select(ready)
      else {
        this.status = 'unpaired'
        this.emit()
      }
    } catch (e) {
      this.status = 'unpaired'
      this.ctx.issueKey = errorKey(e)
      this.emit()
    }
  }
  dispose() {
    this.promptHint.leave()
    this.ctx.push.dispose()
    this.ctx.connection.setPolling(false)
    this.ctx.connection.disconnect()
    this.ctx.telemetry.reconcile()
    this.ctx.panel.reconcile()
  }
  async scan(ticket?: string) {
    return (await this.ctx.io.call({ op: 'scan', ticket })) as { pin: string; relay: string }
  }
  async cancelPair() {
    await this.ctx.io.call({ op: 'cancel' })
  }
  justPaired = false
  async pair(name: string) {
    const d = (await this.ctx.io.call({
      op: 'pair',
      name: name.trim() || t('device.defaultName'),
    })) as unknown as Desktop
    this.justPaired = true
    this.desktops = [d, ...this.desktops.filter((x) => x.device !== d.device)]
    await this.select(d)
  }
  async forget(d: Desktop) {
    await this.ctx.push.forget(d)
    if (d === this.current) this.ctx.connection.disconnect()
    await this.ctx.io.call({ op: 'forget', device: d.device })
    this.desktops = this.desktops.filter((x) => x.device !== d.device)
    this.ctx.catalog.snapshots.delete(d.device)
    this.ctx.catalog.toggledGroups.delete(d.device)
    for (const [key,r] of this.ctx.state.rooms) if (JSON.parse(key)[0] === d.device) {
      this.uploads.discard(r)
      this.ctx.state.rooms.delete(key)
    }
    if (d === this.current) {
      this.ctx.related.clear()
      this.active = undefined
      this.current = undefined
      this.groups = []
      const ready = this.desktops.find(d => !d.locked)
      if (ready) await this.select(ready)
      else {
        this.status = 'unpaired'
        this.ctx.issueKey = undefined
      }
    }
    this.emit()
  }
  async select(d: Desktop, fromPush = false) {
    if (d.locked) return
    if (!this.desktops.some((x) => x.device === d.device)) return
    if (this.current && !fromPush) this.ctx.push.cancelRoute()
    if (this.current && this.current !== d) this.ctx.push.switching()
    this.ctx.state.leaveActive(fromPush)
    this.current = d
    this.groups = this.ctx.catalog.snapshots.get(d.device) ?? []
    this.ctx.connection.retries = 0
    this.ctx.noticeKey = undefined
    await this.ctx.connection.connect()
  }
  selectedModel(r: Room): Pick | undefined {
    return r.pick ?? this.hostModel(r)
  }
  canFast(r: Room, pick = this.selectedModel(r)): boolean {
    if (!pick || this.active !== r || r.agent !== 'codex' ||
        !this.capability(r, 'model.fast') || !this.capability(r, 'message.model')) return false
    const live = this.modelSettings.snapshot(r)
    if (r.id && (!live?.model || (live.fast === undefined && (live.model === pick.model || !live.models)))) return false
    if (!pick.effort && (!live || live.model !== pick.model || live.effort)) return false
    const rows = this.availableModels(r).filter(m => m.id === pick.model)
    return rows.length === 1 && rows[0].fast === true && validPick(rows, { ...pick, fast: true })
  }
  fastEnabled(r: Room, pick = this.selectedModel(r)): boolean {
    if (!pick || !this.canFast(r, pick)) return false
    return pick.fast ?? (r.pick?.model === pick.model ? r.pick.fast : undefined) ?? this.modelSettings.snapshot(r)?.fast ?? false
  }
  async chooseFast(r: Room, enabled: boolean, pick = this.selectedModel(r)) {
    if (!pick || !this.canFast(r, pick) || r.uncertain) return
    // A delayed tap must not restore a previous Desktop model or effort.
    const current = this.selectedModel(r)
    if (current && (current.model !== pick.model || current.effort !== pick.effort ||
        ('revision' in pick && (!('revision' in current) || current.revision !== pick.revision)))) return
    await this.choose(r, { model: pick.model, effort: pick.effort, fast: enabled })
  }
  hostModel(r: Room): Pick | undefined {
    if (!this.online || !this.ctx.catalog.inScope(r)) return
    if (!r.id) return this.ctx.catalog.group(r.agent)?.startDefault
    const live = this.modelSettings.snapshot(r)
    if (live?.model) return live
    // History can report a routed provider that differs from the user's
    // choice. Only the host's current settings or session row describe it.
    const thread = this.ctx.catalog.thread(r)
    if (thread?.model) return { model: thread.model, effort: thread.effort ?? '' }
  }
  availableModels(r: Room) {
    if (r.id || r.agent !== 'cc') return this.modelSettings.snapshot(r)?.models ?? this.ctx.catalog.group(r.agent)?.models ?? []
    const p = this.ctx.catalog.project(r)
    return p?.can_create && this.ctx.catalog.capability(r, 'message.start-options') ? p.start_models ?? [] : []
  }
  firstTurnOptions(r: Room) {
    return !!r.id || r.agent !== 'cc' || this.availableModels(r).length > 0
  }
  clearUnavailablePick(r: Room) {
    if (this.active !== r || this.readOnly(r) || r.action || r.uncertain || r.noteKey !== 'note.modelsUpdated') return
    r.pick = undefined
    r.noteKey = undefined
    this.emit()
  }
  async choose(r: Room, pick?: Pick) {
    if (r !== this.active || this.readOnly(r) || this.modelSettings.changing(r) || this.permissions.changing(r) || r.action) return
    // A CC CLI selection belongs only to the next send. Clearing it needs no
    // host write, even if a refresh stopped advertising the selected model.
    const clearCLI = !pick && this.isCLI(r)
    if (!clearCLI && (!this.capability(r, 'message.model') || !this.firstTurnOptions(r))) return
    if (pick && pick.fast === undefined && r.pick?.fast !== undefined && this.canFast(r, pick))
      pick = { ...pick, fast: r.pick.fast }
    if (pick?.fast !== undefined && !this.canFast(r, pick)) return
    if (pick && !validPick(this.availableModels(r), pick)) return
    if (r.noteKey === 'note.modelUnconfirmed' || r.noteKey === 'note.modelsUpdated') r.noteKey = undefined
    // The composer changes shared settings only on Codex. CC can advertise
    // writable Desktop tools, but a picker choice still belongs to one message.
    if (r.agent === 'codex' && pick && r.id && this.ctx.catalog.capability(r, 'model.set') && this.modelSettings.snapshot(r)?.writable &&
        this.ctx.actions.canPost(r) && !r.queue.length) {
      const current = this.modelSettings.snapshot(r)
      const generation = this.ctx.connection.generation
      const confirmed = current?.writable && await this.modelSettings.set(r, current, pick)
      if (generation !== this.ctx.connection.generation || this.active !== r) return
      void this.permissions.read(r)
      if (!confirmed) {
        if (this.active === r && this.online && r.noteKey !== 'note.modelDesktop') {
          r.noteKey = 'note.modelUnconfirmed'
          this.emit()
        }
        return
      }
      if (this.active !== r) return
      r.pick = undefined
    } else r.pick = pick
    this.emit()
  }

  group(name: string) { return this.ctx.catalog.group(name) }
  thread(r: Room) { return this.ctx.catalog.thread(r) }
  projectById(g: Group, id: string) { return this.ctx.catalog.projectById(g, id) }
  project(r: Room) { return this.ctx.catalog.project(r) }
  projectName(r: Room) { return this.ctx.catalog.projectName(r) }
  capability(r: Room, key: string) { return this.ctx.catalog.capability(r, key) }
  canCreate(g: Group, p: Project) { return this.ctx.catalog.canCreate(g, p) }
  get catalogVersion() { return this.ctx.catalog.foldVersion + this.ctx.catalog.creationVersion }
  get all() { return this.ctx.catalog.all }
  expanded(view: 'agent' | 'sessions' | 'drawer', agent: string, project = '') { return this.ctx.catalog.expanded(view, agent, project) }
  toggleGroup(view: 'agent' | 'sessions' | 'drawer', agent: string, project = '') { return this.ctx.catalog.toggleGroup(view, agent, project) }
  find(g: Group, t: Thread) { return this.ctx.catalog.find(g, t) }
  get recent() { return this.ctx.catalog.recent }
  markRead() { return this.ctx.catalog.markRead() }
  unread(r: Room) { return this.ctx.catalog.unread(r) }
  get actionsKnown() { return this.ctx.catalog.actionsKnown }
  get unreadKnown() { return this.ctx.catalog.unreadKnown }
  setForeground(value: boolean) { return this.ctx.connection.setForeground(value) }
  connect() { return this.ctx.connection.connect() }
  networkChanged() {
    if (this.preferences.preferLAN !== false) this.ctx.connection.routeChanged()
  }
  get transport() { return this.online ? this.ctx.connection.transport : undefined }
  get deviceAgents() { return this.online ? this.ctx.connection.deviceAgents : this.groups }
  get usage() { return this.online ? this.ctx.connection.usage : undefined }
  refreshDevices() { return this.ctx.connection.refreshDevices() }
  async refresh() {
    const retryWorkspace = this.worktree.retryAfterRefresh()
    await this.ctx.connection.refresh()
    if (retryWorkspace) await retryWorkspace()
  }
  open(r: Room) { this.ctx.push.cancelRoute(); return this.ctx.state.open(r) }
  openRelatedSession(item: PanelItem, source: Room) { return this.ctx.related.open(item, source) }
  relatedItem(r: Room) { return this.ctx.related.item(r) }
  relatedSource(r: Room) { return this.ctx.related.source(r) }
  checkingRelated(r: Room) { return this.ctx.related.checking(r) }
  readOnly(r: Room) { return this.ctx.related.readOnly(r) }
  back() {
    this.ctx.push.cancelRoute()
    if (!this.ctx.related.back()) this.ctx.state.back()
  }
  backToList() { this.ctx.push.cancelRoute(); this.ctx.state.back() }
  newRoom(g: Group, p: Project) { this.ctx.push.cancelRoute(); return this.ctx.catalog.newRoom(g, p) }
  isCLI(r: Room) { return this.ctx.catalog.isCLI(r) }
  isClaudeDesktop(r: Room) { return this.ctx.catalog.isClaudeDesktop(r) }
  refreshModels(r: Room) { return this.ctx.catalog.refreshModels(r) }
  resync(r: Room) { return this.ctx.state.resync(r, true) }
  sync(r: Room, wake = false) { return this.ctx.state.sync(r, wake) }
  history(r: Room, before = 0, wake = false) { return this.ctx.state.history(r, before, wake) }
  questionSince(r: Room) { return this.ctx.actions.questionSince(r) }
  read(r: Room, force = false) { return this.ctx.state.read(r, force) }
  refreshTelemetry(r: Room, force = false): void { this.ctx.telemetry.refresh(r, force) }
  loadChanges(r: Room, scope: ChangeScope, more = false): Promise<void> {
    return this.ctx.telemetry.loadChanges(r, scope, more)
  }
  canPost(r: Room) { return this.ctx.actions.canPost(r) }
  canEdit(r: Room) { return this.ctx.actions.canEdit(r) }
  fillDraft(r: Room, text: string) { return this.ctx.actions.fillDraft(r, text) }
  canSteer(r: Room, item?: import('./session.ts').Queued) { return this.ctx.actions.canSteer(r, item) }
  steer(r: Room, item?: import('./session.ts').Queued, expectedTurn?: string, expectedVersion?: number) {
    return this.ctx.actions.steer(r, item, expectedTurn, expectedVersion)
  }
  canEnqueue(r: Room) { return this.ctx.actions.canEnqueue(r) }
  enqueue(r: Room) { return this.ctx.actions.enqueue(r) }
  advance(r: Room) { return this.ctx.actions.advance(r) }
  async readFile(r: Room, request: import('./replyFiles.ts').FileRequest) {
    if (r === this.active && r.id === request.session_id && this.capability(r,'session.file.read'))
      return this.ctx.connection.rpc('session.file.read', request, r)
  }
  async downloadFile(r: Room, request: import('./replyFiles.ts').FileDownloadRequest) {
    if (r === this.active && r.id === request.session_id &&
        this.capability(r, 'session.file.read') && this.capability(r, 'session.file.stream'))
      return this.ctx.connection.downloadFile(r, request)
  }
  send(r: Room) { return this.ctx.actions.send(r) }
  replyToSuggestion(r: Room, entry: Entry, label: string) {
    return this.ctx.actions.send(r, {entry, label})
  }
  canUseTask(r: Room, task: import('./session.ts').SuggestedTask, choice: import('./session.ts').TaskAction) {
    return this.ctx.actions.canUseTask(r, task, choice)
  }
  useTask(r: Room, task: import('./session.ts').SuggestedTask, choice: import('./session.ts').TaskAction) {
    return this.ctx.actions.useTask(r, task, choice)
  }
  canStopFromList(r: Room) { return this.ctx.actions.canStopFromList(r) }
  prepareStops(rows: Room[]) { return this.ctx.actions.prepareStops(rows) }
  canStopRelated(r: Room) { return this.ctx.actions.canStopRelated(r) }
  stop(r: Room, all = false) { return this.ctx.actions.stop(r, all) }
  desktopApprovalPending(r: Room) { return this.ctx.actions.desktopApprovalPending(r) }
  approvalExpired(r: Room) { return this.ctx.actions.approvalExpired(r) }
  offersContinuation(r: Room) { return this.ctx.actions.offersContinuation(r) }
  resume(r: Room, turn = r.turn) { return this.ctx.actions.resume(r, turn) }
  canDecide(r: Room, q: Approval, choice: ApprovalChoice = 'once') { return this.ctx.actions.canDecide(r, q, choice) }
  canOfferDirectory(r: Room, q: Approval) { return this.ctx.actions.canOfferDirectory(r, q) }
  canOfferSession(r: Room, q: Approval) { return this.ctx.actions.canOfferSession(r, q) }
  canOfferPersistent(r: Room, q: Approval) { return this.ctx.actions.canOfferPersistent(r, q) }
  directoryAt(r: Room, q: Approval, levels: number) { return this.ctx.actions.directoryAt(r, q, levels) }
  decide(r: Room, q: Approval, choice: ApprovalChoice, levels = 0) { return this.ctx.actions.decide(r, q, choice, levels) }
  canAnswer(r: Room, form: QuestionForm) { return this.ctx.actions.canAnswer(r, form) }
  answer(r: Room, form: QuestionForm) { return this.ctx.actions.answer(r, form) }
  approvalBlocked(r: Room, q: Approval) { return this.ctx.actions.approvalBlocked(r, q) }
}
