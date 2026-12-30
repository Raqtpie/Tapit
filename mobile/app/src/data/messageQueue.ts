import { finishSteer, previewSteer } from './steerEcho.ts'
import type { Client, ClientRuntime } from './client.ts'
import type { RoomSubmission } from './roomSubmission.ts'
import { type Entry, type Pick, type Queued, type Room, type SuggestedTask, type TaskAction, validPick } from './session.ts'
import { isCommandDraft } from './slashCommands.ts'
import { draftText } from './uploads.ts'
import { utf8Length } from './utf8.ts'

function appendMessage(client: Client, r: Room, paused: boolean) {
  const text = draftText(r)
  if (!text || r.heldDraft || r.picking || isCommandDraft(r)) return false
  if (utf8Length(text) > 16384) {
    r.noteKey = 'note.messageTooLarge'
    client.emit()
    return false
  }
  if (paused || !r.queue.length) r.paused = paused
  r.queue = [...r.queue, { text, pick: r.pick, ...(r.attachments?.length && { attachments: r.attachments }) }]
  r.attachments = undefined
  r.draft = ''
  r.pick = undefined
  client.emit()
  return true
}

function waitingForDecision(c: Client, r: Room) {
  if (!r.id || !r.turn || r.turn === 'idle' || r.uncertain || !c.canEdit(r) || !c.capability(r, 'message.send')) return
  if (c.desktopApprovalPending(r)) return r.turn
  const card = r.pending ?? r.question
  if (r.phase === 'pending' && card?.session_id === r.id && card.turn_id === r.turn) return card
}

// Capture the decision shown on the button. A delayed press can only save
// locally for that visit, even if the desktop finishes before the tap arrives.
export function pendingQueueAction(c: Client, r: Room) {
  const target = waitingForDecision(c, r)
  if (!target || !draftText(r) || r.heldDraft || isCommandDraft(r)) return
  const { version, turn } = r
  const { asText } = c.store.getState().draft
  return () => r.version === version && r.turn === turn && waitingForDecision(c, r) === target &&
    c.store.getState().draft.asText === asText &&
    appendMessage(c, r, true)
}

export class MessageQueue {
  private readonly ctx: ClientRuntime
  private readonly client: Client
  private readonly submission: RoomSubmission

  constructor(ctx: ClientRuntime, submission: RoomSubmission) {
    this.ctx = ctx
    this.client = ctx.client
    this.submission = submission
  }

