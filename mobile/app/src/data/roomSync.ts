import { finishSteer, pendingSteer, reconcileSteers } from './steerEcho.ts'
import { uploadLabels } from './uploads.ts'
import { supportsStartRecovery } from './startRecovery.ts'
import { parseQuestion } from './questions.ts'
import { type Room, isDesktopSyncNote, refKey, reconcileReceipt } from './session.ts'
import type { Client, ClientRuntime } from './client.ts'

// An accepted send can precede a readable turn by many seconds, particularly
// while Antigravity is allocating the next run. Retry reads, never the send.
const submittedGrace = 45_000
const sweepInterval = 60_000
const idleLifetime = 10 * 60_000
type ReadTicket = {
  version: number
  turn: string
  step: number
  offset: number
  follow: boolean
  quiet?: boolean
  done?: Promise<void>
}

// Live history and incremental reads are scoped to the particular room and visit.
export class RoomSync {
  private readonly ctx: ClientRuntime
  private readonly client: Client
  constructor(ctx: ClientRuntime) {
    this.ctx = ctx
    this.client = ctx.client
  }
  readonly rooms = new Map<string, Room>()
  private readonly readTickets = new WeakMap<Room, ReadTicket>()
  private readonly historyRetry = new WeakMap<Room, { due: number; misses: number }>()
  private readonly idleSince = new WeakMap<Room, number>()
  private nextSweep = 0

