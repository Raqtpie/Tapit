import type { TurnStep } from '../data/telemetry.ts'
import type { Entry, Phase } from '../data/session.ts'
import { completionLabel } from '../data/messageTime.ts'
import { uiLocale } from '../i18n.ts'

type Copy = typeof import('../i18n.ts').t

export type TimelinePhase = Extract<Phase, 'running' | 'completed' | 'failed' | 'cancelled'>

// A command can fail in a successful turn, and an interrupted turn may
// have only successful commands. Use the turn's own outcome for its dot.
export function timelinePhase(phase: Phase, online: boolean, uncertain: boolean, expired: boolean): TimelinePhase | undefined {
  if (uncertain) return
  if (expired) return 'cancelled'
  if (phase === 'running') return online ? phase : undefined
  if (phase === 'completed' || phase === 'cancelled' || phase === 'failed') return phase
}

export function timelineSummary(phase: TimelinePhase | undefined, steps: readonly TurnStep[], t: Copy, reply?: Entry, title?: string) {
  const activity = title ?? timelineTitle(steps, t)
  if (phase === 'completed' && reply) return completionLabel(reply, uiLocale(), phase, activity)
  if (!phase || phase === 'running') return activity
  return [t(`phase.${phase}`), activity].filter(Boolean).join(' · ')
}

// Tool summaries are public, short targets. The operation and its outcome
// come from the protocol enums, never from a raw tool name or argument bag.
const operations = {
  read: ['timeline.read', 'timeline.reading', 'timeline.didRead'],
  write: ['timeline.write', 'timeline.writing', 'timeline.didWrite'],
  edit: ['timeline.edit', 'timeline.editing', 'timeline.didEdit'],
  search: ['timeline.search', 'timeline.searching', 'timeline.didSearch'],
  command: ['timeline.command', 'timeline.runningCommand', 'timeline.didRun'],
  web: ['timeline.web', 'timeline.browsing', 'timeline.didBrowse'],
  agent: ['timeline.agent', 'timeline.runningTask', 'timeline.didRunTask'],
  other: ['timeline.other', 'timeline.executing', 'timeline.didExecute'],
} as const

export function stepDuration(ms: number | undefined, t: Copy) {
  if (ms === undefined || !Number.isSafeInteger(ms) || ms < 0) return ''
  if (ms < 1000) return t('timeline.ms', { value: ms })
  if (ms < 60000) return t('time.compact.seconds', { value: Math.floor(ms / 100) / 10 })
  const minutes = t('time.compact.minutes', { value: Math.floor(ms / 60000) })
  const seconds = Math.floor(ms / 1000) % 60
  return seconds ? minutes + ' ' + t('time.compact.seconds', { value: seconds }) : minutes
}

function readLabel(target: string, t: Copy) {
  const range = /^([^:]+):([1-9]\d*)(?:-([1-9]\d*))?$/.exec(target)
  if (!range) return target
  const [, path, start, end] = range
  return t('timeline.readLines', { path, lines: end ? start + '–' + end : start })
}

function stepLabel(step: TurnStep, target: string, t: Copy) {
  const tool = step.tool && Object.prototype.hasOwnProperty.call(operations, step.tool)
    ? step.tool as keyof typeof operations : 'other'
  const [base, running, completed] = operations[tool]
  const action = t(step.type === 'summary' ? 'timeline.summary' : base)
  if (step.status === 'failed' || step.status === 'cancelled') {
    const status = t(step.status === 'failed' ? 'timeline.failed' : 'timeline.cancelled', { action })
    return target ? status + ' · ' + target : status
  }
  if (step.type === 'summary') return action
  const active = step.status === 'running'
  if (target) return t(active ? running : completed, { target })
  return t(active ? 'timeline.active' : 'timeline.done', { action })
}

export function presentStep(step: TurnStep, t: Copy) {
  const text = step.summary?.trim() ?? ''
  const line = text.search(/[\r\n]/)
  const summary = step.type === 'summary'
  const target = summary ? '' : line < 0 ? text : text.slice(0, line).trim()
  const extra = summary ? text : line < 0 ? '' : text.slice(line).trim()
  // Only the host's public command and excerpt fields can supply code.
  // Preserve indentation and blank lines in the output when present.
  const command = !summary && step.tool === 'command' && step.command?.trim() ? step.command : undefined
  const code = !summary && (step.tool === 'command' || step.tool === 'read')
  const output = code && step.output?.trim() ? step.output : undefined
  return {
    label: stepLabel(step, step.tool === 'read' ? readLabel(target, t) : command || target, t),
    ...(command && { command }),
    detail: output ?? extra,
    ...((command || output) && step.truncated && { truncated: true }),
    duration: stepDuration(step.duration_ms, t),
  }
}

// Snapshots are ordered by sequence. A parallel tool can still be running
// after a later one has finished.
export function activeStep(steps?: readonly TurnStep[]) {
  if (!steps) return
  for (let i = steps.length - 1; i >= 0; i--) {
    if (steps[i].status === 'running') return steps[i]
  }
}

export function timelineTitle(steps: readonly TurnStep[], t: Copy) {
  const latest = activeStep(steps) ?? steps[steps.length - 1]
  if (!latest) return ''
  const { label, detail } = presentStep(latest, t)
  if (latest.type === 'summary' && latest.status === 'completed') return detail.replace(/\s+/g, ' ')
  if (steps.length > 1 && steps.every(s => s.tool === 'command' && s.status === 'completed'))
    return t('timeline.commands', { count: steps.length })
  // Keep a verified edit in the summary while a subsequent tool runs.
  // The live strip already names the current operation.
  if (latest.status === 'running' ||
      (latest.tool === 'command' && !latest.summary && latest.status === 'completed')) {
    for (let i = steps.length - 2; i >= 0; i--) {
      const step = steps[i]
      if (step.sequence < latest.sequence && step.status === 'completed' && step.summary &&
          (step.tool === 'edit' || step.tool === 'write')) {
        return presentStep(step, t).label + ' · ' + label
      }
    }
  }
  return label
}

export function visibleSteps(steps: readonly TurnStep[] | undefined, running: boolean) {
  // Final state may arrive before the last tool snapshot. Don't invent a
  // result or leave a spinner on a stopped, disconnected or finished turn.
  return running ? steps : steps?.filter((step) => step.status !== 'running')
}
