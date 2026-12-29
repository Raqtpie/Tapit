import type { ClientRuntime } from './client.ts'
import type { Reply, Room, TurnProgress } from './session.ts'
import { utf8Length } from './utf8.ts'

export type TurnStep = {
  session_id: string
  turn_id: string
  step_id: string
  sequence: number
  type: 'tool' | 'summary'
  tool?: string
  summary?: string
  command?: string
  output?: string
  truncated?: boolean
  status: 'running' | 'completed' | 'cancelled' | 'failed'
  duration_ms?: number
}

export type SessionContext = { used_tokens: number; limit_tokens?: number }
export type ChangeScope = 'turn' | 'branch' | 'workspace'
export type ChangedFile = {
  path: string
  kind: string
  diff?: string
  truncated?: boolean
  add?: number
  del?: number
}
export type ChangePage = {
  session_id: string
  scope: ChangeScope
  turn_id?: string
  branch?: string
  files: ChangedFile[]
  next?: string
}

const tools = ['read', 'write', 'edit', 'search', 'command', 'web', 'agent', 'other']
// The Go adapter applies the display policy before transport. Here validate
// wire shapes and UTF-8 budgets. Reject controls and direction overrides
// instead of changing the meaning of a command or a file name.
const controls = /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f\p{Cf}\p{Cs}\u2028\u2029\ufffd]|\r(?!\n)/u
const displayable = (text: string, max: number) =>
  typeof text === 'string' && text.length <= max && !!text.trim() && !controls.test(text) && utf8Length(text) <= max
const label = (s: string, max = 256 << 10) =>
  typeof s === 'string' && !!s && s.trim() === s && !controls.test(s) &&
  !/[\t\r\n\u2028\u2029]/u.test(s) && utf8Length(s) <= max
const relative = (s: string, max: number) =>
  label(s, max) && !/[\\:]/u.test(s) && s.split('/').every(p => !!p && p !== '.' && p !== '..')
const count = (n: number) => Number.isSafeInteger(n) && n >= 0
const optionalCount = (n?: number) => n === undefined || count(n)

function readTarget(summary: string) {
  const range = /:(\d+)(?:-(\d+))?$/u.exec(summary)
  const path = range ? summary.slice(0, range.index) : summary
  if (range) {
    const start = Number(range[1]), end = Number(range[2] ?? range[1])
    if (start < 1 || end < start || end > 0xffffffff) return
  }
  return !path.startsWith('~/') && relative(path, 480)
}

function copyDetails(row: TurnStep, raw: TurnStep, remaining: number) {
  if (row.type !== 'tool' || (row.tool !== 'command' && row.tool !== 'read')) return 0
  const { command, output, truncated } = raw
  if (command === undefined && output === undefined) return 0
  if (truncated !== undefined && typeof truncated !== 'boolean') return 0
  if (raw.summary !== undefined && !row.summary) return 0
  if (row.tool === 'read') {
    if (command !== undefined || !row.summary) return 0
  } else if (command !== undefined && !displayable(command, 1024)) return 0
  const safeOutput = output !== undefined && displayable(output, 4096)
  if (!command && !safeOutput) return 0
  const fields = {
    ...(command && { command }), ...(safeOutput && { output }),
    ...(truncated && (output === undefined || safeOutput) && { truncated: true }),
  }
  // Match protocol.TurnStep.DetailBytes, including the leading comma,
  // field names and Go's default JSON escapes for <, > and &.
  const json = JSON.stringify(fields)
  const bytes = utf8Length(json) - 1 + 5 * (json.match(/[<>&]/gu)?.length ?? 0)
  if (bytes > remaining) return 0
  Object.assign(row, fields)
  return bytes
}

// Only project the display fields. Never put an unfiltered bridge object,
// tool input, raw host event or model trace into a Room or the view store.
function stepsFor(r: Room, reply?: Reply): TurnStep[] | undefined {
  if (reply?.type !== 'session.steps') return
  const { session_id, turn_id, steps } = reply.body
  if (session_id !== r.id || turn_id !== r.turn || !Array.isArray(steps) || steps.length > 96) return
  const result: TurnStep[] = []
  const ids = new Set<string>()
  let previous = 0
  for (const item of steps) {
    if (!item || item.session_id !== session_id || item.turn_id !== turn_id) return
    const { step_id, sequence, type, tool, status, duration_ms } = item
    let { summary } = item
    if (!label(step_id) || ids.has(step_id) || !count(sequence) || sequence <= previous ||
        !['running', 'completed', 'cancelled', 'failed'].includes(status) || !optionalCount(duration_ms)) return
    if (summary !== undefined && (!displayable(summary, 480) || (tool === 'read' && !readTarget(summary)))) {
      if (type !== 'tool' || (item.command === undefined && item.output === undefined)) return
      summary = undefined
    }
    if (type === 'tool') {
      if (!tool || !tools.includes(tool)) return
    } else if (type !== 'summary' || tool !== undefined || !summary?.trim()) return
    ids.add(step_id)
    previous = sequence
    result.push({
      session_id, turn_id, step_id, sequence, type, status,
      ...(tool && { tool }), ...(summary && { summary }), ...(duration_ms !== undefined && { duration_ms }),
    })
  }
  // Spend the page budget on the newest observations first. Preserve the
  // order and status of every step even if its optional details are absent.
  let remaining = 24576
  const prior = r.steps
  const previousSteps = new Map(prior?.map(s => [s.step_id, s]))
  for (let i = result.length - 1; i >= 0; i--) {
    const row = result[i]
    if (remaining) remaining -= copyDetails(row, steps[i], remaining)
    const old = previousSteps.get(row.step_id)
    if (old && sameStep(old, row)) result[i] = old
  }
  return prior?.length === result.length && result.every((row, i) => row === prior[i]) ? prior : result
}

