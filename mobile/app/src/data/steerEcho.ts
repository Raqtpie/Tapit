import type { Entry, Queued, Room } from './session.ts'

// Keep provisional messages separate from host history. Its step numbers
// are also pagination cursors, and Codex can renumber them on each read.
export type SteerEcho = { entry: Entry; after: number; anchor?: { turn: string; step: number; key?: string }; pending?: boolean; item?: Queued }

export function previewSteer(r: Room, text: string, item?: Queued) {
  const files = item ? item.attachments : r.attachments
  const entry: Entry = { role: 'user', step: -3 - r.version, text, sent_at_ms: Date.now(),
    ...(files?.length && { uploadNames: files.map(f => f.name) }) }
  const echo: SteerEcho = { entry, after: r.history.length, pending: true, item }
  if (r.agent === 'codex' && r.live) echo.anchor = { turn: r.turn, step: r.step, key: r.liveKey }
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
    ? r.steers.map(e => e === echo ? { entry: e.entry, after: e.after, anchor: e.anchor } : e)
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

export function reconcileSteers(r: Room, old: Entry[], older: boolean) {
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
    if (i >= 0) matchedThrough = i + 1
    else if (echo.pending || !old.length || echo.after >= shift) {
      const anchor = echo.anchor?.key
      const row = anchor ? next.findLastIndex(e => e.role === 'assistant' && e.reply_key === anchor) : -1
      echo.after = Math.max(after, row + 1)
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
