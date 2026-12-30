import type { Entry, Phase, Room } from '../data/session.ts'
import type { TurnStep } from '../data/telemetry.ts'
import type { FileRef } from '../data/replyFiles.ts'
import { withSteers, type SteerEcho } from '../data/steerEcho.ts'

type TurnSource = Pick<Room, 'agent' | 'turn' | 'steps' | 'history' | 'steers'>
type BeforeSteer = { steps?: TurnStep[]; text?: string }

// CC streams one cumulative text buffer for the entire turn. A tool-only
// turn can have no text cursor at all. Split on the tool sequence observed
// at submission, then use the host's boundary when history catches up.
export function turnSections(r: TurnSource) {
  const steps = r.steps?.length && r.steps[0].turn_id === r.turn ? r.steps : undefined
  const before = new Map<Entry, BeforeSteer>()
  let prefix = '', first: Entry | undefined, cursor = 0
  if (r.agent === 'cc' && r.turn && (r.steers?.length || r.history.some(e => e.steer?.turn === r.turn))) {
    const rows = withSteers(r.history, r.steers)
    const echoes = new Map(r.steers?.map(e => [e.entry, e.liveBefore]))
    let saved = ''
    const startOfTurn = rows.findLastIndex(e => e.role === 'user' && !e.steer && !e.replies?.length)
    for (let i = startOfTurn + 1; i < rows.length; i++) {
      const row = rows[i]
      if (row.role === 'assistant') {
        if (row.process?.kind !== 'view') saved += row.text
        continue
      }
      const mark = row.steer
      if (!mark || mark.turn !== r.turn) {
        saved = ''
        continue
      }
      first ??= row
      const start = cursor
      while (steps && cursor < steps.length && steps[cursor].sequence <= mark.through) cursor++
      const live = echoes.get(row)
      // History may already include some or all of the text seen before
      // the steer. Only materialize the unseen remainder of an exact prefix.
      const text = live && live.length > saved.length && live.startsWith(saved) ? live.slice(saved.length) : undefined
      if (text) saved += text
      prefix = saved
      before.set(row, { steps: cursor > start ? steps?.slice(start, cursor) : undefined, text })
    }
  }
  const remaining = cursor === 0 ? steps : steps?.slice(cursor)
  return { before, first, prefix, steps: remaining?.length ? remaining : undefined }
}

// A final snapshot can replace the cumulative stream with only the answer.
// Never trim a fresh reply just because it starts with the same words.
export function liveAfterSteer(r: Pick<Room, 'live' | 'phase'>, prefix: string) {
  return r.phase === 'running' && prefix && r.live.startsWith(prefix) ? r.live.slice(prefix.length) : r.live
}

// Pending sends still have the old turn ID. An old snapshot can only be
// attached to its previous reply, never to the newly painted footer.
export function timelinePlacement(r: Pick<Room, 'phase' | 'outgoing' | 'pending' | 'question' | 'live'>,
  last: Entry | undefined, hasTail: boolean, liveText: boolean, posting: boolean, live = r.live) {
  const waiting = r.phase === 'waiting'
  const previous = posting || waiting
  const answer = !hasTail && (!r.outgoing || previous) && !liveText && !r.pending && !r.question &&
    last?.role === 'assistant' && (!waiting || !!r.outgoing) &&
    (r.phase !== 'running' || (!!live && last.text.startsWith(live))) ? last : undefined
  return { answer, showTail: !previous && !answer }
}

// Codex's live cursor still points at the previous note after a steer has
// appeared in history. Match that exact item even across intervening rows.
// A new item with identical text must still appear.
export function livePlacement(r: Pick<Room, 'history' | 'live' | 'liveKey' | 'agent' | 'phase'>) {
  const rows = r.history
  const last = rows.at(-1)
  if (!r.live) return { partial: false, newText: false }
  if (r.liveKey) {
    const saved = rows.findLast(e => e.role === 'assistant' && e.reply_key === r.liveKey)
    if (!saved) return { partial: false, newText: true }
    const growing = r.live.length > saved.text.length && r.live.startsWith(saved.text)
    return { partial: growing && last === saved, newText: growing && last === saved,
      replace: growing && last !== saved ? saved : undefined }
  }
  const previous = last?.process?.kind === 'view' ? rows.findLast(e => e.process?.kind !== 'view') : last
  if (r.agent === 'codex' && r.phase === 'running' && previous?.role === 'user') {
    const note = rows.findLast(e => e.role === 'assistant' && e.process?.kind !== 'view')
    if (note?.intermediate && note.text === r.live) return { partial: false, newText: false }
  }
  const partial = last?.role === 'assistant' && !!last.text && r.live.length > last.text.length && r.live.startsWith(last.text)
  return { partial, newText: partial || previous?.role !== 'assistant' || !previous.text.startsWith(r.live) }
}

export function followsLive(echo: SteerEcho, r: Pick<Room, 'agent' | 'turn' | 'step' | 'liveKey'>) {
  if (echo.entry.steer) return false
  if (r.agent !== 'codex') return true
  const a = echo.anchor
  return !!a && a.turn === r.turn && (a.key ? a.key === r.liveKey : a.step === r.step)
}

