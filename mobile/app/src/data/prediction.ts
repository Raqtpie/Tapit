import type { Client, Json, Reply, Room } from './client.ts'
import { GENERAL } from './projects.ts'
import { utf8Length } from './utf8.ts'

type Request = (kind: 'session.predict', body: Json, room: Room) => Promise<Reply | undefined>
type Target = { session_id: string; project: string; turn_id: string }
type View =
  | { state: 'confirm' | 'loading' | 'empty' | 'unavailable' }
  | { state: 'ready'; text: string }
type Visit = {
  room: Room
  automatic: boolean
  target: Target
  generation: number
  current: () => boolean
  detach: () => void
  view: View
}
type Session = {
  room: Room
  key: string
  project: string
  generation: number
  enabled: boolean
  seen: Set<string>
  running?: string
  scheduled?: () => void
}
const offer = { state: 'offer' } as const
const field = (s: unknown, max: number): s is string =>
  typeof s === 'string' && s.length > 0 && s.length <= max && s.trim() === s &&
  !/[\p{Cc}\p{Cs}\u2028-\u202e\u2066-\u2069]/u.test(s) && utf8Length(s) <= max

function result(target: Target, reply?: Reply): View {
  if (reply?.type !== 'session.prediction' || reply.body?.session_id !== target.session_id ||
      reply.body.project !== target.project || reply.body.turn_id !== target.turn_id) return { state: 'unavailable' }
  const text = reply.body.text
  if (text === undefined || text === '') return { state: 'empty' }
  if (!field(text, 512) || /^[\/／]/u.test(text)) return { state: 'unavailable' }
  return { state: 'ready', text }
}

// Keep suggestions out of the transcript and draft. Insert uses the normal
// held-draft path so a new desktop turn cannot turn it into a queued message.
export class PredictionSync {
  private readonly client: Client
  private readonly request: Request
  private readonly generation: () => number
  private active?: Visit
  private session?: Session
  private readonly pending = new WeakMap<Room, Visit>()

  constructor(client: Client, request: Request, generation: () => number) {
    this.client = client
    this.request = request
    this.generation = generation
  }

  private eligible(r: Room, beforeHistory = false) {
    const c = this.client
    return c.active === r && (r.agent === 'codex' || r.agent === 'cc') &&
      r.phase === 'completed' && r.draft === '' && r.turn !== 'idle' && c.capability(r, 'session.predict') &&
      field(r.id, 256) && field(r.project || GENERAL, 256) && field(r.turn, 256) &&
      !r.pending && !r.question && !r.heldDraft && !r.queue.length && !r.attachments?.length && !r.upload &&
      (beforeHistory || !r.outgoing) && r.historyRequest?.before !== 0 && r.expiredApprovalTurn !== r.turn &&
      r.desktopApprovalTurn !== r.turn && !c.permissions.planExitConfirmation(r) &&
      c.canEdit(r) && c.canPost(r) && c.capability(r, 'agent.route') && c.capability(r, 'session.read')
  }

  view(r: Room) {
    if (!this.eligible(r)) return
    if (this.active?.room === r && this.active.current()) return this.active.view
    // Hiding a pending request does not cancel a potentially billable call.
    const pending = this.pending.get(r)
    if (pending?.target.turn_id === r.turn && pending.generation === this.generation()) return
    return offer
  }

  private sessionFor(r: Room) {
    const s = this.session
    if (s?.room === r && s.key === r.key && s.project === r.project && s.generation === this.generation()) return s
  }

  automatic(r: Room) {
    return this.client.active === r && this.client.online && !!this.sessionFor(r)?.enabled
  }

  private track(r: Room): Session {
    return this.sessionFor(r) ?? (this.session = {
      room: r, key: r.key, project: r.project, generation: this.generation(), enabled: false, seen: new Set<string>(),
    })
  }

  // Consent is specific to this open chat and never written to settings.
  setAutomatic(r: Room, expected: View, enabled: boolean) {
    if (expected.state !== 'confirm') return false
    if (this.view(r) !== expected) {
      this.dismiss(r, expected)
      return false
    }
    const s = this.track(r)
    s.seen.add(r.turn)
    s.enabled = enabled
    s.running = undefined
    s.scheduled = undefined
    this.dismiss(r, expected)
    return true
  }

