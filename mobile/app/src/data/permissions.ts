import type { Client, Json, Room } from './client.ts'

export const codexModes = ['on-request', 'approve-for-me', 'full-access', 'custom'] as const
export const ccModes = ['default', 'acceptEdits', 'plan', 'auto', 'dontAsk', 'bypassPermissions'] as const
export const agyModes = ['review', 'auto', 'turbo'] as const
const planExitStates = ['request', 'waiting', 'confirm', 'desktop'] as const
const sandboxes = ['readOnly', 'workspaceWrite', 'dangerFullAccess', 'other'] as const
export type PermissionMode = (typeof codexModes)[number] | (typeof ccModes)[number] | (typeof agyModes)[number]
export type Sandbox = (typeof sandboxes)[number]
export type PermissionSnapshot = {
  session_id: string
  mode: PermissionMode
  sandbox?: Sandbox
  profile?: string
  revision: string
  choices: PermissionMode[]
  origin?: 'conversation' | 'project' | 'global'
  default_mode?: PermissionMode
  plan_exit?: (typeof planExitStates)[number]
}

type Request = (type: 'permission.read' | 'permission.set', body: Json, room: Room) => Promise<unknown>
type PermissionHost = Pick<Client, 'active' | 'capability' | 'emit' | 'subscribe' | 'modelSettings' | 'isCLI' | 'project'>
type Scope = {
  room: Room
  value?: PermissionSnapshot
  reading?: Promise<void>
  changing: boolean
  lastRead: number
  stopWaiting?: () => void
  // AGY hides delegated modes while busy. Keep a known restriction within
  // this visit, and pin whether the user's selection meant inheritance.
  agyChoices?: PermissionMode[]
  agyPreset?: PermissionSnapshot
  // Local intent is never restored from a snapshot or retained across reconnects.
  exit?: { requested: string }
  note?: 'unavailable' | 'rechecked' | 'desktop' | 'different'
}
const supported = (agent: string): readonly string[] =>
  agent === 'codex' ? codexModes : agent === 'cc' ? ccModes : agent === 'agy' ? agyModes : []

// Never infer an agent's mode from its one-off approval capability or from a label.
export function parsePermissions(r: Room, response: unknown): PermissionSnapshot | undefined {
  const reply = response as { type?: string; body?: Partial<PermissionSnapshot> } | undefined
  const body = reply?.body
  const modes = supported(r.agent)
  if (
    reply?.type !== 'permission.snapshot' ||
    !body ||
    !r.id ||
    body.session_id !== r.id ||
    !body.mode ||
    !modes.includes(body.mode) ||
    typeof body.revision !== 'string' ||
    !body.revision.trim() ||
    body.revision.length > 160 ||
    !Array.isArray(body.choices) ||
    body.choices.length > 12 ||
    (body.origin !== undefined &&
      (r.agent !== 'agy' ||
        !['global', 'project', 'conversation'].includes(body.origin) ||
        !body.default_mode ||
        !modes.includes(body.default_mode) ||
        (body.origin !== 'conversation' && body.default_mode !== body.mode))) ||
    (body.origin === undefined && body.default_mode !== undefined) ||
    (body.plan_exit !== undefined &&
      (r.agent !== 'cc' || body.mode !== 'plan' || body.sandbox !== undefined || body.profile !== undefined ||
        !planExitStates.includes(body.plan_exit))) ||
    (r.agent === 'agy' && (body.profile !== undefined || body.sandbox !== undefined ||
      body.choices.some(mode => !modes.includes(mode)))) ||
    (body.sandbox !== undefined && !sandboxes.includes(body.sandbox))
  )
    return
  const choices = [
    ...new Set(body.choices.filter((mode) => mode !== 'custom' && modes.includes(mode))),
  ]
  const profile =
    r.agent === 'codex' &&
    body.mode === 'custom' &&
    typeof body.profile === 'string' &&
    /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/.test(body.profile)
      ? body.profile
      : undefined
  return {
    session_id: r.id,
    mode: body.mode,
    sandbox: body.sandbox,
    profile,
    ...(body.origin && { origin: body.origin, default_mode: body.default_mode }),
    ...(body.plan_exit && { plan_exit: body.plan_exit }),
    revision: body.revision,
    choices,
  }
}

