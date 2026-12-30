import { parseSlash } from './slashCommands.ts'
import { pendingSteer } from './steerEcho.ts'
import { subscribeWithSelector } from 'zustand/middleware'
import { createStore } from 'zustand/vanilla'
import { shallow } from 'zustand/vanilla/shallow'
import { previewText } from './session.ts'
import { currentLang } from '../i18n.ts'
import type { Client, Queued, Room } from './client.ts'
import { validAnswer, type Answer, type QuestionForm } from './questions.ts'

// The protocol client owns live rooms and uses their identity to reject old
// replies. Publish small snapshots instead of making React watch a mutable Room.
function route(c: Client) {
  return {
    status: c.status, active: c.active, roomKey: c.active?.key, pushVisit: c.push.visit,
    paired: c.justPaired, mode: c.preferences.mode, language: currentLang(),
  }
}

function transcript(c: Client) {
  const r = c.active
  if (!r) return
  return {
    key: r.key, title: r.title, phase: r.phase, turn: r.turn, action: r.action,
    readOnly: c.readOnly(r), related: c.relatedItem(r), checkingRelated: c.checkingRelated(r),
    currentPlan:r.currentPlan, steps: r.steps, context: r.context, changes: r.changes,
    expiredApprovalTurn: r.expiredApprovalTurn,
    desktopApprovalTurn: r.desktopApprovalTurn,
    offersContinuation: c.offersContinuation(r),
    steers: r.steers, history: r.history, historyRequest: r.historyRequest, loaded: r.loaded, older: r.older,
    taskResult: r.taskResult, outgoingFiles: r.outgoingFiles, attachments: r.attachments, upload: r.upload?.percent,
    cancelling: r.upload?.cancelled, picking: r.picking, uploadError: r.uploadError, sendingDraft: r.sendingDraft,
    live: r.live, liveKey: r.liveKey, outgoing: previewText(r), pending: r.pending, question: r.question,
    receipt: r.receipt, note: r.noteKey, uncertain: r.uncertain, pick: r.pick,
    status: c.status, issue: c.issue, groups: c.groups, host: c.current?.name,
    language: currentLang(), catalogVersion: c.catalogVersion,
    model: c.modelSettings.snapshot(r), modelChanging: c.modelSettings.changing(r),
    worktree: c.worktree.snapshot(r),
    policy: c.permissions.snapshot(r), startPermission: r.startPermission, nextPermission: r.nextPermission, changing: c.permissions.changing(r),
    planExit: c.permissions.planExitConfirmation(r),
    policyNotice: c.permissions.notice(r), queueLength: r.queue.length,
  }
}

function draftView(r?: Room) {
  const steer = pendingSteer(r)
  const sending = r?.sendingDraft || (steer && !steer.item)
  const text = sending || (r && !r.id && r.outgoing) ? '' : r?.draft ?? ''
  const hasText = !!text.trim() || !!r?.attachments?.length && !sending && !r.outgoing
  const query = parseSlash(text)?.query ?? ''
  const asText = r?.commandAsText?.query === query ? r.commandAsText : undefined
  return { text, hasText, asText, slash: asText ? '' : query, held: !!r?.heldDraft && hasText }
}

function formView(r?: Room) {
  const form = r?.question
  return form && { form, index: form.index, answers: form.answers }
}

function queueView(r?: Room) {
  const item = pendingSteer(r)?.item
  return r && { items: item ? r.queue.filter(q => q !== item) : r.queue, paused: r.paused }
}

function workspace(c: Client) {
  return {
    host: c.current, groups: c.groups, desktops: c.desktops, status: c.status,
    language: currentLang(), catalogVersion: c.catalogVersion, trail: c.current?.trail,
    roomKey: c.active?.key, phase: c.active?.phase, action: c.active?.action, seen: c.active?.seen,
    notice: c.notice, issue: c.issue, latency: c.latency, transport: c.transport, deviceAgents: c.deviceAgents, usage: c.usage,
  }
}

