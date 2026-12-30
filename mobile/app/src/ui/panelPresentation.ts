import type { PanelItem, PanelKind } from '../data/panel.ts'
import type { Entry, TurnProgress } from '../data/session.ts'
import { deliveredName, type FileRef } from '../data/replyFiles.ts'
import { type CopyKey, t } from '../i18n.ts'

// Codex rechecks direct input after opening a dormant side chat. The
// listing grants navigation only. The composer still requires can_send.
export function chatAccessLabel(agent: string, item: PanelItem) {
  if (!item.can_open) return 'timeline.brief'
  if (item.can_send || (agent === 'codex' && item.kind === 'side')) return
  return 'panel.readOnly'
}

export const sections = {
  overview: ['goal', 'artifact', 'task'],
  chats: ['parent', 'side', 'child', 'agent', 'fork'],
  code: ['worktree', 'branch', 'pr'],
  sources: ['source', 'skill', 'terminal', 'environment'],
} as const satisfies Record<string, readonly PanelKind[]>
type Section = keyof typeof sections
export function panelSections(groups: ReadonlyMap<PanelKind, PanelItem[]>, hasChanges: boolean) {
  return (Object.keys(sections) as Section[]).filter(key =>
    key === 'overview' || (key === 'code' && hasChanges) || sections[key].some(kind => groups.has(kind)))
}

const names = {
  parent: 'panel.parent', side: 'panel.side', child: 'panel.child', fork: 'panel.fork', agent: 'panel.agent',
  worktree: 'panel.worktree', branch: 'panel.branch', pr: 'panel.pr', source: 'panel.sources',
  artifact: 'panel.artifact', task: 'panel.task', goal: 'panel.goal', environment: 'panel.environment',
  skill: 'panel.skill', terminal: 'panel.terminal',
} as const
export function groupTitle(kind: PanelKind, agent: string) {
  return t(kind === 'side' && agent === 'agy' ? 'panel.questions' : names[kind])
}

const statusNames = new Map<string, CopyKey>([
  ['active', 'phase.running'], ['running', 'phase.running'], ['in_progress', 'phase.running'],
  ['waiting', 'phase.waiting'], ['pending', 'phase.pending'], ['idle', 'panel.idle'],
  ['complete', 'phase.completed'], ['completed', 'phase.completed'], ['failed', 'phase.failed'],
  ['killed', 'status.stopped'], ['cancelled', 'status.stopped'], ['stopped', 'status.stopped'],
  ['attached', 'panel.attached'], ['detached', 'panel.detached'], ['current', 'panel.current'],
  ['blocked', 'panel.blocked'], ['paused', 'panel.paused'], ['notloaded', 'panel.unloaded'],
  ['open', 'panel.open'], ['merged', 'panel.merged'], ['closed', 'panel.closed'], ['draft', 'panel.draft'],
  ['unknown', 'panel.unknown'], ['mentioned', 'panel.mentioned'], ['read', 'panel.read'],
  ['event', 'panel.event'], ['merged-event', 'panel.mergeEvent'],
])
export function statusName(status?: string) {
  if (!status) return t('panel.unknown')
  const key = statusNames.get(status.toLowerCase())
  return key ? t(key) : status
}
export const running = (item: PanelItem) => ['running', 'active', 'in_progress'].includes(item.status ?? '')
export function statusCounts(items: PanelItem[]) {
  const counts = new Map<string, number>()
  for (const item of items) {
    const status = statusName(item.status)
    counts.set(status, (counts.get(status) ?? 0) + 1)
  }
  return [...counts]
}

// The host may index the same attached fork twice. Prefer its explicit side
// relation. Neither a matching title nor a raw row ID proves a shared target.
export function panelGroups(items: PanelItem[], plan?: TurnProgress['plan']) {
  const rows = new Map<PanelKind, PanelItem[]>()
  const sides = new Set(items.filter(x => x.kind === 'side' && x.session_id).map(x => x.session_id))
  for (const item of items) {
    // A live plan can also arrive in the host's panel. A background task
    // with a different status or description remains an independent row.
    if (item.kind === 'task' && !item.detail && plan?.some(step =>
      step.text === item.title && step.state === item.status)) continue
    if (item.kind === 'fork' && item.session_id && sides.has(item.session_id)) continue
    const group = rows.get(item.kind)
    if (group) group.push(item)
    else rows.set(item.kind, [item])
  }
  return rows
}

export function filterItems(items: PanelItem[], query: string, status?: string) {
  const find = query.trim().toLowerCase()
  return items.filter(row =>
    (!status || statusName(row.status) === status) &&
    (!find || [row.title, row.detail, row.url, row.branch, row.status, statusName(row.status)]
      .some(value => value?.toLowerCase().includes(find))))
}

// Preserve the exact registered reference. A file path in prose, user upload,
// tool preview or attachment with the same filename is not a delivery.
export function deliveries(history: Entry[]) {
  const outputs: { name: string; ref: FileRef }[] = []
  const seen = new Set<string>()
  for (let i = history.length - 1; i >= 0; i--) {
    const e = history[i]
    if (e.role !== 'assistant' || (e.process && e.process.kind !== 'answer') || !e.files) continue
    for (const ref of e.files) {
      const name = deliveredName(ref)
      if (name && !seen.has(ref.id)) {
        seen.add(ref.id)
        outputs.push({ name, ref })
      }
    }
  }
  return outputs
}
