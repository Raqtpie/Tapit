import type { Upload, UploadProgress } from './uploads.ts'
import { ref, type Approval } from './approval.ts'
import { type PermissionSnapshot, type PermissionMode } from './permissions.ts'
import { type QuestionForm, type QuestionRequest } from './questions.ts'
import type { ChangePage, ChangeScope, SessionContext, TurnStep } from './telemetry.ts'
import { t, type CopyKey, type LanguageMode } from '../i18n.ts'

export type Json = Record<string, unknown>
export interface Bridge {
  push?: import('./push.ts').PushBridge
  call(cmd: Json): Promise<Json>
}
export type Trail = Record<string, { seen: number; steps?: number }>
export interface Desktop {
  locked?: boolean
  device: string
  name: string
  pin: string
  relay: string
  trail?: Trail
  push?: import('./push.ts').PushPreferences
}
// The pairing response contains the same device UUID printed by 'tapit devices'.
// Keep the suffix for comparison only. Never expose a short or malformed identifier.
export function pairingSuffix(device: string) {
  return /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/i.test(device) ? device.slice(-8) : '—'
}
export type Prefs = {
  mode: 'light' | 'dark' | 'system'
  language: LanguageMode
  haptics: boolean
  preferLAN?: boolean
  midTurn: 'queue' | 'steer'
}
export type Queued = { text: string; pick?: Pick; attachments?: Upload[] }
export interface Agent {
  name: string
  available: boolean
  capabilities: string[]
}
type UsageWindow = { model?: string; window_minutes: number; remaining: number; resets_at: number }
export type DeviceSnapshot = {
  agents: (Agent & { usage?: { windows: UsageWindow[] } })[]
  push?: string[]
}
export interface Model {
  id: string
  name: string
  efforts: string[]
  fast?: boolean
}
export type Pick = { model: string; effort: string; fast?: boolean }
export interface Project {
  origin?: "cli" | "scratch"
  start_models?: Model[]
  start_permissions?: PermissionMode[]
  can_prepare?: boolean
  id: string
  name: string
  can_create: boolean
}
type Summary = {
  as_of_ms: number
  running: number
  pending: number
  unknown: number
  incomplete: boolean
}
export interface Thread {
  delete_pending?: { source?: string }
  can_rename?: boolean
  can_archive?: boolean
  can_delete?: boolean
  created?: boolean
  activity?: 'idle' | 'pending' | 'running' | 'cancelled' | 'failed' | 'unknown'
  id: string
  title: string
  project: string
  steps?: number
  model?: string
  effort?: string
}
export interface Group extends Agent {
  projects: Project[]
  models: Model[]
  startDefault?: Pick
  sessions: Thread[]
  partial?: boolean
  summaryTime?: number
}
export type TaskAction = 'start' | 'here' | 'dismiss'
export type SuggestedTask = { id: string; title: string; prompt: string; actions?: TaskAction[] }
export type TurnProgress = {
  tasks?: SuggestedTask[]
  plan?: { text: string; state: 'pending' | 'in_progress' | 'completed' }[]
  recap?: string
  ask?: string
  replies?: string[]
  reply_to?: string
}
export type Entry = {
  steer?: { turn: string; through: number }
  reply_key?: string
  replies?: { question: string; answer: string }[]
  uploadNames?: string[]
  files?: import('./replyFiles.ts').FileRef[]
  progress?: TurnProgress
  step: number
  role: 'user' | 'assistant'
  text: string
  model?: string
  effort?: string
  truncated?: boolean
  process?: {
    kind: 'note' | 'answer' | 'view'
    turn?: string
    after?: string
    viewed?: number
    previews?: import('./replyFiles.ts').FileRef[]
  }
  intermediate?: boolean
  sent_at_ms?: number
  duration_ms?: number
}
export function isDesktopSyncNote(key: CopyKey | undefined) {
  return key === 'note.ccHistoryPending' || key === 'note.ccSyncPending' ||
    key === 'note.ccWaking' || key === 'note.ccDesktopOffline'
}

export type Phase = 'unknown' | 'waiting' | 'running' | 'pending' | 'completed' | 'cancelled' | 'failed'
export type Page = {
  type: 'session.page'
  body: { session_id: string; entries: Entry[]; more?: boolean }
}
type Delta = {
  reply_key?: string
  prompt_suggestion?: string
  approval_expired?: boolean
  continuation_blocked?: boolean
  desktop_approval_pending?: boolean
  session_id: string
  step: number
  offset: number
  turn_id: string
  state: Phase
  reset: boolean
  final: boolean
  text: string
}
export type Reply =
  | { type: 'session.panel'; body: import('./panel.ts').Panel }
  | { type: 'session.workspace'; body: import('./worktree.ts').Workspace }
  | { type: 'session.commands'; body: import('./slashCommands.ts').CommandList }
  | { type: 'session.command.result'; body: import('./slashCommands.ts').CommandResult }
  | { type: 'session.file.block'; body: import('./replyFiles.ts').FileBlock }
  | Page
  | { type: 'session.steps'; body: { session_id: string; turn_id: string; steps: TurnStep[]; plan?: TurnProgress['plan'] } }
  | { type: 'session.context'; body: SessionContext & { session_id: string } }
  | { type: 'session.changes'; body: ChangePage }
  | { type: 'permission.snapshot'; body: PermissionSnapshot }
  | { type: 'model.snapshot'; body: Json }
  | { type: 'device.snapshot'; body: DeviceSnapshot }
  | { type: 'device.push.target'; body: { agent: string; session_id: string } }
  | { type: 'session.result'; body: { code: string; accepted: boolean } }
  | {
      type: 'session.snapshot'
      body: {
        agent: string
        sessions: Thread[]
        summary?: Summary
        models?: Model[]
        start_default?: { model: string; effort?: string }
        projects?: Project[]
        more?: boolean
      }
    }
  | { type: 'approval.request'; body: Approval }
  | { type: 'session.stop.target'; body: {session_id: string; turn_id: string} }
  | { type: 'question.request'; body: QuestionRequest }
  | { type: 'message.delta'; body: Delta }
