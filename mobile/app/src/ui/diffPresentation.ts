import type { Room } from '../data/client.ts'
import type { ChangedFile, ChangePage, ChangeScope, SessionContext } from '../data/telemetry.ts'

type Source = Pick<Room, 'id' | 'turn' | 'changes'>

function current(r: Source, scope: ChangeScope) {
  const page = r.changes?.[scope]
  if (!page || page.session_id !== r.id || page.scope !== scope) return
  if (scope === 'turn' && (!r.turn || page.turn_id !== r.turn)) return
  return page
}

export function changeBranch(r: Source) {
  return current(r, 'branch')?.branch || current(r, 'workspace')?.branch || current(r, 'turn')?.branch
}

export function changePages(r: Source) {
  const nonempty = (scope: ChangeScope) => {
    const page = current(r, scope)
    return page?.files.length ? page : undefined
  }
  const turn = nonempty('turn'), branch = nonempty('branch'), workspace = nonempty('workspace')
  return {
    turn, branch, workspace,
    pill: turn ?? branch ?? workspace,
    overview: branch ?? workspace ?? turn,
  }
}

export function hasChanges(r: Source) {
  return !!changePages(r).pill
}

export function fileCount(page: ChangePage) {
  // A cursor says there is more. It does not say how many files remain.
  return String(page.files.length) + (page.next ? '+' : '')
}

function counter(value: number | undefined): value is number {
  return value !== undefined && Number.isSafeInteger(value) && value >= 0
}

export function changeTotals(page: ChangePage): Pick<ChangedFile, 'add' | 'del'> {
  if (page.next || !page.files.length) return {}
  const total = (field: 'add' | 'del') => {
    let n = 0
    for (const file of page.files) {
      const value = file[field]
      if (!counter(value)) return
      n += value
    }
    return counter(n) ? n : undefined
  }
  return { add: total('add'), del: total('del') }
}

function tokens(n: number) {
  if (n >= 1_000_000) return (n / 1_000_000).toFixed(1) + 'M'
  if (n >= 1_000) return Math.round(n / 1_000) + 'K'
  return String(n)
}

export function contextUsage(context?: SessionContext) {
  if (!context || !counter(context.used_tokens)) return
  const { used_tokens: used, limit_tokens: limit } = context
  if (!counter(limit) || !limit) return { used: tokens(used) }
  return {
    used: tokens(used),
    limit: tokens(limit),
    percent: Math.min(100, Math.round((used / limit) * 100)),
  }
}

export type DiffLine =
  | { type: 'add' | 'del' | 'context'; text: string; number?: number }
  | { type: 'gap'; count: number }

const hunk = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/

// Only the unified hunk headers provide line numbers. In a zero-length range
// the offset is the line before the insertion, not the next line to consume.
export function diffLines(diff: string): DiffLine[] {
  if (!diff) return []
  const lines = diff.split(/\r?\n/)
  if (lines.at(-1) === '') lines.pop()
  const start = lines.findIndex(line => hunk.test(line))
  if (start < 0) return lines.map(text => ({ type: 'context', text }))
  const rows: DiffLine[] = []
  let old = 0, next = 0, oldEnd = 0, nextEnd = 0
  for (let i = start; i < lines.length; i++) {
    const line = lines[i]
    const match = hunk.exec(line)
    if (match) {
      const oldCount = Number(match[2] ?? 1), nextCount = Number(match[4] ?? 1)
      const a = Number(match[1]) + (oldCount === 0 ? 1 : 0)
      const b = Number(match[3]) + (nextCount === 0 ? 1 : 0)
      const gap = a - old
      if (i > start && old === oldEnd && next === nextEnd && gap > 0 &&
          gap === b - next && counter(gap)) {
        rows.push({ type: 'gap', count: gap })
      }
      old = a
      next = b
      oldEnd = old + oldCount
      nextEnd = next + nextCount
      continue
    }
    const before = old > 0 && old < oldEnd && counter(oldEnd)
    const after = next > 0 && next < nextEnd && counter(nextEnd)
    if (line[0] === '-' && before) {
      rows.push({ type: 'del', number: old++, text: line.slice(1) })
    } else if (line[0] === '+' && after) {
      rows.push({ type: 'add', number: next++, text: line.slice(1) })
    } else if (line[0] === ' ' && before && after) {
      old++
      rows.push({ type: 'context', number: next++, text: line.slice(1) })
    } else {
      // Preserve marker lines (e.g. a missing final newline) verbatim.
      rows.push({ type: 'context', text: line })
    }
  }
  return rows
}

export type DiffItem =
  | { type: 'header'; file: ChangedFile; expanded: boolean }
  | { type: 'truncated' }
  | DiffLine

// One virtualized list for the entire sheet. The exact file path, not its
// basename or its position on a particular page, identifies a section.
export function diffItems(files: ChangedFile[], collapsed?: Set<string>) {
  const items: DiffItem[] = []
  const headers: number[] = []
  for (const file of files) {
    headers.push(items.length)
    const expanded = !!file.diff && !collapsed?.has(file.path)
    items.push({ type: 'header', file, expanded })
    if (expanded && file.diff) {
      for (const row of diffLines(file.diff)) items.push(row)
    }
    if (file.truncated && (expanded || !file.diff)) items.push({ type: 'truncated' })
  }
  return { items, headers }
}