export function menuModes(snapshot: PermissionSnapshot) {
  return snapshot.choices.includes(snapshot.mode)
    ? snapshot.choices
    : [snapshot.mode, ...snapshot.choices]
}

function permissionChange(value: PermissionSnapshot, mode: PermissionMode) {
  return {
    session_id: value.session_id, mode, revision: value.revision,
    ...(value.origin === 'conversation' && value.default_mode === mode && { reset_to_default: true }),
  }
}

// A request to restore inheritance must not silently turn into a pinned
// override (or vice versa) if the project or global default changed.
function samePresetIntent(from: PermissionSnapshot, mode: PermissionMode, now: PermissionSnapshot) {
  if (from.default_mode !== now.default_mode) return false
  if (!from.origin || now.mode !== mode) return from.origin === now.origin
  return from.origin === 'conversation' && from.default_mode === mode
    ? now.origin === 'project' || now.origin === 'global'
    : now.origin === 'conversation'
}

// A separate, disposable scope prevents a reply from a previous visit to the
// same room from winning a race. No policy is cached in device metadata.
export class PermissionSync {
  private scope?: Scope
  private host: PermissionHost
  private request: Request

  constructor(host: PermissionHost, request: Request) {
    this.host = host
    this.request = request
  }
  // A first-message selection is local to the draft. It is never a
  // permission.set on an existing chat or an update to the project default.
  startChoices(r: Room): PermissionMode[] {
    if (r.id || this.host.active !== r || !this.host.capability(r, 'permission.start') ||
        !this.host.capability(r, 'session.start') || this.host.isCLI(r)) return []
    const modes = this.host.project(r)?.start_permissions
    return Array.isArray(modes)
      ? [...new Set(modes.filter(mode => mode !== 'custom' && supported(r.agent).includes(mode)))]
      : []
  }
  invalidStart(r: Room) {
    return !r.id && !!r.startPermission && !this.startChoices(r).includes(r.startPermission)
  }
  selectStart(r: Room, mode?: PermissionMode) {
    if (this.host.active !== r || r.id || r.action || r.outgoing || r.uncertain ||
        (mode && !this.startChoices(r).includes(mode))) return false
    r.startPermission = mode
    if (r.noteKey === 'note.permissionNotApplied') r.noteKey = undefined
    this.host.emit()
    return true
  }
  clear() {
    const s = this.scope
    s?.stopWaiting?.()
    // Keep the unsent message guarded across visits. A prior visit cannot
    // authorize a change after reconnecting, even to the same turn ID.
    if (s?.room.nextPermission) s.room.nextPermission = { ...s.room.nextPermission, blocked: true }
    this.scope = undefined
  }
  readable(r: Room) {
    return (
      this.host.active === r &&
      !!r.id &&
      supported(r.agent).length > 0 &&
      this.host.capability(r, 'permission.read')
    )
  }
  private current(r: Room) {
    return this.scope?.room === r && this.readable(r) ? this.scope : undefined
  }
  private remember(s: Scope, value?: PermissionSnapshot) {
    s.value = value
    s.lastRead = Date.now()
    if (s.room.agent === 'agy' && value?.choices.length) s.agyChoices = value.choices
  }
  snapshot(r: Room) {
    return this.current(r)?.value
  }
  changing(r: Room) {
    const s = this.current(r)
    return !!(s?.changing || s?.exit || s?.value?.plan_exit === 'waiting')
  }
  notice(r: Room) {
    return this.current(r)?.note
  }
  writable(r: Room) {
    const value = this.snapshot(r)
    return (
      !!value &&
      value.mode !== 'custom' &&
      !value.plan_exit &&
      this.host.capability(r, 'permission.set') &&
      value.choices.some((m) => m !== value.mode)
    )
  }
  private noConflict(r: Room) {
    return (
      r.loaded &&
      !r.pending && !r.question && !this.host.modelSettings.changing(r) &&
      !r.action &&
      !r.uncertain &&
      !r.outgoing &&
      !r.queue.length
    )
  }
  idle(r: Room) {
    return this.noConflict(r) && ['completed', 'cancelled', 'failed'].includes(r.phase) && !this.changing(r)
  }
  canSet(r: Room, expected: PermissionSnapshot, mode: PermissionMode) {
    return (
      this.snapshot(r) === expected &&
      this.writable(r) &&
      this.idle(r) &&
      mode !== expected.mode &&
      mode !== 'custom' &&
      expected.choices.includes(mode)
    )
  }
  // Transcript state and native settings are separate reads. Either can
  // arrive first, including a final delta before the engine offers a switch.
  // Presets are local intent only. Only a fresh idle offer can authorize a write.
  canStage(r: Room, value: PermissionSnapshot) {
    return this.snapshot(r) === value && !r.action &&
      (!!r.nextPermission || !this.idle(r) || !this.writable(r)) &&
      this.host.capability(r, 'permission.set') && !this.changing(r) &&
      !this.host.modelSettings.changing(r) && !value.plan_exit &&
      ((r.agent === 'codex' && value.mode !== 'custom') ||
       (r.agent === 'agy' && this.availableAGYPresets(r, value).some(m => m !== value.mode)) ||
       (r.agent === 'cc' && !this.host.isCLI(r) && value.mode !== 'plan' && value.mode !== 'dontAsk'))
  }
  private availableAGYPresets(r: Room, value: PermissionSnapshot): readonly PermissionMode[] {
    if (value.choices.length) return value.choices
    return this.current(r)?.agyChoices ?? agyModes
  }
  menu(r: Room, value: PermissionSnapshot): readonly PermissionMode[] {
    if (!this.canStage(r, value) || this.writable(r)) return menuModes(value)
    if (r.agent === 'agy') return this.availableAGYPresets(r, value)
    return r.agent === 'codex' ? ['on-request', 'approve-for-me', 'full-access']
      : ['auto', 'default', 'acceptEdits', 'plan', 'bypassPermissions']
  }
  needsReview(r: Room) {
    const next = r.nextPermission
    const value = this.snapshot(r)
    const preset = this.current(r)?.agyPreset
    return !!next && (!!next.blocked || !value || !this.host.capability(r, 'permission.set') ||
      (next.turn !== '' && !!r.turn && next.turn !== r.turn) ||
      (value.mode !== next.from && value.mode !== next.mode) ||
      (r.agent === 'agy' && (!preset || !samePresetIntent(preset, next.mode, value))) ||
      (value.mode !== next.mode && (r.agent === 'agy' ? value.choices.length > 0 : this.writable(r)) &&
        !value.choices.includes(next.mode)))
  }
  canChoose(r: Room, value: PermissionSnapshot, mode: PermissionMode) {
    if (r.nextPermission && mode === value.mode && this.snapshot(r) === value && !this.changing(r)) return true
    if (!this.canStage(r, value)) return !r.nextPermission && this.canSet(r, value, mode)
    return this.menu(r, value).includes(mode) &&
      (this.needsReview(r) || mode !== (r.nextPermission?.mode ?? value.mode))
  }
  async choose(r: Room, value: PermissionSnapshot, mode: PermissionMode) {
    if (!this.canChoose(r, value, mode)) return false
    if (!r.nextPermission && !this.canStage(r, value)) return this.set(r, value, mode)
    const s = this.current(r)
    if (!s) return false
    s.stopWaiting?.()
    s.stopWaiting = undefined
    // While waiting for the first delta, r.turn still names the previous
    // turn. Pin the first real turn once, never a later Desktop turn.
    const waiting = r.phase === 'waiting'
    const previous = waiting ? r.previousTurn : undefined
    const intent = mode === value.mode ? undefined : { mode, from: value.mode, turn: waiting ? '' : r.turn }
    r.nextPermission = intent
    s.agyPreset = intent && r.agent === 'agy' ? value : undefined
    if (intent && !intent.turn) {
      s.stopWaiting = this.host.subscribe(() => {
        if (this.current(r) !== s || r.nextPermission !== intent || !r.turn ||
            r.phase === 'waiting' || r.phase === 'unknown' ||
            (waiting && (r.turn === previous || r.turn === 'idle'))) return
        s.stopWaiting?.()
        s.stopWaiting = undefined
        r.nextPermission = { ...intent, turn: r.turn }
        this.host.emit()
      })
    }
    if (r.noteKey === 'note.permissionNotApplied') r.noteKey = undefined
    this.host.emit()
    return true
  }
  // One explicit choice covers the next phone submission only. A queue
  // advances through this same gate. Never resubmit an ambiguous setting.
  async beforeSend(r: Room, unchanged: () => boolean): Promise<boolean> {
    const intent = r.nextPermission
    if (!intent) return true
    const s = this.current(r)
    const ready = () => !!s && this.current(r) === s && r.nextPermission === intent &&
      !r.action && r.loaded && !r.pending && !r.question && !r.uncertain && !r.outgoing &&
      ['completed', 'cancelled', 'failed'].includes(r.phase) && !!intent.turn && r.turn === intent.turn &&
      this.host.capability(r, 'permission.set') && !this.host.modelSettings.changing(r) && unchanged()
    if (this.changing(r) || intent.blocked) return false
    if (!s || !ready()) {
      s?.stopWaiting?.()
      r.nextPermission = { ...intent, blocked: true }
      this.host.emit()
      return false
    }
    s.changing = true
    s.note = undefined
    this.host.emit()
    try {
      if (s.reading) await s.reading
      if (!ready()) return false
      const state = await this.fetch(r)
      if (!ready()) return false
      this.remember(s, state)
      if (!state) {
        s.note = 'unavailable'
        return false
      }
      if (state.plan_exit && state.plan_exit !== 'request') return false
      if (r.agent === 'agy' && (!s.agyPreset || !state.choices.length ||
          !samePresetIntent(s.agyPreset, intent.mode, state))) return false
      if (state.mode === intent.mode) {
        r.nextPermission = undefined
        return true
      }
      if (state.mode !== intent.from || state.plan_exit || !state.choices.includes(intent.mode)) return false
      const reply = await this.request('permission.set', permissionChange(state, intent.mode), r).catch(() => undefined)
      const result = parsePermissions(r, reply)
      if (this.current(r) !== s) return false
      const value = result ?? await this.fetch(r)
      if (this.current(r) !== s) return false
      this.remember(s, value)
      if (!value) s.note = 'unavailable'
      else if ((reply as { body?: { code?: string } } | undefined)?.body?.code === 'desktop_confirmation')
        s.note = 'desktop'
      if (!result || result.mode !== intent.mode || !ready()) return false
      if (r.agent === 'agy' && (result.revision === state.revision ||
          !samePresetIntent(state, intent.mode, result))) return false
      r.nextPermission = undefined
      return true
    } finally {
      s.changing = false
      if (r.nextPermission === intent) r.nextPermission = { ...intent, blocked: true }
      this.host.emit()
    }
  }
  async read(r: Room, force = true) {
    if (!this.readable(r)) {
      if (this.scope?.room === r) this.clear()
      return
    }
    if (this.scope?.room !== r) this.scope = { room: r, changing: false, lastRead: -Infinity }
    const s = this.scope
    if (s.reading) return s.reading
    const cadence = s.exit || s.value?.plan_exit === 'waiting' ? 700 : 2000
    if (s.changing || (!force && Date.now() - s.lastRead < cadence)) return
    s.reading = this.fetch(r).then((value) => {
      if (this.current(r) !== s) return
      s.reading = undefined
      s.lastRead = Date.now()
      const unchanged = JSON.stringify(s.value) === JSON.stringify(value)
      // Only a single waiting → confirm transition can belong to this visit.
      // A replacement prompt, a lost capability or another approval ends it.
      const advanced = s.value?.plan_exit === 'waiting' && value?.plan_exit === 'confirm' &&
        value.revision !== s.value.revision
      if (s.exit && (!(unchanged || advanced) || !this.canContinueExit(r, s.exit.requested, value))) {
        s.exit = undefined
      } else if (unchanged && (value || s.note === 'unavailable')) return
      this.remember(s, value)
      if (r.agent === 'agy' && r.nextPermission && this.needsReview(r)) {
        s.stopWaiting?.()
        r.nextPermission = { ...r.nextPermission, blocked: true }
      }
      s.note = value ? undefined : 'unavailable'
      this.host.emit()
    })
    return s.reading
  }
  supportsPlanExit(r: Room) {
    return r.agent === 'cc' && !this.host.isCLI(r) &&
      this.host.capability(r, 'permission.plan-exit')
  }
  private async fetch(r: Room) {
    const reply = await this.request('permission.read', { session_id: r.id }, r).catch(() => undefined)
    const value = parsePermissions(r, reply)
    if (r.agent === 'agy' && !!value?.origin !== this.host.capability(r, 'permission.origin')) return
    return value
  }

