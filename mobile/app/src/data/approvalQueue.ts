import { directoryAt, permitsApproval, isLiveApproval, ref, type Approval, type ApprovalChoice } from './approval.ts'
import type { Client, ClientRuntime } from './client.ts'
import { MessageQueue } from './messageQueue.ts'
import { answerBody, questionForm, questionKey, type QuestionForm, type QuestionRequest } from './questions.ts'
import { RoomSubmission } from './roomSubmission.ts'
import { type Entry, type Queued, type Room, type SuggestedTask, type TaskAction, refKey, reconcileReceipt } from './session.ts'
import { prepareStops } from './stopBatch.ts'

export { pendingQueueAction } from './messageQueue.ts'

export class ApprovalQueue {
  private readonly ctx: ClientRuntime
  private readonly client: Client
  private readonly messages: MessageQueue
  private readonly submission: RoomSubmission
  suspendedQuestions = new WeakMap<Room, QuestionForm>()

  constructor(ctx: ClientRuntime) {
    this.ctx = ctx
    this.client = ctx.client
    this.submission = new RoomSubmission(ctx)
    this.messages = new MessageQueue(ctx, this.submission)
  }

  canPost(r: Room) { return this.messages.canPost(r) }
  canEdit(r: Room) { return this.messages.canEdit(r) }
  fillDraft(r: Room, text: string) { return this.messages.fillDraft(r, text) }
  canSteer(r: Room, item?: Queued) { return this.messages.canSteer(r, item) }
  steer(r: Room, item?: Queued, expectedTurn = r.turn, expectedVersion = r.version) {
    return this.messages.steer(r, item, expectedTurn, expectedVersion)
  }
  canEnqueue(r: Room) { return this.messages.canEnqueue(r) }
  enqueue(r: Room) { return this.messages.enqueue(r) }
  advance(r: Room) { return this.messages.advance(r) }
  send(r: Room, suggestion?: { entry: Entry; label: string }) { return this.messages.send(r, suggestion) }
  canUseTask(r: Room, task: SuggestedTask, choice: TaskAction) { return this.messages.canUseTask(r, task, choice) }
  useTask(r: Room, task: SuggestedTask, choice: TaskAction) { return this.messages.useTask(r, task, choice) }

  trim(r: Room) {
    this.submission.blocked.trim(r)
    this.submission.closedQuestions.trim(r)
  }
  suspendQuestion(r: Room) {
    const form = r.question
    if (form && !this.submission.closedQuestions.get(r, form.key)) this.suspendedQuestions.set(r, form)
    r.question = undefined
  }
  questionSince(r: Room) {
    if (r.pending) return
    return (r.question ?? this.suspendedQuestions.get(r))?.receivedAt
  }
  endQuestion(r: Room, turn?: string) {
    const form = r.question ?? this.suspendedQuestions.get(r)
    this.suspendedQuestions.delete(r)
    r.question = undefined
    if (!form || this.submission.closedQuestions.get(r, form.key)) return
    this.submission.closedQuestions.set(r, form.key, form.turn_id, 'ended')
    if (form.turn_id === turn) {
      r.receiptFor = { turn, request: form.key }
      r.receiptKey = 'receipt.questionEnded'
    }
  }
  receiveQuestion(r: Room, q: QuestionRequest) {
    const key = questionKey(r.key, q)
    const closed = this.submission.closedQuestions.get(r, key)
    const prior = r.question ?? this.suspendedQuestions.get(r)
    // A lagging snapshot must not replace a newer live request or restore an answered one.
    if (closed && (
      r.pending ||
      (prior && prior.key !== key) ||
      (r.receiptFor?.request && r.receiptFor.request !== key) ||
      (r.turn && (r.turn !== q.turn_id || r.phase !== 'pending'))
    )) return
    if (prior && prior.key !== key) this.endQuestion(r)
    reconcileReceipt(r, q.turn_id, key)
    r.pending = undefined
    if (r.queue.length) r.paused = true
    if (r.turn !== q.turn_id) {
      r.live = ''
      r.liveKey = undefined
      r.step = -1
      r.offset = 0
    }
    r.phase = 'pending'
    r.turn = q.turn_id
    if (closed) {
      r.question = undefined
      if (r.receiptFor?.request !== key) r.receiptFor = { turn: q.turn_id, request: key }
      r.receiptKey = ({
        submitted: 'receipt.questionSubmitted',
        attempted: 'receipt.questionUnknown',
        unavailable: 'receipt.questionUnavailable',
        ended: 'receipt.questionEnded',
      } as const)[closed]
    } else {
      const form = questionForm(r.key, q, prior, r.agent)
      // Keep the current controls stable during normal polls. Give restored forms
      // a fresh object so a tap queued before disconnect cannot submit them.
      r.question = form === prior && !r.question ? { ...form, answers: [...form.answers] } : form
    }
    this.suspendedQuestions.delete(r)
    this.client.emit()
  }