function views(c: Client) {
  return {
    route: route(c),
    push: c.push.view,
    manage: c.management.menu,
    preferences: c.preferences,
    workspace: workspace(c),
    transcript: transcript(c),
    draft: draftView(c.active),
    form: formView(c.active),
    queue: queueView(c.active),
  }
}

type Views = ReturnType<typeof views>

// UI commands are scoped to the exact active object. In particular a delayed
// native input event cannot write into the next room or the next question.
function actions(c: Client, update: (patch: Partial<Views>) => void) {
  return {
    finishPairing() {
      c.justPaired = false
      c.emit()
    },
    setDraft(r: Room, text: string) {
      if (!c.canEdit(r) || text === r.draft) return
      c.promptHint.editing(r)
      r.heldDraft = false
      // Continuing the same literal path/sentence is safe. Replacing its
      // first word or starting a new draft requires another explicit choice.
      if (r.commandAsText && (!r.draft || r.commandAsText.query !== parseSlash(text)?.query))
        r.commandAsText = undefined
      r.draft = text
      update({ draft: draftView(r) })
    },
    keepCommandText(r: Room, draft: Views['draft'], version: number) {
      if (!c.canEdit(r) || r.version !== version || c.store.getState().draft !== draft ||
          !draft.slash || r.draft !== draft.text) return false
      r.commandAsText = { query: draft.slash }
      update({ draft: draftView(r) })
      return true
    },
    pauseForEdit(r: Room, item: Queued) {
      if (!c.canEdit(r) || !r.queue.includes(item)) return false
      r.paused = true
      update({ queue: queueView(r) })
      return true
    },
    editQueued(r: Room, item: Queued, value: string, literal?: { item: Queued; value: string; version: number }) {
      if (!c.canEdit(r) || !r.queue.includes(item) || !value.trim()) return false
      if (parseSlash(value) && (!r.paused || literal?.item !== item ||
          literal.version !== r.version || literal.value !== value)) return false
      r.queue = r.queue.map((old) => old === item ? { ...old, text: value.trim() } : old)
      update({ queue: queueView(r) })
      return true
    },
    removeQueued(r: Room, item: Queued) {
      if (!c.canEdit(r) || !r.queue.includes(item)) return
      c.uploads.release(item.attachments)
      r.queue = r.queue.filter((old) => old !== item)
      c.emit()
    },
    answerItem(r: Room, form: QuestionForm, index: number, next: Answer) {
      if (!c.canAnswer(r, form) || index !== form.index || next.id !== form.questions[index]?.id) return
      form.answers = form.answers.map((a, i) => i === index ? next : a)
      update({ form: formView(r) })
    },
    moveQuestion(r: Room, form: QuestionForm, index: number, next: number) {
      if (!c.canAnswer(r, form) || index !== form.index || !form.questions[next]) return
      if (next !== index - 1 &&
          (next !== index + 1 || !validAnswer(form.questions[index], form.answers[index]))) return
      form.index = next
      update({ form: formView(r) })
    },
  }
}

export function createViewStore(c: Client) {
  type State = Views & { actions: ReturnType<typeof actions> }
  return createStore<State>()(subscribeWithSelector((set) => ({
    ...views(c),
    actions: actions(c, set),
  })))
}

export type ViewStore = ReturnType<typeof createViewStore>

// A catalog refresh, a new turn and a keystroke have different subscribers.
// Room mutations during an RPC publish only changed slices. Input actions can
// update the draft or form directly, without even deriving catalog state.
export function publishViews(store: ViewStore, c: Client) {
  const prev = store.getState()
  const next = views(c)
  store.setState({
    route: shallow(prev.route, next.route) ? prev.route : next.route,
    push: shallow(prev.push, next.push) ? prev.push : next.push,
    workspace: shallow(prev.workspace, next.workspace) ? prev.workspace : next.workspace,
    preferences: next.preferences,
    manage: next.manage,
    transcript: shallow(prev.transcript, next.transcript) ? prev.transcript : next.transcript,
    draft: shallow(prev.draft, next.draft) ? prev.draft : next.draft,
    form: shallow(prev.form, next.form) ? prev.form : next.form,
    queue: shallow(prev.queue, next.queue) ? prev.queue : next.queue,
  })
}