  stopAutomatic(r: Room) {
    const s = this.sessionFor(r)
    if (!s?.enabled) return
    s.enabled = false
    s.running = undefined
    s.scheduled = undefined
    if (this.active?.automatic) this.dismiss(r)
    else this.client.emit()
  }

  leave(r: Room) {
    if (this.session?.room === r) this.session = undefined
    if (this.active?.room === r) {
      this.active.detach()
      this.active = undefined
    }
  }

  // Only RoomSync can witness a live completion. Consume the turn even if
  // the composer is busy or its final history read fails. No retry on idle.
  observe(r: Room, force: boolean, completedHere: boolean) {
    if (this.client.active !== r || (r.agent !== 'cc' && r.agent !== 'codex') ||
        !this.client.capability(r, 'session.predict') || !field(r.turn, 256) || r.turn === 'idle') return
    const s = this.track(r)
    if (s.seen.has(r.turn)) return
    if (s.enabled && !force && r.phase === 'running') {
      s.running = r.turn
      return
    }
    s.seen.add(r.turn)
    // The final history page can be the first acknowledgement of our
    // outgoing prompt. Only the post-history check may dispatch the call.
    if (!completedHere || !s.enabled || s.running !== r.turn || !this.eligible(r, true) ||
        !this.client.capability(r, 'session.history')) return
    const { turn, version, history } = r
    const draft = this.client.store.getState().draft
    const settle = () => {
      if (s.scheduled !== settle || this.sessionFor(r) !== s) return
      s.scheduled = undefined
      if (!s.enabled || r.turn !== turn || r.version !== version || this.client.store.getState().draft !== draft ||
          r.history === history || r.historyRequest || this.view(r) !== offer) return
      void this.run(this.begin(r, true))
    }
    s.scheduled = settle
    return settle
  }

  open(r: Room, turn: string, version: number) {
    if (r.turn !== turn || r.version !== version || this.view(r) !== offer) return
    this.begin(r, false)
    this.client.emit()
  }

  private begin(r: Room, automatic: boolean) {
    this.active?.detach()
    const generation = this.generation(), { agent, key, turn, version } = r
    const target = { session_id: r.id, project: r.project || GENERAL, turn_id: turn }
    // The store reuses the snapshot on unrelated updates, but editing and
    // clearing the field publishes a different object even in one render.
    const draft = this.client.store.getState().draft
    const current = () => r.version === version && this.generation() === generation &&
      r.key === key && r.agent === agent && r.id === target.session_id && (r.project || GENERAL) === target.project &&
      r.turn === turn && this.client.store.getState().draft === draft
    const detach = this.client.subscribe(() => {
      if (!current() || !this.eligible(r)) {
        detach()
        this.active = undefined
      }
    })
    this.active = { room: r, automatic, target, generation, current, detach, view: { state: 'confirm' } }
    return this.active
  }

  dismiss(r: Room, expected?: View) {
    if (!expected && this.session?.room === r) this.session.scheduled = undefined
    if (this.active?.room !== r || (expected && this.active.view !== expected)) return
    this.active.detach()
    this.active = undefined
    this.client.emit()
  }

  async generate(r: Room, expected: View) {
    const visit = this.active
    if (!visit || expected.state !== 'confirm') return
    if (this.view(r) !== expected) return this.dismiss(r, expected)
    return this.run(visit)
  }

  private async run(visit: Visit) {
    const r = visit.room
    visit.view = { state: 'loading' }
    this.pending.set(r, visit)
    const pending = this.request('session.predict', visit.target, r).catch(() => undefined)
    this.client.emit()
    const reply = await pending
    if (this.pending.get(r) !== visit) return
    this.pending.delete(r)
    if (this.active === visit && this.view(r) === visit.view) visit.view = result(visit.target, reply)
    this.client.emit()
  }

  fill(r: Room, expected: View) {
    if (expected.state !== 'ready') return false
    if (this.view(r) !== expected) {
      this.dismiss(r, expected)
      return false
    }
    return this.client.fillDraft(r, expected.text)
  }
}