  canPost(r: Room) {
    return (
      !this.client.permissions.changing(r) &&
      !this.client.modelSettings.changing(r) &&
      !r.action && !r.picking && !r.sendingDraft &&
      !r.uncertain &&
      this.ctx.catalog.capability(r, r.id ? 'message.send' : 'session.start') &&
      !this.ctx.catalog.draftPickUnavailable(r) &&
      !this.client.permissions.invalidStart(r) &&
      !this.ctx.worktree.invalidStart(r) &&
      (!r.id || (r.loaded && ['completed', 'failed', 'cancelled'].includes(r.phase)))
    )
  }
  canEdit(r: Room) {
    return this.client.active === r && !this.client.readOnly(r) && !r.action && !r.sendingDraft && this.ctx.catalog.inScope(r)
  }
  fillDraft(r: Room, text: string) {
    if (!this.canEdit(r) || !text.trim()) return false
    const separator = r.draft && !r.draft.endsWith('\n') ? '\n' : ''
    r.commandAsText = undefined
    r.draft += separator + text
    r.heldDraft = true
    this.client.emit()
    return true
  }
  canSteer(r: Room, item?: Queued) {
    if (!item && (isCommandDraft(r) ||
        ((r.agent === 'cc' || r.agent === 'agy') && r.draft.trimStart().startsWith('/')))) return false
    return !r.action && !r.picking && this.steerTarget(r, item)
  }
  private steerTarget(r: Room, item?: Queued) {
    const files = item ? item.attachments : r.attachments
    return (!!item || !r.heldDraft) && (!item || r.queue.includes(item)) && (!files?.length ||
      this.client.uploads.supported(r) && this.ctx.catalog.capability(r, 'attachment.steer')) &&
      this.client.active === r && this.client.online && !!r.id && !!r.turn && r.turn !== 'idle' &&
      r.phase === 'running' && !r.uncertain && !r.pending && !r.question &&
      !this.client.desktopApprovalPending(r) && !this.client.isCLI(r) &&
      this.ctx.catalog.capability(r, 'message.steer')
  }
  async steer(r: Room, item?: Queued, expectedTurn = r.turn, expectedVersion = r.version) {
    // A delayed tap belongs to the task and visit shown on the button.
    // Reopening the same room can keep both its ID and its queued objects.
    if (r.turn !== expectedTurn || r.version !== expectedVersion ||
        !this.canSteer(r, item)) return false
    const files = item ? item.attachments : r.attachments
    const text = item ? item.text.trim() : draftText(r)
    if (!text) return false
    const command = (r.agent === 'cc' || r.agent === 'agy') && text.startsWith('/')
    if (utf8Length(text) > 16384 || command) {
      r.noteKey = command ? 'note.steerTextOnly' : 'note.messageTooLarge'
      this.client.emit()
      return false
    }
    const session = r.id, turn = r.turn, version = ++r.version
    const draft = r.draft
    const current = () => r.id === session && r.turn === turn && this.steerTarget(r, item) &&
      (item ? item.attachments === files && item.text.trim() === text : r.attachments === files && r.draft === draft)
    r.noteKey = undefined
    r.receiptKey = undefined
    r.receiptFor = undefined
    const echo = previewSteer(r, text, item)
    let ids: string[] | undefined
    if (files?.length) {
      const progress = { percent: 0, cancelled: false }
      r.upload = progress
      r.action = 'attachment.upload'
      r.uploadError = undefined
      this.client.emit()
      ids = await this.client.uploads.transfer(r, files, progress, version, current)
      if (r.version !== version || r.upload !== progress) return false
      r.upload = undefined
      if (!ids || progress.cancelled || !current()) {
        finishSteer(r, echo, false)
        r.action = ''
        if (item) r.paused = true
        if (!current()) r.noteKey = 'note.steerRejected'
        else r.receiptKey = progress.cancelled ? 'upload.canceled' : 'upload.failed'
        this.client.emit()
        return false
      }
    }
    r.action = 'message.steer'
    this.client.emit()
    const reply = await this.ctx.connection.rpc('message.steer', {
      session_id: session, turn_id: turn, text, ...(ids && { attachments: ids }),
    }, r)
    if (!reply || version !== r.version) {
      finishSteer(r, echo, false)
      return false
    }
    r.action = ''
    const accepted = reply.type === 'session.result' && reply.body.accepted === true && reply.body.code === 'submitted'
    finishSteer(r, echo, accepted)
    if (accepted) {
      if (item) r.queue = r.queue.filter(x => x !== item)
      else {
        if (r.attachments === files) r.attachments = undefined
        if (r.draft === draft) {
          r.draft = ''
          r.heldDraft = false
        }
      }
      this.client.uploads.release(files)
      // Steering always uses the active model and permissions. Preserve
      // any settings the user selected for a subsequent turn.
      r.receiptKey = 'receipt.steered'
      r.receiptFor = { turn }
      this.client.haptic()
    } else {
      r.paused = true
      const refused = reply.type === 'session.result' && reply.body.accepted === false &&
        (reply.body.code === 'not_available' || reply.body.code === 'prompt_not_submitted')
      r.noteKey = refused ? 'note.steerRejected' : 'note.steerUnknown'
      if (!refused) r.uncertain = true
    }
    this.client.emit()
    // A successful readback can be the last frame of the running turn.
    // Let it reconcile history and advance the untouched queue normally.
    if (this.client.active === r && !r.uncertain) await this.ctx.state.read(r, !accepted)
    return accepted
  }
  canEnqueue(r: Room) {
    return (
      this.client.active === r &&
      r.phase === 'running' &&
      !this.client.desktopApprovalPending(r) &&
      !!draftText(r) && !isCommandDraft(r) &&
      !r.heldDraft &&
      !r.action &&
      !r.uncertain &&
      this.ctx.catalog.capability(r, 'message.send')
    )
  }
  enqueue(r: Room) {
    if (this.canEnqueue(r)) appendMessage(this.client, r, false)
  }
  private messageOptions(pick?: Pick) {
    if (!pick) return {}
    return { model: pick.model, ...(pick.effort && { effort: pick.effort }),
      ...(pick.fast !== undefined && { fast: pick.fast }) }
  }
  private canSendPick(r: Room, pick: Pick) {
    return this.ctx.catalog.capability(r, 'message.model') && validPick(this.client.availableModels(r), pick) &&
      (pick.fast === undefined || this.client.canFast(r, pick))
  }
  async advance(r: Room) {
    if (this.client.active !== r || !r.queue.length || !this.canPost(r)) return
    const first = r.queue[0]
    const { text, pick } = first
    if (utf8Length(text) > 16384) {
      r.paused = true
      r.noteKey = 'note.messageTooLarge'
      this.client.emit()
      return
    }
    if (pick && !this.canSendPick(r, pick)) {
      r.paused = true
      r.noteKey = 'note.queuedModelUnavailable'
      this.client.emit()
      return
    }
    if (r.nextPermission) {
      const unchanged = () => r.queue[0] === first && (!pick || this.canSendPick(r, pick))
      if (!await this.client.permissions.beforeSend(r, unchanged) || !unchanged() || !this.canPost(r) || this.client.active !== r) {
        r.paused = true
        r.noteKey = 'note.permissionNotApplied'
        this.client.emit()
        return
      }
    }
    r.queue = r.queue.slice(1)
    r.paused = false
    const result = await this.submission.submit(r, 'message.send', { session_id: r.id, text, ...this.messageOptions(pick) }, true, first.attachments)
    if (r.uncertain || result === 'unconfirmed' || result === 'upload_failed' || result === 'turn_busy' || result === 'prompt_not_submitted') {
      r.queue = [first, ...r.queue]
      r.paused = true
    }
    this.client.emit()
  }
  async send(r: Room, suggestion?: {entry: Entry; label: string}) {
    if (!suggestion && isCommandDraft(r)) return
    const text = suggestion ? suggestion.label : draftText(r)
    const origin = suggestion?.entry.progress?.reply_to
    const current = () => !suggestion ? !isCommandDraft(r) && draftText(r) === text :
      r.agent === 'cc' && !!origin && !!r.id && r.phase === 'completed' &&
      !r.outgoing && !r.pending && !r.question && !r.historyRequest &&
      r.history.at(-1) === suggestion.entry && suggestion.entry.role === 'assistant' &&
      suggestion.entry.progress?.reply_to === origin && !!suggestion.entry.progress.replies?.includes(text)
    if (suggestion && !current()) return
    if (this.client.active !== r || !this.canPost(r) || !text || (!r.id && r.outgoing)) return
    if (utf8Length(text) > 16384) {
      r.noteKey = 'note.messageTooLarge'
      this.client.emit()
      return
    }
    const worktree = this.ctx.worktree.snapshot(r)?.selected
    const readiness = !r.id && this.ctx.catalog.startRecovery.pending(r)
    if (readiness) {
      // A fast tap may precede the first project-specific read. Never use
      // an old offer, a changed draft, or a tap from a previous connection.
      const { version, draft, pick, startPermission } = r
      r.outgoingFiles = r.attachments?.map(f => f.name)
      r.receiptKey = undefined
      // Paint the first bubble while the project offer is being refreshed.
      // Nothing has been submitted, so leaving here is safe.
      r.outgoing = text
      this.client.emit()
      try { await readiness } finally {
        if (!r.id && r.version === version) {
          r.outgoing = undefined
          r.outgoingFiles = undefined
        }
      }
      if (this.client.active !== r || r.id || r.version !== version || r.draft !== draft ||
          r.pick !== pick || r.startPermission !== startPermission || !this.canPost(r) ||
          !this.ctx.worktree.matches(r, worktree)) {
        this.client.emit()
        return
      }
    }
    if (r.queue.length) r.paused = true
    const pick = r.pick
    if (pick && (!this.client.firstTurnOptions(r) || !this.canSendPick(r, pick))) {
      r.noteKey = 'note.modelsUpdated'
      this.client.emit()
      return
    }
    if (r.nextPermission) {
      const unchanged = () => current() && r.pick === pick && (!pick || this.canSendPick(r, pick))
      if (!suggestion) {
        r.sendingDraft = true
        r.receiptKey = undefined
        r.outgoingFiles = r.attachments?.map(f => f.name)
        this.client.emit()
      }
      const ready = await this.client.permissions.beforeSend(r, unchanged)
      r.sendingDraft = false
      r.outgoingFiles = undefined
      if (!ready || !unchanged() || !this.canPost(r) || this.client.active !== r) {
        r.noteKey = 'note.permissionNotApplied'
        this.client.emit()
        return
      }
    }
    const options = this.messageOptions(pick)
    await this.submission.submit(r, r.id ? 'message.send' : 'session.start', {
      ...(r.id ? { session_id: r.id } : { agent: r.agent, project: r.project }),
      ...(!r.id && r.startPermission && { permission: r.startPermission }),
      ...(!r.id && worktree && { worktree }),
      text,
      ...(origin && {suggestion:origin}),
      ...options,
    }, false, suggestion ? undefined : r.attachments)
  }