export interface Room {
  readingOffset?: number
  currentPlan?: { turn:string; items: NonNullable<TurnProgress['plan']> }
  steps?: TurnStep[]
  context?: SessionContext
  changes?: Partial<Record<ChangeScope, ChangePage>>
  agent: string
  project: string
  id: string
  title: string
  initialTitle?: boolean
  key: string
  phase: Phase
  expiredApprovalTurn?: string
  desktopApprovalTurn?: string
  turn: string
  step: number
  offset: number
  live: string
  liveKey?: string
  restoredLive?: string
  action: string
  steers?: import('./steerEcho.ts').SteerEcho[]
  history: Entry[]
  historyRequest?: { before: number }
  older: boolean
  loaded: boolean
  noteKey?: CopyKey
  readonly note: string
  draft: string
  commandAsText?: { query: string }
  pick?: Pick
  startPermission?: PermissionMode
  sendingDraft?: boolean
  attachments?: Upload[]
  upload?: UploadProgress
  picking?: boolean
  uploadError?: CopyKey
  outgoingFiles?: string[]
  taskResult?: { id: string; title: string; prompt: string; state: TaskAction | 'unknown' }
  nextPermission?: { mode: PermissionMode; from: PermissionMode; turn: string; blocked?: boolean }
  pending?: Approval
  question?: QuestionForm
  heldDraft?: boolean
  seen?: number
  seenSteps?: number
  version: number
  lastSync: number
  requestedAt?: number
  previousTurn?: string
  outgoing?: string
  uncertain?: boolean
  receiptKey?: CopyKey
  readonly receipt: string
  receiptFor?: { turn: string; request?: string; selection?: string; reply?: Entry }
  queue: Queued[]
  paused: boolean
}
// Keep the composer reversible while checking a staged permission.
export function previewText(r: Room) {
  return r.outgoing ?? (r.sendingDraft ? r.draft.trim() : undefined)
}

export const names: Record<string, string> = { cc: 'Claude Code', codex: 'Codex', agy: 'Antigravity' }
export const phaseCopyKey: Record<Phase, CopyKey> = {
  unknown: 'phase.unknown',
  waiting: 'phase.waiting',
  running: 'phase.running',
  pending: 'phase.pending',
  completed: 'phase.completed',
  failed: 'phase.failed',
  cancelled: 'phase.cancelled',
}
const errorKeys: Record<string, CopyKey> = {
  invalid_invite: 'error.invalidInvite',
  authentication: 'error.authentication',
  pair_unconfirmed: 'error.pairUnconfirmed',
  invalid_frame: 'error.invalidFrame',
  scan_unavailable: 'error.scanUnavailable',
  camera_denied: 'error.cameraDenied',
  storage: 'error.storage',
  offline: 'error.offline',
}
export function errorKey(e: unknown): CopyKey | undefined {
  const code = e instanceof Error ? e.message : ''
  if (code === 'cancelled') return undefined
  return errorKeys[code] ?? 'error.generic'
}
export function errorText(e: unknown): string {
  const key = errorKey(e)
  return key ? t(key) : ''
}

// Receipt keys are translated dynamically so a language change can't strand
// an in-flight notice in the previous language.
export const refKey = (r: Room, req: Approval) => JSON.stringify([r.key, ref(req)])
// A receipt describes a single request or stop. Keep the replay guard separately.
export function reconcileReceipt(r: Room, turn: string, request?: string) {
  const scope = r.receiptFor
  if (scope && (scope.turn !== turn || (request && scope.request && scope.request !== request))) {
    r.receiptKey = undefined
    r.receiptFor = undefined
  }
}
export const roomKey = (host: string, agent: string, scope: 'draft' | 'chat', id: string) =>
  JSON.stringify([host, agent, scope, id])
export function room(key: string, agent: string, project: string, id: string, title: string): Room {
  return {
    key,
    agent,
    project,
    id,
    title,
    turn: '',
    step: -1,
    offset: 0,
    phase: 'unknown',
    live: '',
    action: '',
    loaded: !id,
    queue: [],
    paused: false,
    history: [],
    older: false,
    noteKey: undefined,
    get note() {
      return this.noteKey ? t(this.noteKey) : ''
    },
    receiptKey: undefined,
    get receipt() {
      if (this.receiptKey === 'receipt.questionSubmitted' && this.receiptFor?.selection)
        return t('question.selected', { selection: this.receiptFor.selection })
      return this.receiptKey ? t(this.receiptKey) : ''
    },
    draft: '',
    version: 0,
    lastSync: 0,
  }
}
export function validPick(m: Model[], pick: Pick) {
  return m.some(
    (model) =>
      model.id === pick.model &&
      (pick.fast === undefined || (typeof pick.fast === 'boolean' && model.fast === true)) &&
      (model.efforts?.length ? model.efforts.includes(pick.effort) || (pick.fast !== undefined && !pick.effort) : !pick.effort),
  )
}
export function draftDefault(g: Agent, page: Extract<Reply, { type: 'session.snapshot' }>['body']): Pick | undefined {
  const value = page.start_default
  if (!g.capabilities.includes('message.start-default') || !value?.model) return
  const pick = { model: value.model, effort: value.effort ?? '' }
  if (validPick(page.models ?? [], pick)) return pick
}