  // Reuse the foreground heartbeat. Catalog rows keep their identity while
  // listed, but a dormant row no longer pins its transcript or old decisions.
  sweep(now: number) {
    if (now < this.nextSweep) return
    this.nextSweep = now + sweepInterval
    for (const r of this.rooms.values()) {
      if (r === this.client.active || this.ctx.related.keeps(r) || !r.id || r.action || r.historyRequest || r.uncertain ||
          r.draft || r.attachments?.length || r.pick || r.nextPermission || r.queue.length || r.outgoing || r.question || r.pending ||
          this.ctx.actions.suspendedQuestions.has(r) ||
          r.phase === 'running' || r.phase === 'pending' || r.phase === 'waiting') {
        this.idleSince.delete(r)
        continue
      }
      const since = this.idleSince.get(r)
      if (since === undefined) {
        if (r.phase !== 'unknown' || this.ctx.catalog.removed(r)) this.idleSince.set(r, now)
        continue
      }
      if (now - since < idleLifetime) continue
      if (this.ctx.catalog.removed(r)) {
        this.rooms.delete(r.key)
        continue
      }
      this.ctx.actions.trim(r)
      if (r.history.length) r.history = []
      r.readingOffset = undefined
      r.steers = undefined
      r.loaded = r.older = false
      r.live = ''
      r.liveKey = undefined
      r.offset = 0
      r.step = -1
      this.idleSince.set(r, now)
    }
  }
  suspendRoom(r: Room) {
    this.client.promptHint.leave(r)
    if (this.client.active === r) this.ctx.connection.cancelStream()
    r.sendingDraft = false
    finishSteer(r, pendingSteer(r), false)
    if (!r.id || r.action === 'message.send' || r.upload) {
      r.outgoingFiles = undefined
      r.outgoing = undefined
    }
    this.readTickets.delete(r)
    if (r.upload) {
      r.upload = undefined
      r.action = ''
      r.receiptKey = 'upload.failed'
    } else if (r.action === 'session.manage') {
      r.action = ''
    } else if (r.action) {
      r.uncertain = true
      r.noteKey = 'note.actionUnconfirmed'
      r.action = ''
    }
    if (r.queue.length) r.paused = true
    ++r.version
    r.historyRequest = undefined
    this.historyRetry.delete(r)
    r.phase = 'unknown'
    r.expiredApprovalTurn = undefined
    r.desktopApprovalTurn = undefined
    r.pending = undefined
    this.ctx.actions.suspendQuestion(r)
    r.lastSync = 0
    r.turn = ''
    r.offset = 0
    r.step = -1
    r.live = ''
    r.liveKey = undefined
  }
  refreshSettings(r: Room, force = true) {
    void this.client.permissions.read(r, force)
    void this.client.modelSettings.read(r, force)
  }
  leaveActive(keepDraft = false, navigating = false) {
    const r = this.client.active
    if (r && (navigating || this.ctx.related.contains(r))) {
      this.readTickets.delete(r)
      r.historyRequest = undefined
    }
    if (!navigating) this.ctx.related.clear()
    this.ctx.connection.cancelStream()
    this.ctx.catalog.startRecovery.clear()
    this.client.modelSettings.clear()
    this.client.permissions.clear()
    this.client.active = undefined
    if (!r) return
    this.client.promptHint.leave(r)
    if (r.phase === 'completed' || r.phase === 'cancelled' || r.phase === 'failed')
      this.idleSince.set(r, Date.now())
    r.expiredApprovalTurn = undefined
    r.desktopApprovalTurn = undefined
    this.ctx.actions.suspendQuestion(r)
    if (r.queue.length) r.paused = true
    // Blank pages are local only. Keep an in-flight request addressable until its reply.
    if (!r.id && !r.action && !keepDraft) {
      this.rooms.delete(r.key)
      this.client.uploads.discard(r)
      r.outgoing = undefined
      r.draft = ''
      r.pick = undefined
      r.startPermission = undefined
      r.version++
      if (r.uncertain) this.ctx.noticeKey = 'note.creationUnconfirmed'
    }
  }
  open(r: Room, fromPush = false, navigation?: 'related' | 'return') {
    if (!this.ctx.catalog.inScope(r)) return
    // A cached link is not a catalog entry, even while it's on the back stack.
    if (!navigation && this.ctx.related.contains(r) && !this.ctx.catalog.thread(r)) return
    if (this.client.active !== r) this.leaveActive(fromPush, !!navigation)
    if (!navigation) r.readingOffset = undefined
    this.idleSince.delete(r)
    this.client.active = r
    if (r.id) r.seen = Date.now()
    this.client.emit()
    if (this.client.online && r.id) {
      if (navigation === 'return' && r.loaded && r.turn && r.phase !== 'pending' &&
          !r.action && !r.uncertain && !r.historyRequest) {
        // Keep previously paged history and the reading position. A changed
        // turn will fetch a new head through the normal incremental read.
        ++r.version
        void this.read(r)
        this.refreshSettings(r)
      } else void this.sync(r, !fromPush && (!navigation || (navigation === 'related' && this.ctx.related.canWakeRelated(r))))
    } else if (this.client.online && (this.ctx.catalog.isCLI(r) ||
      (this.ctx.catalog.capability(r, 'message.start-default') && !supportsStartRecovery(this.ctx.catalog.group(r.agent))))) void this.ctx.catalog.refreshModels(r)
  }
  back() {
    this.leaveActive()
    this.ctx.connection.lastList = 0
    this.client.emit()
  }
  // Only an explicit retry of a missing Desktop transcript can re-open
  // its original window. Background repair and reconnect remain passive.
  resync(r: Room, explicit = false) {
    if (r === this.client.active && r.id && !this.ctx.catalog.inScope(r)) return this.ctx.connection.refresh()
    if (explicit && !r.id && this.ctx.connection.foreground && this.ctx.catalog.isClaudeDesktop(r))
      return this.ctx.catalog.startRecovery.retry(r)
    const retryDesktop = explicit && this.ctx.catalog.isClaudeDesktop(r) && !r.uncertain && isDesktopSyncNote(r.noteKey)
    return this.sync(r, this.ctx.connection.foreground && (this.ctx.catalog.isCLI(r) || retryDesktop))
  }
  async sync(r: Room, wake = false) {
    if (this.client.active !== r || !this.ctx.connection.handle || r.action || !r.id || !this.ctx.catalog.inScope(r)) return
    this.ctx.connection.cancelStream()
    this.historyRetry.delete(r)
    const version = ++r.version
    const queuedTurn = r.queue.length && !r.paused ? r.turn : undefined
    r.phase = 'unknown'
    r.expiredApprovalTurn = undefined
    r.desktopApprovalTurn = undefined
    r.lastSync = Date.now()
    r.pending = undefined
    this.ctx.actions.suspendQuestion(r)
    r.offset = 0
    r.step = -1
    r.turn = ''
    r.live = ''
    r.liveKey = undefined
    this.client.emit()
    await this.history(r, 0, wake)
    if (r.version !== version) return
    await this.read(r, true)
    if (r.version !== version) return
    if (this.ctx.related.contains(r)) {
      await this.ctx.related.afterLoad(r)
      if (r.version !== version || this.client.active !== r) return
    }
    if (queuedTurn !== undefined && queuedTurn !== r.turn) r.paused = true
    if (r.uncertain && r.loaded && r.phase !== 'unknown') {
      r.noteKey = 'note.resynced'
      r.uncertain = false
      if (this.client.online && this.client.active === r) {
        this.ctx.connection.scheduleStream(r)
        this.client.refreshTelemetry(r, true)
      }
    }
    if (this.client.online && this.client.active === r) this.refreshSettings(r)
    this.client.emit()
  }
  async history(r: Room, before = 0, wake = false, repairing = false) {
    if (
      this.client.active !== r ||
      !this.ctx.catalog.group(r.agent)?.capabilities.includes('session.history') ||
      !this.ctx.catalog.inScope(r) ||
      !r.id
    )
      return
    // A head refresh supersedes any older request, including one with the same numeric
    // cursor. Don't consume a backwards cursor twice or while the head is changing.
    if (before && (r.historyRequest || !r.loaded || !r.older || r.history[0]?.step !== before)) return
    const version = r.version
    const request = { before }
    r.historyRequest = request
    const misses = repairing ? this.historyRetry.get(r)?.misses ?? 0 : 0
    const desktopCC = this.ctx.catalog.isClaudeDesktop(r)
    const activate = wake && !before && !repairing && this.ctx.connection.foreground &&
      (this.ctx.catalog.isCLI(r) || (desktopCC && !r.uncertain)) &&
      (this.ctx.related.canWakeRelated(r) || (!this.ctx.related.contains(r) && !this.client.readOnly(r)))
    if (activate && desktopCC && isDesktopSyncNote(r.noteKey)) r.noteKey = undefined
    if (!before && !repairing) this.historyRetry.delete(r)
    this.client.emit()
    const res = await this.ctx.connection.rpc('session.history', {
      session_id: r.id,
      // A smaller head can still fit when an unusually large page could not be encoded.
      limit: repairing && !desktopCC ? (misses > 1 ? 5 : 10) : 20,
      before,
      ...(activate && { wake: true }),
    }, r)
    if (r.historyRequest !== request) return
    r.historyRequest = undefined
    // A late wake receipt belongs only to the visit that requested it.
    if (activate && desktopCC && this.client.active !== r) return
    if (!res || version !== r.version) {
      // A concurrent command can invalidate this result after the desktop moved its cursor.
      if (r.agent === 'codex') {
        r.loaded = false
        this.historyRetry.set(r, { due: Date.now() + 350, misses: 1 })
      }
      this.client.emit()
      return
    }
    if (res.type !== 'session.page' || res.body.session_id !== r.id) {
      if (!before) {
        r.loaded = false
        const delay = desktopCC ? 2200 : [350, 1050, 2450, 5250][Math.min(misses, 3)]
        this.historyRetry.set(r, { due: Date.now() + delay, misses: misses + 1 })
        // A later desktop turn must not drain the queue left by this one.
        if (r.queue.length || r.agent === 'cc') r.paused = true
      }
      if (desktopCC && !r.uncertain) {
        // A live final delta can arrive while another phone occupies history.
        // Keep the neutral hint through passive sync until the page returns.
        const terminal = r.turn && r.turn !== 'idle' && ['completed', 'cancelled', 'failed'].includes(r.phase)
        const refreshing = !before && !wake && r.history.length > 0 && (terminal || r.noteKey === 'note.ccSyncPending')
        const code = activate && res.type === 'session.result' && !res.body.accepted ? res.body.code : undefined
        if (code === 'desktop_offline') r.noteKey = 'note.ccDesktopOffline'
        else if (code === 'desktop_waking') r.noteKey = 'note.ccWaking'
        // Passive misses carry no information about the original wake request.
        else if (r.noteKey !== 'note.ccDesktopOffline' && r.noteKey !== 'note.ccWaking')
          r.noteKey = refreshing ? 'note.ccSyncPending' : 'note.ccHistoryPending'
      } else if (!r.uncertain && (!r.noteKey || r.noteKey === 'note.historyOlderUnavailable')) {
        // A missed read is not evidence that the transcript was lost. Keep
        // existing rows and show the loading indicator for a transient miss.
        if (before) r.noteKey = 'note.historyOlderUnavailable'
        else if (this.ctx.related.historyOnly(r)) r.noteKey = 'note.stateUnavailable'
        else if (misses) r.noteKey = 'note.historyIncomplete'
      }
      this.client.emit()
      return
    }
    const previousHistory = r.history
    const entries = res.body.entries.map(uploadLabels)
    const start = entries[0]?.step
    if (before) {
      if (r.noteKey === 'note.historyOlderUnavailable') r.noteKey = undefined
      r.history = [
        ...entries.filter((e) => e.step < before),
        ...r.history.filter((e) => e.step >= before),
      ]
    } else {
      // Codex numbers visible rows backwards from 1 << 30 on every new walk.
      // Only the current walk's steps can be combined, even if the visible text is unchanged.
      const prior =
        r.agent !== 'codex' && start !== undefined && r.history.some((e) => e.step === start)
          ? r.history.filter((e) => e.step < start)
          : []
      r.history = [...prior, ...entries]
      if (r.outgoing && entries.some((m) => m.role === 'user' && m.text === r.outgoing &&
          (!r.outgoingFiles?.length || !!m.uploadNames?.length))) {
        r.outgoing = undefined
        r.outgoingFiles = undefined
      }
      if (prior.length === 0) r.older = !!res.body.more
      r.loaded = true
      this.historyRetry.delete(r)
      if (!r.uncertain && (!repairing || r.noteKey === 'note.historyIncomplete' ||
          r.noteKey === 'note.historyOlderUnavailable' || isDesktopSyncNote(r.noteKey))) r.noteKey = undefined
    }
    reconcileSteers(r, previousHistory, !!before)
    if (before) r.older = !!res.body.more
    if (r === this.client.active) this.ctx.catalog.remember(r)
    this.client.emit()
  }
  reading(r: Room) {
    return this.readTickets.has(r)
  }
  async read(r: Room, force = false) {
    if (
      r !== this.client.active ||
      this.ctx.related.historyOnly(r) ||
      r.action ||
      !this.ctx.connection.handle ||
      !r.id ||
      !this.ctx.catalog.inScope(r) ||
      !this.ctx.catalog.group(r.agent)?.capabilities.includes('session.read')
    )
      return
    const { version, turn, step, offset } = r
    const follow = !force && this.ctx.connection.canFollow(r)
    const active = this.readTickets.get(r)
    // Only coalesce equivalent follow reads. A forced sync, a new visit
    // or a control acknowledgement must be free to supersede a delayed read.
    if (follow && active?.follow && active.version === version && active.turn === turn &&
        active.step === step && active.offset === offset) return active.done
    this.ctx.connection.cancelStream()
    const ticket: ReadTicket = { version, turn, step, offset, follow }
    this.readTickets.set(r, ticket)
    try {
      ticket.done = this.readFrame(r, force, ticket)
      await ticket.done
    } finally {
      if (this.readTickets.get(r) === ticket) {
        this.readTickets.delete(r)
        if (r.version === version) this.ctx.connection.scheduleStream(r, ticket.quiet)
      }
    }
  }
  private async readFrame(r: Room, force: boolean, ticket: ReadTicket) {
    const { turn, step, offset, version, follow } = ticket
    // Initial sync runs while status is "syncing", before capability() permits writes.
    const includeQuestion = this.ctx.catalog.group(r.agent)?.capabilities.includes('question.answer')
    const includeExpiry = this.ctx.actions.supportsCCContinuation(r, 'approval.expiry')
    const includeContinuationState = this.ctx.actions.supportsCCContinuation(r, 'session.continuation-state')
    const includeDesktopApproval = this.ctx.actions.supportsDesktopPrompt(r)
    const frame = await this.ctx.connection.rpc('session.read', {
      session_id: r.id, turn_id: turn, step, offset, ...(follow && { follow: true }),
    }, r)
    if (
      !frame ||
      this.readTickets.get(r) !== ticket ||
      this.client.active !== r ||
      !this.ctx.catalog.inScope(r) ||
      version !== r.version ||
      turn !== r.turn ||
      offset !== r.offset ||
      step !== r.step
    ) return
    const previous = r.phase
    const telemetry = () => {
      if (this.client.online && this.client.active === r && r.version === version)
        this.client.refreshTelemetry(r, force || turn !== r.turn ||
          (previous !== r.phase && ['completed', 'cancelled', 'failed'].includes(r.phase)))
    }
    r.lastSync = Date.now()
    if (frame.type !== 'message.delta' || frame.body.session_id !== r.id) {
      this.client.promptHint.leave(r)
      r.expiredApprovalTurn = undefined
      r.desktopApprovalTurn = undefined
    }
    if (
      previous === 'waiting' &&
      ((frame.type === 'session.result' && !frame.body.accepted && frame.body.code === 'not_available') ||
        ((frame.type === 'message.delta' || frame.type === 'question.request' || frame.type === 'approval.request') &&
         frame.body.session_id === r.id &&
         (frame.body.turn_id === r.previousTurn || frame.body.turn_id === 'idle')))
    ) {
      if (r.requestedAt !== undefined && Date.now() - r.requestedAt >= submittedGrace) {
        r.uncertain = true
        if (r.queue.length) r.paused = true
        r.noteKey = 'note.submittedWaitSync'
        this.client.emit()
      }
      return
    }
    if (
      frame.type === 'question.request' &&
      includeQuestion &&
      this.ctx.catalog.group(r.agent)?.capabilities.includes('question.answer')
    ) {
      const q = parseQuestion(frame.body, r.id)
      if (q) {
        this.ctx.actions.receiveQuestion(r, q)
        telemetry()
        // A desktop turn can ask its first question before any text delta.
        // Retrieve its user prompt once, without resetting the draft on every poll.
        if (!force && turn !== q.turn_id && r.question?.turn_id === q.turn_id)
          await this.history(r)
        return
      }
    }
    if (frame.type === 'approval.request' && frame.body.session_id === r.id) {
      const req = frame.body
      // One read returns one card. A higher-priority approval can temporarily
      // hide an unanswered question. Only Codex shares an instance ID between
      // those two card types. Restoring still requires the exact question ref.
      const previousQuestion = r.question ?? this.ctx.actions.suspendedQuestions.get(r)
      if (
        previousQuestion &&
        previousQuestion.turn_id === req.turn_id &&
        (r.agent !== 'codex' || previousQuestion.instance_id === req.instance_id)
      ) {
        this.ctx.actions.suspendQuestion(r)
      } else this.ctx.actions.endQuestion(r)
      const key = refKey(r, req)
      reconcileReceipt(r, req.turn_id, key)
      if (r.receiptKey === 'receipt.ccApprovalMissing') {
        r.receiptFor = undefined
        r.receiptKey = undefined
      }
      if (r.queue.length) r.paused = true
      // A lagging reader may still return an approval that another handset claimed.
      if (this.ctx.actions.unavailable(r, key)) r.pending = undefined
      else if (!r.pending || JSON.stringify(r.pending) !== JSON.stringify(req)) r.pending = req
      // An approval can be the first event of a new desktop turn. Never
      // pair its turn ID with the previous reply's text and read cursor.
      if (turn !== req.turn_id) {
        r.live = ''
        r.liveKey = undefined
        r.step = -1
        r.offset = 0
      }
      r.phase = 'pending'
      r.turn = req.turn_id
      this.client.emit()
      telemetry()
      // Desktop can ask for approval before the first text delta. The usual
      // changed-turn history refresh below would never see that transition.
      if (!force && turn !== req.turn_id && r.pending?.turn_id === req.turn_id)
        await this.history(r)
      return
    }
    if (frame.type !== 'message.delta' || frame.body.session_id !== r.id) {
      r.phase = 'unknown'
      if (r.queue.length) r.paused = true
      r.pending = undefined
      this.ctx.actions.suspendQuestion(r)
      // Both reads can miss while the same engine is attaching. Preserve
      // the history hint instead of swapping banners on each polling tick.
      if (!r.uncertain && !isDesktopSyncNote(r.noteKey))
        r.noteKey = this.ctx.catalog.isClaudeDesktop(r) ? 'note.ccSyncPending' : 'note.stateUnavailable'
      this.client.emit()
      return
    }
    const b = frame.body
    if (r.loaded && !r.uncertain && (isDesktopSyncNote(r.noteKey) || r.noteKey === 'note.stateUnavailable')) r.noteKey = undefined
    else if (r.noteKey === 'note.ccDesktopOffline' || r.noteKey === 'note.ccWaking') r.noteKey = 'note.ccHistoryPending'
    const changedTurn = turn !== b.turn_id
    // A reset can replace the entire live answer without changing its length.
    ticket.quiet = follow && !b.text && !changedTurn && step === b.step && offset === b.offset
    const next = b.final ? b.state : 'running'
    // This is a read-only notice about the current turn. Its cause and any
    // options are known only to Desktop; no approval reference is implied.
    const desktopTurn = includeDesktopApproval && b.desktop_approval_pending === true &&
      b.final === false && b.state === 'running' && typeof b.turn_id === 'string' &&
      b.turn_id.trim() !== '' && b.turn_id !== 'idle' && this.ctx.actions.supportsDesktopPrompt(r) ? b.turn_id : undefined
    // Another phone can consume Continue without moving the transcript cursor.
    // Only the negotiated final cancellation for this room closes that turn.
    const closed = this.ctx.actions.closedContinuations.get(r)?.has(b.turn_id)
    const newlyBlocked = !closed && includeContinuationState && b.continuation_blocked === true &&
      b.final === true && b.state === 'cancelled' && typeof b.turn_id === 'string' &&
      b.turn_id.trim() !== '' && b.turn_id !== 'idle' && this.ctx.actions.supportsCCContinuation(r, 'session.continuation-state')
    // A timeout must be reported by the engine for this exact completed
    // turn. Never infer it from a disappearing card or a local timer.
    const expiredTurn = !closed && includeExpiry && this.ctx.actions.supportsCCContinuation(r, 'approval.expiry') &&
      b.approval_expired === true && b.final && next === 'completed' && b.turn_id && b.turn_id !== 'idle'
      ? b.turn_id : undefined
    const changed =
      changedTurn || previous !== next || newlyBlocked || expiredTurn !== r.expiredApprovalTurn ||
        desktopTurn !== r.desktopApprovalTurn ||
        !!b.text || b.reset || !!r.pending || !!r.question || force
    // AGY can start a PostInvocation reply and Codex can publish a new
    // assistant item in the same turn. Reconcile the preceding item with
    // history before switching the live tail to a fresh text cursor.
    // CC can use step as a revision number, not a new transcript entry.
    const replyBoundary = ((r.agent === 'agy' && step >= 0) ||
      (r.agent === 'codex' && b.text && (b.reply_key && r.liveKey ? b.reply_key !== r.liveKey : !b.text.startsWith(r.live)))) &&
      !changedTurn && !b.final && b.reset && previous === 'running' && b.step > step && offset > 0
    if (replyBoundary) {
      await this.history(r)
      if (this.readTickets.get(r) !== ticket || r.version !== version || this.client.active !== r ||
          turn !== r.turn || step !== r.step || offset !== r.offset) return
    }
    if (!changed) {
      const hintChanged = this.client.promptHint.observe(r, b.final && b.state === 'completed' ? b.prompt_suggestion : undefined)
      // A tool can advance without a single character of assistant text.
      r.step = b.step
      r.offset = b.offset
      this.repairHistory(r)
      telemetry()
      if (hintChanged) this.client.emit()
      return
    }
    if (newlyBlocked) this.ctx.actions.closeContinuation(r, b.turn_id)
    reconcileReceipt(r, b.turn_id)
    this.ctx.actions.endQuestion(r, b.turn_id)
    r.expiredApprovalTurn = expiredTurn
    r.desktopApprovalTurn = desktopTurn
    if (expiredTurn || desktopTurn) {
      r.receiptKey = undefined
      r.receiptFor = undefined
      r.paused = true
    } else if (r.pending && r.pending.turn_id === b.turn_id && !this.ctx.actions.approvalBlocked(r, r.pending)) {
      r.receiptFor = { turn: b.turn_id, request: refKey(r, r.pending) }
      r.receiptKey = r.agent === 'cc' ? 'receipt.ccApprovalMissing' : 'receipt.approvalEnded'
    }
    r.pending = undefined
    r.turn = b.turn_id
    r.step = b.step
    r.offset = b.offset
    r.liveKey = b.reply_key
    r.live = (b.reset || changedTurn ? '' : r.live) + b.text
    // Restore an already running chat at its actual cursor. Smooth only new text.
    r.restoredLive = force && previous === 'unknown' && next === 'running' && !r.outgoing && r.live
      ? r.live : undefined
    r.phase = next
    if (
      b.final &&
      (r.receiptKey === 'receipt.steered' || r.receiptKey === 'receipt.stopSubmitted' ||
        r.receiptKey === 'receipt.decisionSubmitted' ||
        r.receiptKey === 'receipt.ccApprovalMissing')
    )
      r.receiptKey = undefined
    if (next === 'cancelled' || next === 'failed' || (b.final && closed)) r.paused = true
    // Only a witnessed completion of the same task can release a queue.
    // After a submitted send, waiting -> running is the expected next turn.
    const completedHere = !force && previous === 'running' && next === 'completed' &&
      !changedTurn && !!turn && turn !== 'idle'
    this.client.promptHint.observe(r, b.final && b.state === 'completed' ? b.prompt_suggestion : undefined)
    if (r.queue.length && ((changedTurn && previous !== 'waiting' && previous !== 'unknown') ||
        (b.final && !completedHere))) r.paused = true
    if (r === this.client.active && !force && (changedTurn || previous !== next) && (b.final || changedTurn)) {
      await this.history(r)
      if (this.readTickets.get(r) !== ticket || r.version !== version || r !== this.client.active) return
    }
    this.repairHistory(r)
    telemetry()
    if (completedHere && !r.paused && r.queue.length && r === this.client.active && r.version === version) {
      if (this.ctx.actions.canPost(r)) await this.ctx.actions.advance(r)
      else r.paused = true
    }
    this.client.emit()
  }
  // Frequent deltas continually move lastSync. A failed head read needs its
  // own retry deadline without restarting the live cursor or waking Desktop.
  repairHistory(r: Room) {
    const retry = this.historyRetry.get(r)
    if (!retry || r.loaded || r.phase === 'unknown' || r.uncertain) return false
    // Don't repeat a wake, reset live text, dismiss cards or advance the queue.
    if (!r.action && !r.historyRequest && Date.now() >= retry.due) void this.history(r, 0, false, true)
    return true
  }
}