  private readonly attemptedTasks = new WeakMap<Room, Set<string>>()
  canUseTask(r: Room, task: SuggestedTask, choice: TaskAction) {
    return this.client.active === r && r.agent === 'cc' && !!r.id && !r.action && !r.outgoing &&
      !r.question && !r.pending && !r.uncertain && !r.historyRequest && !r.picking && r.loaded &&
      ['completed', 'cancelled', 'failed'].includes(r.phase) &&
      !this.client.permissions.changing(r) && !this.client.modelSettings.changing(r) &&
      this.client.capability(r, 'session.task') && this.client.capability(r, 'agent.route') &&
      !!task.actions?.includes(choice) && !this.attemptedTasks.get(r)?.has(task.id) &&
      r.history.some(e => e.role === 'assistant' && e.progress?.tasks?.includes(task))
  }
  async useTask(r: Room, task: SuggestedTask, choice: TaskAction) {
    if (!this.canUseTask(r, task, choice)) return
    const used = this.attemptedTasks.get(r) ?? new Set<string>()
    used.add(task.id)
    this.attemptedTasks.set(r, used)
    const {id,title,prompt} = task
    r.action = 'session.task'
    r.taskResult = {id, title, prompt, state:'unknown'}
    r.receiptKey = undefined
    r.receiptFor = undefined
    const version = ++r.version
    this.client.emit()
    const reply = await this.ctx.connection.rpc('session.task', {session_id:r.id, id, action:choice}, r)
    if (!reply || r.version !== version) return
    r.action = ''
    const accepted = reply.type === 'session.result' && reply.body.accepted === true && reply.body.code === 'submitted'
    if (accepted) {
      r.taskResult = {id, title, prompt, state:choice}
      if (choice === 'here') {
        r.previousTurn = r.turn
        r.phase = 'waiting'
        r.live = ''
        r.liveKey = undefined
        r.requestedAt = Date.now()
      }
      this.ctx.connection.lastList = 0
    }
    this.client.emit()
    if (this.client.active !== r) return
    // Never turn a missing receipt into another task start or resend the
    // displayed summary. Read back the source room and preserve its draft.
    if (choice === 'here' && accepted) await this.ctx.state.read(r)
    else await this.ctx.state.history(r)
  }
}
