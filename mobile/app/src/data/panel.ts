import type { ClientRuntime } from './client.ts'
import { isWebLink } from './markdown.ts'
import { GENERAL } from './projects.ts'
import type { Room } from './session.ts'
import { utf8Length } from './utf8.ts'

const kinds = [
  'parent', 'side', 'child', 'agent', 'fork', 'worktree', 'branch', 'pr',
  'source', 'artifact', 'task', 'goal', 'environment', 'skill', 'terminal',
] as const
export type PanelKind = typeof kinds[number]
export type PanelItem = Readonly<{
  kind: PanelKind
  id: string
  title: string
  detail?: string
  status?: string
  url?: string
  branch?: string
  session_id?: string
  project?: string
  can_open?: boolean
  can_send?: boolean
}>
export type Panel = {
  session_id: string
  project: string
  items: PanelItem[]
  incomplete?: boolean
}

const chat = ['parent', 'side', 'child', 'fork']
export const isChat = (kind: PanelKind) => chat.includes(kind)
const label = (s: unknown, max: number): s is string =>
  typeof s === 'string' && s.length > 0 && s.length <= max && s.trim() === s &&
  !/[\p{Cc}\p{Cs}\u2028-\u202e\u2066-\u2069]/u.test(s) && utf8Length(s) <= max
const description = (s: unknown) =>
  typeof s === 'string' && s.length <= 1024 && !!s.trim() && utf8Length(s) <= 1024 &&
  !/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f\p{Cs}\u202a-\u202e\u2066-\u2069]/u.test(s)

// Never promote an opaque row ID, a path or an extracted link to a destination.
// Project the wire fields instead of retaining arbitrary desktop metadata.
export function parsePanel(value: unknown, expected: Pick<Room, 'id' | 'project'>): Panel | undefined {
  if (!value || typeof value !== 'object') return
  const { session_id, project, items = [], incomplete } = value as Panel
  if (!label(session_id, 256) || !label(project, 256) ||
      session_id !== expected.id || project !== (expected.project || GENERAL) ||
      (incomplete !== undefined && typeof incomplete !== 'boolean') ||
      !Array.isArray(items) || items.length > 256) return
  const rows: PanelItem[] = []
  const seen = new Set<string>()
  for (const item of items) {
    if (!item || typeof item !== 'object') return
    const { kind, id, title, detail, status, url, branch, session_id: target, project: scope, can_open, can_send } = item
    if (!kinds.includes(kind) || !label(id, 512) || !label(title, 512) ||
        (detail !== undefined && !description(detail)) ||
        (status !== undefined && !label(status, 128)) ||
        (branch !== undefined && !label(branch, 512)) ||
        (url !== undefined && (!label(url, 2048) || !isWebLink(url))) ||
        (can_open !== undefined && typeof can_open !== 'boolean') ||
        (can_send !== undefined && typeof can_send !== 'boolean')) return
    if (target !== undefined || scope !== undefined || can_open || can_send) {
      if (!can_open || (!isChat(kind) && kind !== 'agent') || !label(target, 256) || !label(scope, 256) ||
          target === session_id || (can_send && kind === 'agent')) return
    }
    const key = kind + '\0' + id
    if (seen.has(key)) return
    seen.add(key)
    rows.push(Object.freeze({
      kind, id, title, ...(detail && { detail }), ...(status && { status }), ...(url && { url }),
      ...(branch && { branch }), ...(target && { session_id: target, project: scope }),
      ...(can_open && { can_open }), ...(can_send && { can_send }),
    }))
  }
  Object.freeze(rows)
  return Object.freeze({ session_id, project, items: rows, ...(incomplete && { incomplete }) })
}

type Snapshot = { status: 'loading'; panel?: Panel } | { status: 'error'; panel?: undefined } | { status: 'ready'; panel: Panel }
type Visit = {
  room: Room; key: string; id: string; agent: string; project: string
  generation: number; version: number; turn: string; snapshot: Snapshot
}

// One explicit read per visible panel. Dropping the visit also invalidates all
// native press handlers that might still hold items from the old snapshot.
export class PanelSync {
  private readonly ctx: ClientRuntime
  private visit?: Visit

  constructor(ctx: ClientRuntime) {
    this.ctx = ctx
  }

  available(r: Room) {
    const { client, connection, catalog } = this.ctx
    return label(r.id, 256) && label(r.project || GENERAL, 256) &&
      r === client.active && connection.foreground && !!connection.handle &&
      catalog.capability(r, 'agent.route') && catalog.capability(r, 'session.panel')
  }

  reconcile() {
    const v = this.visit
    if (!v) return
    const r = v.room
    if (this.ctx.connection.generation !== v.generation || r.key !== v.key || r.agent !== v.agent ||
        r.project !== v.project || r.id !== v.id || r.version !== v.version || r.turn !== v.turn || !this.available(r))
      this.visit = undefined
  }

  clear(r: Room) {
    if (this.visit?.room === r) this.visit = undefined
  }

  snapshot(r: Room) {
    return this.visit?.room === r ? this.visit.snapshot : undefined
  }

  allows(r: Room, item: PanelItem) {
    this.reconcile()
    const current = this.snapshot(r)
    return !!item?.can_open && current?.status === 'ready' && current.panel.items.includes(item)
  }

  async read(r: Room) {
    this.reconcile()
    if (!this.available(r) || this.snapshot(r)?.status === 'loading') return
    const { client, connection } = this.ctx
    const { key, id, agent, project, version, turn } = r
    // Retain the current layout on manual refresh, without retaining
    // authorization to follow any of its links.
    const previous = this.snapshot(r)?.panel
    const visit: Visit = {
      room: r, key, id, agent, project, version, turn, generation: connection.generation, snapshot: { status: 'loading', ...(previous && { panel: previous }) },
    }
    this.visit = visit
    client.emit()
    if (this.visit !== visit) return
    const reply = await connection.rpc('session.panel.read', { session_id: id, project: project || GENERAL }, r)
    this.reconcile()
    if (this.visit !== visit) return
    const panel = reply?.type === 'session.panel' ? parsePanel(reply.body, visit) : undefined
    visit.snapshot = panel ? { status: 'ready', panel } : { status: 'error' }
    client.emit()
  }
}