  offersPlanExit(r: Room) {
    return this.supportsPlanExit(r) && this.host.capability(r, 'permission.set') &&
      this.snapshot(r)?.plan_exit === 'request'
  }
  private canContinueExit(r: Room, requested: string, value?: PermissionSnapshot) {
    return this.supportsPlanExit(r) && this.host.capability(r, 'permission.set') && this.noConflict(r) &&
      (value?.plan_exit === 'waiting' || value?.plan_exit === 'confirm') && value.revision !== requested
  }
  requestPlanExit(r: Room, expected: PermissionSnapshot) {
    return this.submitExit(r, expected, 'request')
  }
  // A render never consumes the prompt. Identical polls keep this object stable,
  // while a new revision, disconnect or a different visit disarms both buttons.
  planExitConfirmation(r: Room) {
    const s = this.current(r)
    if (s?.exit && !s.changing && s.value?.plan_exit === 'confirm' &&
      this.canContinueExit(r, s.exit.requested, s.value)) return s.value
  }
  answerPlanExit(r: Room, expected: PermissionSnapshot, decision: 'confirm' | 'cancel') {
    return this.submitExit(r, expected, decision)
  }
  private async submitExit(r: Room, expected: PermissionSnapshot, action: 'request' | 'confirm' | 'cancel') {
    const s = this.current(r)
    if (!s || !expected || s.changing || s.value !== expected) return false
    if (s.reading) await s.reading
    if (this.current(r) !== s || s.changing || s.value !== expected) return false
    if (action === 'request') {
      if (!this.offersPlanExit(r) || !this.idle(r)) return false
    } else if (this.planExitConfirmation(r) !== expected) return false
    s.exit = undefined
    s.changing = true
    s.note = undefined
    this.host.emit()
    const reply = await this.request('permission.set', {
      session_id: r.id, mode: 'plan', revision: expected.revision,
      plan_exit: action,
    }, r).catch(() => undefined)
    if (this.current(r) !== s) return false
    const result = parsePermissions(r, reply)
    // A failed write never creates local intent. After a decision always read
    // the actual Desktop mode, including when Desktop kept this chat in Plan.
    const value = action === 'request' && result && result.plan_exit !== 'confirm'
      ? result : await this.fetch(r)
    if (this.current(r) !== s) return false
    if (action === 'request' && this.canContinueExit(r, expected.revision, result) &&
      result?.revision === value?.revision && result?.plan_exit === value?.plan_exit)
      s.exit = { requested: expected.revision }
    s.value = value
    s.lastRead = Date.now()
    s.changing = false
    s.note = !value ? 'unavailable' : !result ? 'rechecked' : undefined
    this.host.emit()
    if (!result || !value) return false
    if (action === 'request') return !!s.exit
    return action === 'confirm' ? value.mode !== 'plan' : value.mode === 'plan'
  }

  async set(r: Room, expected: PermissionSnapshot, mode: PermissionMode): Promise<boolean> {
    const s = this.current(r)
    if (!s || !this.canSet(r, expected, mode)) return false
    // Wait for an already-issued read, then re-check the exact snapshot shown
    // at tap time, the active room, live turn, pending approval and write gate.
    if (s.reading) await s.reading
    if (this.current(r) !== s || !this.canSet(r, expected, mode)) return false
    s.changing = true
    s.note = undefined
    this.host.emit()
    const reply = await this.request('permission.set', permissionChange(expected, mode), r).catch(() => undefined)
    if (this.current(r) !== s) return false
    const desktop = (reply as {body?: {code?:string}} | undefined)?.body?.code === 'desktop_confirmation'
    const result = parsePermissions(r, reply)
    // A rejection or an ambiguous response permits a read only. Never retry a write.
    const value = result ?? (await this.fetch(r))
    if (this.current(r) !== s) return false
    this.remember(s, value)
    s.changing = false
    s.note = desktop && value?.mode !== mode ? 'desktop' : !value
      ? 'unavailable'
      : !result
        ? 'rechecked'
        : value.mode !== mode
          ? 'different'
          : undefined
    this.host.emit()
    return !!result && result.mode === mode
  }
}
