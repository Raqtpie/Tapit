import type { ClientRuntime } from './client.ts'
import { isGeneral } from './projects.ts'
import type { Room } from './session.ts'
import { utf8Length } from './utf8.ts'

type Branch = Readonly<{ name: string; revision: string }>
type Worktree = Readonly<{ base: string; revision: string }>
export type Workspace = Readonly<{ agent: string; project: string; current?: string; branches: readonly Branch[] }>
type Draft = Readonly<{
  enabled: boolean
  loading?: boolean
  workspace?: Workspace
  selected?: Worktree
}>
type Visit = { room: Room; key: string; generation: number; draft?: Draft }

const label = (s: unknown, max: number): s is string =>
  typeof s === 'string' && !!s && s.length <= max && s.trim() === s &&
  !/[\p{Cc}\p{Cf}\p{Cs}\u2028\u2029\ufffd]/u.test(s) && utf8Length(s) <= max

function branchName(name: string) {
  return label(name, 512) && name !== 'HEAD' && name !== '@' && !name.startsWith('-') &&
    !name.endsWith('.') && !/[ ~^:?*\[\\]/.test(name) && !name.includes('..') && !name.includes('@{') &&
    name.split('/').every(part => !!part && !part.startsWith('.') && !part.endsWith('.lock'))
}

// A successful project-specific reply is the host's confirmation of a single
// local Git root. Do not derive a checkout or branch from display metadata.
function parseWorkspace(value: Workspace, r: Room): Workspace | undefined {
  if (value?.agent !== r.agent || value.project !== r.project ||
      (value.current !== undefined && !label(value.current, 512)) ||
      !Array.isArray(value.branches) || !value.branches.length || value.branches.length > 128) return
  const seen = new Set<string>()
  const branches: Branch[] = []
  for (const branch of value.branches) {
    if (!branch || !branchName(branch.name) || seen.has(branch.name) ||
        typeof branch.revision !== 'string' || !/^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(branch.revision) ||
        /^0+$/.test(branch.revision)) return
    seen.add(branch.name)
    branches.push(Object.freeze({ name: branch.name, revision: branch.revision }))
  }
  return Object.freeze({ agent: r.agent, project: r.project, current: value.current, branches: Object.freeze(branches) })
}

const pin = (branch: Branch) => Object.freeze({ base: branch.name, revision: branch.revision })
const unavailable: Draft = Object.freeze({ enabled: true })

// Keep the opt-in on the draft across reconnects, but scope branch offers to
// one live visit. Losing an offer must never turn a send into a shared start.
export class WorktreeSync {
  private readonly ctx: ClientRuntime
  private readonly enabled = new WeakSet<Room>()
  private visit?: Visit
  constructor(ctx: ClientRuntime) { this.ctx = ctx }

  supported(r: Room) {
    const { client, catalog, connection } = this.ctx
    if (r.id || client.active !== r || !connection.foreground || !connection.handle ||
        !['codex', 'cc', 'agy'].includes(r.agent) ||
        isGeneral(r.project) || !label(r.project, 256) ||
        !catalog.capability(r, 'session.worktree') || !catalog.capability(r, 'agent.route') ||
        !catalog.capability(r, 'session.start')) return false
    const targets = catalog.group(r.agent)?.projects.filter(p => p.id === r.project)
    return targets?.length === 1 && !targets[0].origin && targets[0].can_create === true
  }
  editable(r: Room) {
    return !r.id && this.ctx.client.canEdit(r) && !r.uncertain && !r.outgoing && !r.picking
  }
  private current(r: Room) {
    const visit = this.visit
    if (visit?.room === r && visit.key === r.key &&
        visit.generation === this.ctx.connection.generation && this.supported(r)) return visit
  }
  snapshot(r: Room) {
    if (!r.id && this.ctx.client.active === r)
      return this.current(r)?.draft ?? (this.enabled.has(r) ? unavailable : undefined)
  }
  reconcile() {
    const r = this.ctx.client.active
    if (r && this.current(r)) return
    this.visit = undefined
    if (r && this.supported(r) && this.editable(r)) void this.load(r)
  }
  private async load(r: Room) {
    const { agent, project, key, version } = r
    const { connection, client } = this.ctx
    const enabled = this.enabled.has(r)
    const visit: Visit = { room: r, key, generation: connection.generation, draft: { enabled, loading: true } }
    this.visit = visit
    const reply = await connection.rpc('session.workspace.read', { agent, project }, r)
    if (this.current(r) !== visit) return
    if (r.version !== version) this.visit = undefined
    else if (reply?.type === 'session.workspace') {
      const workspace = parseWorkspace(reply.body, r)
      visit.draft = workspace ? { enabled, workspace } : undefined
    } else visit.draft = undefined
    client.emit()
  }
  refresh(r: Room) {
    if (!this.supported(r) || !this.editable(r) || this.snapshot(r)?.loading) return
    const done = this.load(r)
    this.ctx.client.emit()
    return done
  }
  // A non-Git project and a temporarily busy host can both return no offer.
  // Only retry that exact miss on an explicit, successful catalog refresh.
  retryAfterRefresh() {
    const visit = this.visit
    if (!visit || visit.draft) return
    const { room } = visit
    const group = this.ctx.catalog.group(room.agent)
    return () => {
      if (this.current(room) === visit && this.ctx.catalog.group(room.agent) !== group)
        return this.refresh(room)
    }
  }
  setEnabled(r: Room, draft: Draft, enabled: boolean) {
    if (!this.editable(r) || this.snapshot(r) !== draft || draft.loading || draft.enabled === enabled) return
    const visit = this.current(r)
    const { workspace } = draft
    if (enabled) {
      if (!visit || !workspace) return
      this.enabled.add(r)
    } else this.enabled.delete(r)
    if (visit && workspace) {
      const branch = enabled && workspace.branches.find(b => b.name === workspace.current)
      visit.draft = { enabled, workspace, selected: branch ? pin(branch) : undefined }
    }
    this.ctx.client.emit()
  }
  choose(r: Room, draft: Draft, branch: Branch) {
    const visit = this.current(r)
    if (!visit || !this.editable(r) || visit.draft !== draft || !draft.enabled ||
        !draft.workspace?.branches.includes(branch)) return
    visit.draft = { ...draft, selected: pin(branch) }
    this.ctx.client.emit()
  }
  invalidStart(r: Room) {
    return !r.id && this.enabled.has(r) && !this.snapshot(r)?.selected
  }
  matches(r: Room, selection: unknown) {
    if (r.id || !this.enabled.has(r)) return !r.id && selection === undefined
    return !!selection && this.snapshot(r)?.selected === selection
  }
  invalidate(r: Room) {
    if (this.visit?.room === r) this.visit = undefined
  }
}