  canStopFromList(r: Room) {
    return !this.client.active && !!r.id && !r.uncertain && !r.pending && !r.question &&
      r.phase === 'running' && !r.action && this.ctx.catalog.capability(r,'session.stop.preview') &&
      this.ctx.catalog.capability(r,'session.stop')
  }
  async prepareStops(rows: Room[]) {
    const start = this.ctx.connection.generation, host = this.client.current
    const current = () => !!host && this.client.online && !this.client.active && host === this.client.current && start === this.ctx.connection.generation
    return prepareStops(rows, {
      current,
      eligible: r => this.ctx.state.rooms.get(r.key) === r && this.canStopFromList(r),
      preview: async r => {
        const reply = await this.ctx.connection.rpc('session.stop.preview', {session_id:r.id}, r)
        if (reply?.type === 'session.stop.target' && reply.body.session_id === r.id)
          return reply.body.turn_id
      },
      stop: async (r, turn) => {
        const reply = await this.ctx.connection.rpc('session.stop', {session_id:r.id,turn_id:turn,from_list:true}, r)
        if (reply?.type !== 'session.result') return 'unknown'
        if (reply.body.accepted && reply.body.code === 'submitted') return 'submitted'
        return reply.body.code === 'stop_unavailable' ? 'skipped' : 'unknown'
      },
    })
  }
  canStopRelated(r: Room) {
    return this.client.active === r && this.ctx.catalog.capability(r, 'session.stop.all') &&
      this.ctx.catalog.capability(r, 'session.stop') && !!r.turn && r.turn !== 'idle' && !r.uncertain &&
      (r.phase === 'running' || (r.agent === 'codex' && ['completed', 'cancelled'].includes(r.phase)))
  }
  async stop(r: Room, all = false) {
    if (
      this.client.active !== r ||
      !this.ctx.catalog.capability(r, 'session.stop') ||
      !r.turn ||
      r.turn === 'idle' ||
      r.uncertain ||
      (!all && r.phase !== 'running') ||
      (all && !this.canStopRelated(r))
    )
      return
    r.paused = true
    await this.submission.submit(r, 'session.stop', {
      session_id: r.id,
      turn_id: r.turn,
      ...(all ? { all: true } : {}),
    })
  }