// Keep the original entries and cursor intact. A partial answer, question,
// steer, separate deliverable or unclassified message ends a candidate run.
export function projectActivity(rows: Entry[], phase: Phase, live: boolean) {
  const messages: Entry[] = []
  const groups = new Map<Entry, Entry[]>()
  let pending: Entry[] = []
  const flush = () => {
    // A question or interruption can leave a run outside a final timeline.
    // Keep consecutive views in one gallery even there. The first original
    // entry stays in the list, so neither step keys nor paging cursors change.
    for (let i = 0; i < pending.length;) {
      const first = pending[i]
      messages.push(first)
      const start = i++
      if (first.process?.kind !== 'view') continue
      while (pending[i]?.process?.kind === 'view') i++
      if (i > start + 1) groups.set(first, pending.slice(start, i))
    }
    pending = []
  }
  for (let i = 0; i < rows.length; i++) {
    const row = rows[i]
    const marker = row.process
    if (row.role === 'user' && row.steer && pending.length) {
      groups.set(row, pending)
      pending = []
    }
    if (pending.length && marker?.turn !== pending[0].process?.turn) flush()
    if (row.role === 'assistant' && !row.progress && !row.replies?.length &&
        (marker?.kind === 'view' || (marker?.kind === 'note' && !row.files?.length))) {
      pending.push(row)
      continue
    }
    const next = rows[i + 1]
    const final = marker?.kind === 'answer' && !row.intermediate && row.role === 'assistant' &&
      (next ? next.role === 'user' && !next.steer && next.step >= 0 && !next.replies?.length : phase === 'completed' && !live)
    if (pending.length && final) {
      groups.set(row, pending)
      pending = []
    } else flush()
    messages.push(row)
  }
  // Live entries use the same timeline, expanded by default. A failure or
  // interrupted response without a stable final must not hide its last text.
  if (phase !== 'running' && !(live && phase === 'completed')) flush()
  return { messages, groups, tail: pending }
}

// Tool snapshots can arrive while the history tail is still empty. Use the
// live turn until its first note or image arrives, keeping the same toggle.
export function timelineIdentity(
  { roomKey, currentTurn, entries }: { roomKey?: string; currentTurn?: string; entries?: readonly Entry[] },
  reply?: Entry,
  firstStep?: TurnStep,
) {
  const turn = entries?.[0]?.process?.turn ?? reply?.process?.turn ?? currentTurn ?? reply?.step ?? firstStep?.turn_id
  return JSON.stringify([roomKey, turn])
}

export type ViewFile = { original: FileRef; preview?: FileRef }
export type ActivityRow =
  | { type: 'note'; entry: Entry }
  | { type: 'images'; files: ViewFile[]; count: number }
  | { type: 'step'; step: TurnStep }
  | { type: 'summary'; step: TurnStep; count: number; actions: Map<string, number> }

export function viewFiles(e: Entry): ViewFile[] {
  const out: ViewFile[] = []
  if (e.process?.kind !== 'view') return out
  e.files?.forEach((original, i) => {
    if (!original.id || !/^tapit-view:\/\/\/view-\d+\.(png|jpg|webp|gif)$/.test(original.uri)) return
    const thumb = e.process?.previews?.[i]
    const preview = thumb?.id && /^tapit-thumb:\/\/\/preview-\d+\.jpg$/.test(thumb.uri) ? thumb : undefined
    out.push({ original, preview })
  })
  return out
}

// Merge only adjacent successful rows with no details. Distinct actions,
// errors, interruptions, running steps and detailed commands stay separate.
export function activityRows(steps: readonly TurnStep[], entries: readonly Entry[] = []) {
  const rows: ActivityRow[] = []
  const positions = new Map(steps.map((s, i) => [s.step_id, i]))
  let cursor = 0
  // Desktop can interleave screenshot capture commands with image views.
  // Keep their gallery together until the next note or unsuccessful step.
  let gallery: Extract<ActivityRow, {type: 'images'}> | undefined
  function finishGallery() {
    if (gallery) rows.push(gallery)
    gallery = undefined
  }
  function append(step: TurnStep) {
    if (step.status !== 'completed') finishGallery()
    if (step.type === 'tool' && step.status === 'completed' && !step.command?.trim() && !step.output?.trim() &&
        !step.summary?.includes('\n') && (step.tool === 'command' || !step.summary?.trim())) {
      const prior = rows.at(-1)
      const group = prior?.type === 'summary' && prior.step.tool === step.tool ? prior
        : { type: 'summary' as const, step, count: 0, actions: new Map<string, number>() }
      if (group !== prior) rows.push(group)
      group.count++
      const action = step.summary?.trim() ?? ''
      group.actions.set(action, (group.actions.get(action) ?? 0) + 1)
    } else rows.push({ type: 'step', step })
  }
  for (const e of entries) {
    const marker = e.process
    const view = marker?.kind === 'view'
    // AGY step IDs are native indices, even when a planner has no tool row.
    const index = positions.get(marker?.after ?? '')
    if (marker?.after === 's' + e.step) {
      while (cursor < steps.length && steps[cursor].sequence <= e.step) append(steps[cursor++])
    }
    if (index !== undefined && index >= cursor) {
      while (cursor < index) append(steps[cursor++])
      const current = steps[cursor++]
      // The gallery replaces the corresponding generic tool, never errors
      // or the command details behind an image-producing tool.
      if (!view || current.status !== 'completed' || current.command || current.output) append(current)
    }
    if (!view) {
      finishGallery()
      rows.push({ type: 'note', entry: e })
      continue
    }
    gallery ??= { type: 'images', files: [], count: 0 }
    gallery.files.push(...viewFiles(e))
    gallery.count += marker.viewed ?? 0
  }
  finishGallery()
  while (cursor < steps.length) append(steps[cursor++])
  return rows
}
