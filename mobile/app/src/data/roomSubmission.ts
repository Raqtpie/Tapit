import type { Client, ClientRuntime } from './client.ts'
import { confirmedTitle } from './projects.ts'
import { questionReply } from './questions.ts'
import { type Json, type Room, refKey, roomKey } from './session.ts'
import type { Upload } from './uploads.ts'

// Replay protection follows the room object, not the transport handle. After
// a confirmed turn ends, a delayed read can still report cards for that turn.
// Keep that turn until we see a newer one or the entire room is evicted.
class RoomDecisions<T> {
  private readonly records = new WeakMap<Room, Map<string, { turn: string; value: T }>>()
  get(r: Room, key: string) {
    return this.records.get(r)?.get(key)?.value
  }
  set(r: Room, key: string, turn: string, value: T) {
    let rows = this.records.get(r)
    if (!rows) this.records.set(r, rows = new Map())
    rows.set(key, { turn, value })
  }
  trim(r: Room) {
    const rows = this.records.get(r)
    if (!rows || !r.turn || r.turn === 'idle') return
    for (const [key, row] of rows) if (row.turn !== r.turn) rows.delete(key)
    if (!rows.size) this.records.delete(r)
  }
}

// Outgoing messages, approvals and decisions share one per-room submission lock.
export class RoomSubmission {
  private readonly ctx: ClientRuntime
  private readonly client: Client
  readonly blocked = new RoomDecisions<'attempted' | 'unavailable'>()
  readonly closedQuestions = new RoomDecisions<'attempted' | 'submitted' | 'unavailable' | 'ended'>()
  // CC can return a previous terminal turn after a reconnect. Keep local
  // decisions separate from transient receipts and per-request references.
  readonly closedContinuations = new WeakMap<Room, Set<string>>()

  constructor(ctx: ClientRuntime) {
    this.ctx = ctx
    this.client = ctx.client
  }

  closeContinuation(r: Room, turn: string) {
    if (r.agent !== 'cc') return
    const turns = this.closedContinuations.get(r)
    if (turns) turns.add(turn)
    else this.closedContinuations.set(r, new Set([turn]))
    r.expiredApprovalTurn = undefined
    r.paused = true
  }