  supportsCCContinuation(r: Room, feature: 'approval.expiry' | 'session.continuation-state') {
    const caps = this.ctx.catalog.group(r.agent)?.capabilities
    return r.agent === 'cc' && !!caps?.includes(feature) && caps.includes('session.continue')
  }
  supportsDesktopPrompt(r: Room) {
    return r.agent === 'cc' && !this.ctx.catalog.isCLI(r) && !!this.ctx.catalog.group('cc')?.capabilities.includes('approval.desktop-prompt')
  }
  desktopApprovalPending(r: Room) {
    return this.client.active === r && this.client.online && r.phase === 'running' && !r.pending && !r.question &&
      !!r.turn && r.desktopApprovalTurn === r.turn && this.ctx.catalog.inScope(r) && this.supportsDesktopPrompt(r)
  }
  approvalExpired(r: Room) {
    return this.client.active === r && r.phase === 'completed' && !!r.turn && r.turn !== 'idle' &&
      r.expiredApprovalTurn === r.turn && this.supportsCCContinuation(r, 'approval.expiry') &&
      this.ctx.catalog.capability(r, 'session.continue')
  }
  get closedContinuations() { return this.submission.closedContinuations }
  closeContinuation(r: Room, turn: string) { this.submission.closeContinuation(r, turn) }
  offersContinuation(r: Room) {
    return this.client.active === r && !!r.turn && r.turn !== 'idle' && !r.pending && !r.question &&
      !this.closedContinuations.get(r)?.has(r.turn) && this.ctx.catalog.capability(r, 'session.continue') &&
      (r.phase === 'cancelled' || this.approvalExpired(r))
  }
  async resume(r: Room, turn = r.turn) {
    if (
      r.turn !== turn || !this.offersContinuation(r) ||
      r.action ||
      this.client.permissions.changing(r) ||
      this.client.modelSettings.changing(r) ||
      r.uncertain
    )
      return
    // The first call may reach the computer even if its reply never arrives.
    this.closeContinuation(r, turn)
    await this.submission.submit(r, 'session.continue', { session_id: r.id, turn_id: turn })
  }

  approvalBlocked(r: Room, q: Approval) {
    return this.submission.blocked.get(r, refKey(r, q)) !== undefined
  }
  unavailable(r: Room, key: string) {
    return this.submission.blocked.get(r, key) === 'unavailable'
  }
  canDecide(r: Room, q: Approval, choice: ApprovalChoice = 'once') {
    return (
      this.client.active === r &&
      r.pending === q &&
      r.phase === 'pending' && r.id === q.session_id && r.turn === q.turn_id &&
      this.ctx.catalog.capability(r, 'approval.decision') &&
      !r.action &&
      !r.uncertain &&
      !this.approvalBlocked(r, q) &&
      isLiveApproval(q) &&
      permitsApproval(q, r.agent, this.ctx.catalog.group(r.agent)?.capabilities ?? [], choice)
    )
  }
  canOfferDirectory(r: Room, q: Approval) {
    return this.canDecide(r, q, 'directory_session')
  }
  canOfferSession(r: Room, q: Approval) {
    return this.canDecide(r, q, 'session')
  }
  canOfferPersistent(r: Room, q: Approval) {
    return this.canDecide(r, q, 'persistent')
  }
  directoryAt(r: Room, q: Approval, levels: number) {
    if (!this.canOfferDirectory(r, q)) return
    return directoryAt(q, r.agent, this.ctx.catalog.group(r.agent)?.capabilities ?? [], levels)
  }
  async decide(r: Room, q: Approval, choice: ApprovalChoice, levels = 0) {
    if (!choice || !this.canDecide(r, q, choice)) return
    if (levels !== 0 && (choice !== 'directory_session' || !this.directoryAt(r, q, levels))) return
    this.client.haptic()
    this.submission.blocked.set(r, refKey(r, q), q.turn_id, 'attempted')
    if (choice === 'deny') this.closeContinuation(r, q.turn_id)
    await this.submission.submit(r, 'approval.decision', { ...ref(q), choice, ...(levels ? { directory_levels: levels } : {}) })
  }

  canAnswer(r: Room, form: QuestionForm) {
    return (
      this.client.active === r &&
      r.question === form &&
      r.phase === 'pending' &&
      !r.pending &&
      form.session_id === r.id &&
      form.turn_id === r.turn &&
      form.key === questionKey(r.key, form) &&
      !r.action &&
      !r.uncertain &&
      !this.client.permissions.changing(r) &&
      this.ctx.catalog.capability(r, 'question.answer') &&
      !this.submission.closedQuestions.get(r, form.key)
    )
  }
  async answer(r: Room, form: QuestionForm) {
    if (!this.canAnswer(r, form)) return
    const body = answerBody(form)
    if (!body) return
    this.submission.closedQuestions.set(r, form.key, form.turn_id, 'attempted')
    this.client.haptic()
    await this.submission.submit(r, 'question.answer', body)
  }
}
