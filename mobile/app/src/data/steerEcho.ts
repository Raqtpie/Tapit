import type { Entry, Queued, Room } from './session.ts'

// Keep provisional messages separate from host history. Its step numbers
// are also pagination cursors, and Codex can renumber them on each read.
export type SteerEcho = {
  entry: Entry
  after: number
  anchor?: { turn: string; step: number; key?: string }
  liveBefore?: string
  pending?: boolean
  item?: Queued
}

export function previewSteer(r: Room, text: string, item?: Queued) {
  const files = item ? item.attachments : r.attachments
  const entry: Entry = { role: 'user', step: -3 - r.version, text, sent_at_ms: Date.now(),
    ...(files?.length && { uploadNames: files.map(f => f.name) }) }
  const echo: SteerEcho = { entry, after: r.history.length, pending: true, item }
  if (r.agent === 'codex' && r.live) echo.anchor = { turn: r.turn, step: r.step, key: r.liveKey }
  if (r.agent === 'cc') {
    const last = r.steps?.at(-1)
    entry.steer = { turn: r.turn, through: last?.turn_id === r.turn ? last.sequence : 0 }
    echo.liveBefore = r.live
  }
  r.steers = [...(r.steers ?? []), echo]
  return echo
}

export function pendingSteer(r?: Room) {
  const echo = r?.steers?.at(-1)
  return echo?.pending ? echo : undefined
}

export function finishSteer(r: Room, echo: SteerEcho | undefined, accepted: boolean) {
  if (!echo || !r.steers?.includes(echo)) return
  r.steers = accepted
    ? r.steers.map(e => e === echo ? { entry: e.entry, after: e.after, anchor: e.anchor, liveBefore: e.liveBefore } : e)
    : r.steers.filter(e => e !== echo)
}

function sameMessage(a: Entry, b: Entry) {
  if (a.role !== b.role || a.text !== b.text) return false
  if (a.sent_at_ms && b.sent_at_ms && a.sent_at_ms !== b.sent_at_ms) return false
  return (a.uploadNames ?? []).join('\0') === (b.uploadNames ?? []).join('\0')
}

// Find the overlap when a fresh page no longer begins at the old cursor.
// The last assistant answer can still be growing during a head refresh.
function trimmedPrefix(old: Entry[], next: Entry[]) {
  if (!old.length || !next.length || old[0] === next[0]) return 0
  for (let start = Math.max(0, old.length - next.length); start < old.length; start++) {
    if (!sameMessage(old[start], next[0])) continue
    let i = start + 1
    while (i < old.length && sameMessage(old[i], next[i - start])) i++
    if (i === old.length || (i === old.length - 1 && old[i].role === 'assistant')) return start
  }
  return old.length
}

// Claude can deliver an in-turn steer without writing a user row. When
// older streamed notes land on the next page, leave them before that echo.
// Never advance past a new prompt or consume a final answer by text alone.
function afterClaudeNotes(rows: Entry[], after: number, echo: SteerEcho) {
  const mark = echo.entry.steer
  if (!mark) return after
  let first = after
  while (first && (rows[first - 1].role === 'assistant' || rows[first - 1].steer?.turn === mark.turn)) first--
  let offset = 0
  for (let i = first; i < rows.length; i++) {
    const row = rows[i]
    if (row.steer?.turn === mark.turn) continue
    if (row.role !== 'assistant') break
    if (row.process?.kind === 'view') {
      const seq = /^cc-(\d+)$/.exec(row.process.after ?? '')
      if (i >= after && (!seq || Number(seq[1]) > mark.through)) break
    } else {
      if (i >= after && !row.intermediate && row.process?.kind !== 'note') break
      if (!row.text || !echo.liveBefore?.startsWith(row.text, offset)) break
      offset += row.text.length
    }
    after = Math.max(after, i + 1)
  }
  return after
}

export function reconcileSteers(r: Room, old: Entry[], older: boolean) {
  // Older hosts do not report tool positions. Retain a local boundary
  // only for the very same CC history row, never by message text alone.
  if (r.agent === 'cc' && old.some(e => e.steer)) {
    const marked = new Map(old.filter(e => e.steer).map(e => [e.step, e]))
    r.history = r.history.map(e => {
      const prior = marked.get(e.step)
      return !e.steer && prior && sameMessage(prior, e) ? { ...e, steer: prior.steer } : e
    })
  }
  if (!r.steers?.length) return
  const next = r.history
  const shift = older ? old.length - next.length : trimmedPrefix(old, next)
  let matchedThrough = 0
  const remain: SteerEcho[] = []
  for (const echo of r.steers) {
    const after = Math.max(matchedThrough, Math.min(next.length, echo.after - shift))
    // Only a new user row may replace a local echo. Identical repeated
    // steers must each consume a different row, even after a reconnect.
    const i = older ? -1 : next.findIndex((e, n) => n >= after && !e.replies?.length &&
      e.role === 'user' && e.text === echo.entry.text && (!echo.entry.uploadNames?.length ||
        !!e.files?.length || e.uploadNames?.join('\0') === echo.entry.uploadNames.join('\0')))
    if (i >= 0) {
      matchedThrough = i + 1
      if (echo.entry.steer && !next[i].steer) next[i] = { ...next[i], steer: echo.entry.steer }
    } else if (echo.pending || !old.length || echo.after >= shift) {
      const anchor = echo.anchor?.key
      const row = anchor ? next.findLastIndex(e => e.role === 'assistant' && e.reply_key === anchor) : -1
      echo.after = Math.max(afterClaudeNotes(next, after, echo), row + 1)
      remain.push(echo)
    }
  }
  r.steers = remain
}

export function withSteers(history: Entry[], steers?: SteerEcho[]) {
  if (!steers?.length) return history
  const rows = history.slice()
  for (let i = steers.length - 1; i >= 0; i--) {
    const { entry, after } = steers[i]
    rows.splice(after, 0, entry)
  }
  return rows
}