  async submit(r: Room, kind: string, body: Json, fromQueue = false, files?: Upload[]) {
    if (r.action || this.client.active !== r || !this.ctx.catalog.capability(r, kind)) return
    const sameWorkspace = () => kind !== 'session.start' ||
      (body.agent === r.agent && body.project === r.project && this.ctx.worktree.matches(r, body.worktree))
    if (!sameWorkspace()) return
    const known =
      kind === 'session.start' ? new Set(this.ctx.catalog.group(r.agent)?.sessions.map((t) => t.id)) : undefined
    const answering = kind === 'question.answer' ? r.question : undefined
    r.action = kind
    if (r.taskResult?.state !== 'unknown') r.taskResult = undefined
    // Only the transcript is optimistic. Keep the original composer text
    // for recovery and wait for a real host ID before publishing a room.
    const posting = kind === 'session.start' || kind === 'message.send'
    if (posting) {
      r.sendingDraft = !fromQueue && !body.suggestion
      r.outgoingFiles = files?.map(f => f.name)
      r.uploadError = undefined
      r.outgoing = String(body.text)
    }
    r.noteKey = undefined
    r.receiptKey = undefined
    r.receiptFor = answering
      ? { turn: answering.turn_id, request: answering.key }
      : kind === 'approval.decision' && r.pending
        ? { turn: r.pending.turn_id, request: refKey(r, r.pending) }
        : kind === 'session.stop'
          ? { turn: r.turn }
          : undefined
    const version = ++r.version
    if (posting && files?.length) {
      const progress = { percent: 0, cancelled: false }
      r.upload = progress
      r.action = 'attachment.upload'
      this.client.emit()
      const ids = await this.client.uploads.transfer(r, files, progress, version, sameWorkspace)
      if (r.version !== version || r.upload !== progress) return 'upload_failed'
      r.upload = undefined
      if (!ids || progress.cancelled || this.client.active !== r || !this.ctx.catalog.capability(r, kind) ||
          !sameWorkspace() || (!r.id && this.client.permissions.invalidStart(r))) {
        r.action = ''
        r.sendingDraft = false
        r.outgoing = undefined
        r.outgoingFiles = undefined
        r.receiptKey = progress.cancelled ? 'upload.canceled' : 'upload.failed'
        if (!fromQueue) this.client.emit()
        return 'upload_failed'
      }
      body = { ...body, attachments: ids }
      r.action = kind
    }
    this.client.emit()
    const reply = await this.ctx.connection.rpc(kind, body, r)
    if (!reply || version !== r.version) return 'unconfirmed'
    r.action = ''
    if (posting) {
      r.sendingDraft = false
      r.outgoing = undefined
      r.outgoingFiles = undefined
    }
    if (answering) r.question = undefined
    if (
      kind === 'session.start' &&
      reply.type === 'session.snapshot' &&
      reply.body.agent === r.agent &&
      Array.isArray(reply.body.sessions) &&
      reply.body.sessions.length === 1
    ) {
      const t = reply.body.sessions[0],
        g = this.ctx.catalog.group(r.agent)
      if (g && this.ctx.catalog.inScope(r) && t.project === r.project && t.id && !known?.has(t.id)) {
        const key = roomKey(this.client.current!.device, r.agent, 'chat', t.id)
        const cached = this.ctx.state.rooms.get(key)
        if (!cached || cached.project === r.project) {
          const text = String(body.text)
          const title = confirmedTitle(t)
          const created = cached ?? r
          ++this.ctx.catalog.creationVersion
          g.sessions = [{ ...t, title }, ...g.sessions.filter((row) => row.id !== t.id)]
          this.ctx.state.rooms.delete(r.key)
          this.client.uploads.release(files)
          r.attachments = undefined
          r.draft = ''
          r.pick = undefined
          r.startPermission = undefined
          created.key = key
          created.id = t.id
          created.title = title
          created.initialTitle = true
          created.seen = Date.now()
          const device = this.client.current!.device
          const folds = this.ctx.catalog.toggledGroups.get(device) ?? new Set<string>()
          folds.delete(JSON.stringify(['agent', g.name, '']))
          folds.add(JSON.stringify(['sessions', g.name, t.project]))
          folds.delete(JSON.stringify(['drawer', g.name, t.project]))
          this.ctx.catalog.toggledGroups.set(device, folds)
          if (!cached?.history.some(e => e.role === 'user' && e.text === text)) {
            created.outgoing = text
            created.outgoingFiles = files?.map(f => f.name)
          }
          this.ctx.state.rooms.set(key, created)
          if (this.client.active === r) {
            this.client.active = created
            this.ctx.catalog.remember(created)
            await this.ctx.state.sync(created)
          }
          this.client.emit()
          return
        }
      }
    }
    if (kind === 'session.start' && !r.id && reply.type === 'session.result' &&
        reply.body.accepted === false && (reply.body.code === 'start_not_dispatched' || reply.body.code === 'not_available')) {
      // Refresh the offer only. The user owns the next submission.
      if (body.worktree) this.ctx.worktree.invalidate(r)
      r.uncertain = false
      r.receiptKey = 'receipt.startNotDispatched'
      this.client.emit()
      if (this.client.active === r) {
        if (r.agent !== 'cc' || this.ctx.catalog.isCLI(r) || !this.ctx.catalog.capability(r, 'session.prepare-start')) {
          this.client.emit()
          await this.ctx.catalog.refreshModels(r)
        } else await this.ctx.catalog.startRecovery.notDispatched(r)
      }
      this.client.emit()
      return
    }
    // An explicit preflight refusal confirms this handset started no turn.
    // Keep the user's selections and never revive the same Continue action.
    if (reply.type === 'session.result' && reply.body.accepted === false &&
        (kind === 'message.send' || kind === 'session.continue') &&
        ((kind === 'message.send' && reply.body.code === 'not_available') ||
          (r.agent === 'cc' && (reply.body.code === 'prompt_not_submitted' ||
            (kind === 'session.continue' && reply.body.code === 'continuation_unavailable'))))) {
      this.closeContinuation(r, r.turn)
      r.uncertain = false
      r.outgoing = undefined
      r.previousTurn = undefined
      r.requestedAt = undefined
      if (reply.body.code === 'continuation_unavailable') {
        // Another handset may already have continued. Read its current
        // state without waking an inactive session or retrying the request.
        await this.ctx.state.sync(r)
        return reply.body.code
      }
      if (body.suggestion) {
        await this.ctx.state.sync(r)
        r.receiptKey = 'receipt.suggestionUnavailable'
        this.client.emit()
        return reply.body.code
      }
      if (kind === 'message.send' && !fromQueue) r.heldDraft = true
      r.receiptFor = { turn: r.turn }
      r.receiptKey = 'receipt.promptNotSubmitted'
      if (!fromQueue) this.client.emit() // advance restores the queue head before publishing.
      return 'prompt_not_submitted'
    }
    // Only a definite refusal of this specific operation can resume polling automatically.
    // Reset the read cursor, never replay the write, and don't wake an inactive CC session.
    if (reply.type === 'session.result' && !reply.body.accepted) {
      const { code } = reply.body
      const busy = code === 'turn_busy' && kind === 'message.send'
      const stale = code === 'approval_unavailable' && kind === 'approval.decision'
      const gone = code === 'question_unavailable' && answering
      if (busy || stale || gone) {
        r.uncertain = false
        r.paused = true
        r.outgoing = undefined
        if (gone) {
          this.closedQuestions.set(r, gone.key, gone.turn_id, 'unavailable')
          r.receiptKey = 'receipt.questionUnavailable'
        } else if (stale) {
          if (r.pending) this.blocked.set(r, refKey(r, r.pending), r.pending.turn_id, 'unavailable')
          r.receiptKey = 'receipt.approvalUnavailable'
        } else if (body.suggestion) {
          r.receiptKey = 'receipt.suggestionUnavailable'
        } else if (fromQueue) {
          r.receiptKey = 'receipt.turnBusyQueue'
        } else {
          r.heldDraft = true
          r.receiptKey = 'receipt.turnBusyDraft'
        }
        r.pending = undefined
        r.phase = 'unknown'
        await this.ctx.state.sync(r)
        this.client.emit()
        return code
      }
    }
    if (
      kind === 'session.start' ||
        reply.type !== 'session.result' || !reply.body.accepted ||
      reply.body.code !== 'submitted'
    ) {
      r.noteKey = kind === 'session.start' ? 'note.creationUnconfirmed' : 'note.resultUnconfirmed'
      r.uncertain = true
      this.client.emit()
      return
    }
    if (kind === 'message.send' || kind === 'session.continue') {
      if (kind === 'message.send') {
        this.client.uploads.release(files)
        r.outgoingFiles = files?.map(f => f.name)
        if (!fromQueue && !body.suggestion) {
          r.attachments = undefined
          r.draft = ''
          r.heldDraft = false
          r.pick = undefined
        }
        r.outgoing = String(body.text)
      }
      r.previousTurn = r.turn
      r.expiredApprovalTurn = undefined
      r.phase = 'waiting'
      r.requestedAt = Date.now()
      r.live = ''
      r.liveKey = undefined
    } else if (answering) {
      this.closedQuestions.set(r, answering.key, answering.turn_id, 'submitted')
      const first = answering.answers[0]
      if (r.receiptFor && r.agent === 'codex' && this.ctx.catalog.capability(r, 'session.replies'))
        r.receiptFor.reply = questionReply(answering)
      if (r.receiptFor && answering.questions.length === 1 && !first.custom)
        r.receiptFor.selection = first.selected.map((i) => answering.questions[0].options[i].label).join(' · ')
      r.receiptKey = 'receipt.questionSubmitted'
    } else if (kind === 'approval.decision') r.receiptKey = 'receipt.decisionSubmitted'
    else r.receiptKey = body.all ? 'receipt.stopAllSubmitted' : 'receipt.stopSubmitted'
    this.client.emit()
    await this.ctx.state.read(r)
    this.client.emit()
  }
}