function planFor(plan: TurnProgress['plan']) {
  if (!Array.isArray(plan) || !plan.length || plan.length > 24) return
  const items: NonNullable<TurnProgress['plan']> = []
  for (const item of plan) {
    if (!item || !displayable(item.text, 720) || !['pending', 'in_progress', 'completed'].includes(item.state)) return
    items.push({ text: item.text, state: item.state })
  }
  return items
}

function sameStep(s: TurnStep, t: TurnStep) {
  return s.session_id === t.session_id && s.turn_id === t.turn_id && s.step_id === t.step_id &&
    s.sequence === t.sequence && s.type === t.type && s.tool === t.tool &&
    s.summary === t.summary && s.status === t.status && s.duration_ms === t.duration_ms &&
    s.command === t.command && s.output === t.output && s.truncated === t.truncated
}

function contextFor(r: Room, reply?: Reply): SessionContext | undefined {
  if (reply?.type !== 'session.context' || reply.body.session_id !== r.id) return
  const { used_tokens, limit_tokens } = reply.body
  if (!count(used_tokens) || !optionalCount(limit_tokens) || limit_tokens === 0) return
  return { used_tokens, ...(limit_tokens !== undefined && { limit_tokens }) }
}

function pageFor(r: Room, requested: ChangeScope, reply?: Reply, prior?: ChangePage): ChangePage | undefined {
  if (reply?.type !== 'session.changes') return
  const { session_id, scope, turn_id, branch, files, next } = reply.body
  if (session_id !== r.id || turn_id !== (requested === 'turn' ? r.turn : undefined) ||
      (scope !== requested && !(requested === 'branch' && scope === 'workspace' && !prior)) ||
      (branch !== undefined && !relative(branch, 256)) || (prior && prior.branch !== branch) ||
      !Array.isArray(files) || (next !== undefined && (!label(next) || !files.length))) return
  const paths = new Set(prior?.files.map(f => f.path))
  const rows: ChangedFile[] = []
  for (const f of files) {
    if (!f) return
    const { path, kind, add, del, truncated, diff } = f
    if (!relative(path, 1024) || paths.has(path) || !['add', 'update', 'delete', 'rename'].includes(kind) ||
        !optionalCount(add) || !optionalCount(del) || (truncated !== undefined && typeof truncated !== 'boolean') ||
        (diff === undefined ? truncated : typeof diff !== 'string' || controls.test(diff))) return
    paths.add(path)
    rows.push({
      path, kind, ...(add !== undefined && { add }), ...(del !== undefined && { del }),
      ...(diff !== undefined && { diff }), ...(truncated && { truncated }),
    })
  }
  return {
    session_id, scope, ...(turn_id && { turn_id }), ...(branch && { branch }),
    files: prior ? [...prior.files, ...rows] : rows, ...(next && { next }),
  }
}

type Poll = 'steps' | 'context' | 'turn' | 'branch'
type Walk = {
  head?: ChangePage
  cursors: Set<string>
  request?: { scope: ChangeScope; cursor?: string; done: Promise<void> }
}
type Visit = {
  room: Room
  key: string
  project: string
  generation: number
  version: number
  turn: string
  terminal: boolean
  steps: boolean
  context: boolean
  changes: boolean
  busy: boolean
  textLength: number
  offset: number
  quietAfter: number
  processStep?: string
  processDue?: number
  last?: Poll
  due: Partial<Record<Poll, number>>
  turnFiles: Walk
  projectFiles: Walk
}

const terminal = (r: Room) => ['completed', 'cancelled', 'failed'].includes(r.phase)
const quietPeriod = 1200
const walk = (old?: Walk): Walk => ({ head: old?.head, cursors: new Set(old?.cursors) })

