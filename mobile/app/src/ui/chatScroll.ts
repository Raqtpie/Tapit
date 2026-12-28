import type { Entry, Room } from '../data/client.ts'

export const chatPadding = 11
const fadeClearance = 34
export const changesClearance = 44

// The list ends above the composer. Give the footer the rest of that viewport,
// so native scrollToEnd puts a short turn at the top. Once the reply grows
// beyond that space the footer grows with it, without measuring each bubble.
export function turnInsets(viewport: number, anchored: boolean, hasChanges: boolean) {
  const bottomInset = fadeClearance + (hasChanges ? changesClearance : 0)
  return { bottomInset, turnHeight: anchored ? Math.max(0, viewport - bottomInset) : 0 }
}

export type SentTurn = { text: string; turn?: string }

// Local sends first appear in the footer as a preview. Keep that same
// turn there when history catches up, including its already persisted reply.
// A Codex refresh can renumber every step, and old prompts can repeat.
export function transcriptRows(messages: Entry[], outgoing: string | undefined, turn: string, sent?: SentTurn) {
  if (outgoing) {
    const anchor = sent?.text === outgoing && !sent.turn ? sent : { text: outgoing }
    return { rows: messages, tail: [], anchor }
  }
  // A reconnect can briefly report no active turn while retaining history.
  const current = turn === 'idle' ? '' : turn
  if (sent && (!sent.turn || !current || sent.turn === current)) {
    for (let i = messages.length - 1; i >= 0; --i) {
      const entry = messages[i]
      if (entry.role !== 'user') continue
      if (entry.text !== sent.text) break
      const anchor = !sent.turn && current ? { text: sent.text, turn: current } : sent
      return { rows: messages.slice(0, i), tail: messages.slice(i), anchor }
    }
  }
  return { rows: messages, tail: [], anchor: undefined }
}

// Keep the overlay away from the full measured height of approval and recovery controls.
export function showJump(distance: number, actionHeight: number, clearance = chatPadding) {
  return distance > Math.max(110, actionHeight + clearance)
}

type History = Pick<Room, 'id' | 'history' | 'historyRequest' | 'loaded' | 'older' | 'version'>
type PageRequest = { history: Entry[]; before: number; version: number }

// The header keeps its space while an older page is available. Head refreshes
// (before=0) and first loads have their own feedback outside this slot.
export function historyHeader(r: History, online: boolean, failed?: Entry[]) {
  if (!r.id || !r.loaded || !r.older) return
  if (online && r.historyRequest?.before) return 'loading'
  if (online && !r.historyRequest && failed === r.history) return 'retry'
  return 'idle'
}

// Only a real scroll towards the top (including its momentum) or a pull on
// an already clamped list may start a page. Never page on layout or mount.
export class HistoryPages {
  private gesture: 'idle' | 'touch' | 'drag' | 'released' | 'momentum' = 'idle'
  private startX = 0
  private startY = 0
  private used = false
  private pending?: PageRequest
  private failed?: Entry[]

  touch(x: number, y: number, fingers: number) {
    this.gesture = 'touch'
    this.startX = x
    this.startY = y
    this.used = fingers !== 1
  }
  pull(x: number, y: number, fingers: number, offset: number) {
    if (fingers !== 1) this.used = true
    if (this.used || this.gesture !== 'touch' || offset > 1) return false
    const dy = y - this.startY
    return dy >= 16 && dy > Math.abs(x - this.startX)
  }
  drag() {
    if (this.gesture !== 'touch') this.used = false
    this.gesture = 'drag'
    return !this.used
  }
  approaching(previous: number, offset: number, viewport: number) {
    return !this.used && (this.gesture === 'drag' || this.gesture === 'momentum') &&
      viewport > 0 && previous - offset > 0.5 && offset <= Math.min(220, viewport * 0.35)
  }
  release() {
    if (this.gesture === 'drag') this.gesture = 'released'
  }
  momentum() {
    if (this.gesture === 'released') this.gesture = 'momentum'
  }
  stop() {
    this.gesture = 'idle'
  }
  begin(r: History, retry = false) {
    const before = r.history[0]?.step
    if (!r.id || !r.loaded || !r.older || r.historyRequest || !(before > 0)) return
    if (this.pending?.history === r.history || retry !== (this.failed === r.history)) return
    if (!retry && (this.used || this.gesture === 'idle' || this.gesture === 'released')) return
    this.used = true
    this.failed = undefined
    // A fresh Codex walk can reuse exactly the same numeric cursor.
    this.pending = { history: r.history, before, version: r.version }
    return this.pending
  }
  finish(r: History, request: PageRequest) {
    if (this.pending !== request) return
    this.pending = undefined
    // A no-progress page can still rebuild the array. A replaced head,
    // lost connection or superseding read isn't a failure on the new walk.
    if (!r.loaded || !r.older || r.historyRequest || request.version !== r.version) return
    if (r.history[0]?.step !== request.before || r.history.length !== request.history.length) return
    if (r.history !== request.history && r.history.some((entry, i) => entry !== request.history[i])) return
    this.failed = r.history
    return this.failed
  }
  dispose() {
    this.pending = undefined
    this.failed = undefined
  }
}

// Native scroll events also fire for keyboard and layout changes. Only a user drag
// (including its momentum) can opt out of following the newest messages.
export class TranscriptPosition {
  following = true
  distance = 0
  actionHeight = 0
  private actionY = 0
  private turnHeight = 0
  private manual = false

  get jump() {
    // The floating button and the content both move up by changesClearance.
    // Include the blank space after short turns when protecting action cards.
    const height = this.actionHeight > 0 ? Math.max(this.actionHeight, this.turnHeight - this.actionY) : 0
    return !this.following && showJump(this.distance, height, fadeClearance)
  }
  measureActions(height: number, y: number) {
    this.actionHeight = height
    this.actionY = y
  }
  measureTurn(height: number) {
    this.turnHeight = height
  }
  latest() {
    this.manual = false
    this.following = true
    this.distance = 0
  }
  older() {
    this.manual = false
    this.following = false
  }
  beginDrag() {
    this.manual = true
    this.following = false
  }
  beginMomentum() {
    if (this.manual) this.following = false
  }
  settle(distance: number) {
    this.distance = distance
    if (this.manual) this.following = distance < 32
  }
}
