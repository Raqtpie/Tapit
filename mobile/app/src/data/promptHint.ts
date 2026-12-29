import type { Client, Room } from './client.ts'
import { utf8Length } from './utf8.ts'

type Hint = {
  room: Room
  key: string
  id: string
  agent: string
  project: string
  turn: string
  version: number
  text: string
  until: number
}

function valid(text: unknown): text is string {
  return typeof text === 'string' && !!text && text.length <= 512 && utf8Length(text) <= 512 &&
    text.trim() === text && !/^[\/／!]|[\p{Cc}\p{Cs}\u2028-\u202e\u2066-\u2069]/u.test(text)
}

// Only the latest session.read can supply a hint. There is no request to
// generate one, and the suggestion is never part of a draft or transcript.
export class PromptHint {
  private client: Client
  private hint?: Hint
  private timer?: ReturnType<typeof setTimeout>
  private dismissed?: { room: Room; turn: string }

  constructor(client: Client) {
    this.client = client
  }

  private clear() {
    if (this.timer !== undefined) clearTimeout(this.timer)
    this.timer = undefined
    this.hint = undefined
  }

  leave(r?: Room) {
    if (!r || this.hint?.room === r) this.clear()
    if (!r || this.dismissed?.room === r) this.dismissed = undefined
  }

  private matches(h: Hint, r: Room) {
    return h.room === r && h.key === r.key && h.id === r.id && h.agent === r.agent &&
      h.project === r.project && h.turn === r.turn && h.version === r.version
  }

  // Allow a hint to arrive after the final text or be withdrawn on an
  // otherwise unchanged heartbeat. Never extend its life on a repeated read.
  observe(r: Room, text?: string) {
    const c = this.client
    if (c.active !== r) return false
    const old = this.hint
    if (this.dismissed && (this.dismissed.room !== r || this.dismissed.turn !== r.turn)) this.dismissed = undefined
    if (!valid(text) || this.dismissed || (r.agent !== 'cc' && r.agent !== 'codex') ||
        !r.id || !r.turn || r.turn === 'idle' || r.phase !== 'completed' ||
        !c.capability(r, 'session.prompt-suggestion') || !c.capability(r, 'agent.route') ||
        !c.capability(r, 'session.read') || r.draft || r.heldDraft || r.queue.length || r.attachments?.length ||
        r.picking || r.upload || r.pending || r.question || r.expiredApprovalTurn === r.turn || c.readOnly(r)) {
      if (old) this.clear()
      return !!old
    }
    if (old && this.matches(old, r) && old.text === text) return false
    this.clear()
    const { key, id, agent, project, turn, version } = r
    const hint = this.hint = { room: r, key, id, agent, project, turn, version, text, until: Date.now() + 30_000 }
    this.timer = setTimeout(() => {
      if (this.hint === hint) this.dismiss(r, hint)
    }, 30_000)
    return true
  }

  view(r: Room) {
    const c = this.client, h = this.hint
    if (!h || !this.matches(h, r) || h.until <= Date.now() ||
        !c.capability(r, 'session.prompt-suggestion') || !c.capability(r, 'agent.route') || !c.capability(r, 'session.read') ||
        r.phase !== 'completed' || r.draft || r.heldDraft || r.attachments?.length || r.queue.length ||
        r.pending || r.question || r.upload || r.outgoing || r.historyRequest?.before === 0 ||
        r.expiredApprovalTurn === r.turn || r.desktopApprovalTurn === r.turn ||
        c.permissions.planExitConfirmation(r) || !c.canEdit(r) || !c.canPost(r)) return
    return h
  }

  editing(r: Room) {
    if (this.client.active !== r || !r.turn) return
    this.dismissed = { room: r, turn: r.turn }
    this.clear()
  }

  dismiss(r: Room, expected: Hint) {
    if (this.hint !== expected || !this.matches(expected, r)) return
    this.editing(r)
    this.client.emit()
  }

  fill(r: Room, expected: Hint) {
    if (this.view(r) !== expected) return false
    this.editing(r)
    return this.client.fillDraft(r, expected.text)
  }
}