function sameHead(a: ChangePage | undefined, b: ChangePage) {
  return a?.scope === b.scope && a.next === b.next && a.branch === b.branch && a.files.length === b.files.length &&
    a.files.every((f, i) => {
      const g = b.files[i]
      return f.path === g.path && f.kind === g.kind && f.add === g.add && f.del === g.del &&
        f.truncated === g.truncated && f.diff === g.diff
    })
}

function applyPage(v: Visit, w: Walk, scope: ChangeScope, prior: ChangePage | undefined, reply?: Reply) {
  const r = v.room
  const page = pageFor(r, scope, reply, prior)
  if (prior) {
    if (!page) {
      // The host rejects a cursor if the working tree changed. Re-check
      // the head on the next quiet tick, never retry the cursor in a loop.
      if (reply?.type === 'session.result') v.due[scope === 'turn' ? 'turn' : 'branch'] = 0
      return false
    }
    if (page.next && (page.next === prior.next || w.cursors.has(page.next))) return false
  } else {
    // A workdiff cursor identifies an entire snapshot. An unchanged head
    // must not scroll a reader back to page one.
    if (!page && (!w.head || reply?.type !== 'session.result')) return false
    if (page && sameHead(w.head, page)) return false
    w.head = page
    w.cursors.clear()
  }
  if (page?.next) w.cursors.add(page.next)
  const changes = { ...r.changes }
  if (scope === 'turn') delete changes.turn
  else {
    // A branch request may return a workspace snapshot. Only keep the
    // scope actually observed, even if the branch was known previously.
    delete changes.branch
    delete changes.workspace
  }
  if (page) changes[page.scope] = page
  r.changes = Object.keys(changes).length ? changes : undefined
  return true
}

// Cache only the open room. Taking a new snapshot of the same visit must
// never revive an older cursor or attach a previous turn to the composer.
export class Telemetry {
  private readonly ctx: ClientRuntime
  private visit?: Visit
  constructor(ctx: ClientRuntime) {
    this.ctx = ctx
  }

  private visible(r: Room) {
    const { client, connection, catalog } = this.ctx
    return client.active === r && client.online && connection.foreground && !!r.id && !client.readOnly(r) &&
      r.phase !== 'unknown' && r.phase !== 'waiting' && !r.uncertain &&
      !!catalog.group(r.agent)?.available && catalog.inScope(r)
  }

  // Run before publishing even on non-telemetry events. An accepted send
  // leaves the previous turn ID in place while waiting for the new one.
  reconcile() {
    const v = this.visit
    if (!v) return
    const r = v.room
    if (!this.visible(r) || this.ctx.connection.generation !== v.generation ||
        r.key !== v.key || r.project !== v.project || r.turn !== v.turn) {
      this.visit = undefined
      r.currentPlan = undefined
      r.steps = r.context = r.changes = undefined
      return
    }
    this.visit = this.observe(r, v)
  }

  private observe(r: Room, v?: Visit): Visit | undefined {
    const caps = this.ctx.catalog.group(r.agent)!.capabilities
    const steps = caps.includes('session.step')
    const context = caps.includes('session.context')
    const changes = caps.includes('session.changes')
    if (v && r.version === v.version && terminal(r) === v.terminal && steps === v.steps &&
        context === v.context && changes === v.changes) return v
    if (!steps) r.steps = r.currentPlan = undefined
    if (!context) r.context = undefined
    if (!changes) r.changes = undefined
    if (!steps && !context && !changes) return
    // Changing commands or reaching the end of a turn invalidates requests,
    // while keeping the same turn's last public snapshot and cursor chain.
    return {
      room: r, key: r.key, project: r.project, generation: this.ctx.connection.generation,
      version: r.version, turn: r.turn,
      steps, context, changes, terminal: terminal(r), busy: false, due: {},
      textLength: r.live.length, offset: r.offset, quietAfter: Date.now() + quietPeriod,
      turnFiles: walk(changes ? v?.turnFiles : undefined), projectFiles: walk(changes ? v?.projectFiles : undefined),
    }
  }

  private current(r: Room) {
    this.reconcile()
    if (r.action || this.ctx.client.active !== r) return
    if (!this.visit && this.visible(r)) this.visit = this.observe(r)
    return this.visit
  }

  refresh(r: Room, force: boolean) {
    const v = this.current(r)
    if (!v) return
    // Keep track of output even if the preceding step RPC hasn't returned.
    // Do not copy any conversation text into the telemetry scheduler.
    if (v.textLength !== r.live.length || v.offset !== r.offset) {
      v.textLength = r.live.length
      v.offset = r.offset
      v.quietAfter = Date.now() + quietPeriod
    }
    if (v.busy) return
    void this.poll(v, force)
  }

  // The bridge is serial. Never enqueue a batch in front of session.read.
  // Regular stream ticks spend at most one RPC on an ancillary snapshot.
  private async poll(v: Visit, force: boolean) {
    const r = v.room
    const hasTurn = !!v.turn && v.turn !== 'idle'
    const jobs: [Poll, boolean, number][] = [
      ['steps', v.steps && hasTurn, v.terminal ? 15000 : 500],
      ['context', v.context, 5000],
      ['turn', v.changes && hasTurn, 6000],
      ['branch', v.changes, 10000],
    ]
    // On a slow link every read can be more than one step interval apart.
    // Alternate with a due background job once the text stream has paused.
    if (!force && v.last === 'steps' && r.phase === 'running' && Date.now() >= v.quietAfter)
      jobs.push(jobs.shift()!)
    v.busy = true
    try {
      for (const [job, enabled, delay] of jobs) {
        if (!enabled || (!force && Date.now() < (v.due[job] ?? 0))) continue
        if (this.current(r) !== v) return
        // Git can spend seconds reading the working tree. Wait for a pause
        // even on the first running snapshot. Explicit paging is independent.
        if (job !== 'steps' && r.phase === 'running' && Date.now() < v.quietAfter) return
        if (job === 'turn' || job === 'branch') {
          if (!(job === 'turn' ? v.turnFiles : v.projectFiles).request)
            await this.loadChanges(r, job, false)
        } else {
          const reply = await this.ctx.connection.rpc('session.' + job + '.read', {
            session_id: r.id, ...(job === 'steps' && { turn_id: v.turn }),
          }, r)
          if (this.current(r) !== v) return
          if (job === 'steps') {
            const next = stepsFor(r, reply)
            const plan = (r.agent === 'cc' || r.agent === 'codex') && r.phase === 'running' && next && reply?.type === 'session.steps'
              ? planFor(reply.body.plan) : undefined
            const active = plan?.length ? {turn:r.turn,items:plan} : undefined
            if (next !== r.steps || JSON.stringify(active) !== JSON.stringify(r.currentPlan)) {
              r.currentPlan = active
              r.steps = next
              this.ctx.client.emit()
            }
            // Images live in history, not in the telemetry frame. Refresh once
            // per burst of possible image results, without replacing a page
            // walk, competing with a send, or polling unchanged tool rows.
            const event = next?.findLast(s => s.status === 'completed' &&
              (s.tool === 'read' || s.tool === 'web' || s.tool === 'other'))
            if (event && r.phase === 'running' && this.current(r) === v && r.loaded &&
                !r.historyRequest && !r.action && !r.pending && !r.question && !r.outgoing &&
                r.history.length <= 20 && event.step_id !== v.processStep && Date.now() >= (v.processDue ?? 0) &&
                this.ctx.catalog.group(r.agent)?.capabilities.includes('session.process')) {
              v.processStep = event.step_id
              v.processDue = Date.now() + 4000
              void this.ctx.client.history(r)
            }
          } else {
            const next = contextFor(r, reply)
            if (next?.used_tokens !== r.context?.used_tokens || next?.limit_tokens !== r.context?.limit_tokens) {
              r.context = next
              this.ctx.client.emit()
            }
          }
        }
        v.due[job] = Date.now() + delay
        v.last = job
        if (r.phase === 'running') return
      }
    } finally {
      v.busy = false
    }
  }

  async loadChanges(r: Room, scope: ChangeScope, more: boolean): Promise<void> {
    const v = this.current(r)
    if (!v?.changes || !['turn', 'branch', 'workspace'].includes(scope) ||
        (scope === 'turn' && (!v.turn || v.turn === 'idle'))) return
    const w = scope === 'turn' ? v.turnFiles : v.projectFiles
    const prior = more ? r.changes?.[scope] : undefined
    const cursor = prior?.next
    if (more && !cursor) return
    const pending = w.request
    if (pending) {
      if (more && !pending.cursor) {
        // The user tapped More during an automatic head check. Continue
        // only if the same page survived that check.
        await pending.done
        if (this.current(r) === v && r.changes?.[scope] === prior) return this.loadChanges(r, scope, true)
        return
      }
      if (more || pending.scope === scope && pending.cursor === cursor) return pending.done
    }
    const response = this.ctx.connection.rpc('session.changes.read', {
      session_id: r.id, scope, ...(scope === 'turn' && { turn_id: v.turn }), ...(cursor && { cursor }),
    }, r)
    const request = {
      scope, cursor,
      done: response.then(reply => {
        if (w.request !== request || this.current(r) !== v || (prior && r.changes?.[scope] !== prior)) return
        if (applyPage(v, w, scope, prior, reply)) this.ctx.client.emit()
      }).finally(() => {
        if (w.request === request) w.request = undefined
      }),
    }
    w.request = request
    return request.done
  }
}
