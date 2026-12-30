import type { ClientRuntime, Room } from './client.ts'
import { GENERAL } from './projects.ts'
import { utf8Length } from './utf8.ts'
import { t } from '../i18n.ts'
import type { PanelItem } from './panel.ts'
import { roomKey } from './session.ts'

export type HostCommand = Readonly<{
  id: string
  name: string
  description?: string
  source: string
  args?: boolean
}>
type Target = { session_id: string; project: string }
export type CommandList = Target & { items: HostCommand[]; incomplete?: boolean }
export type CommandResult = Target & { id: string; text?: string; started?: boolean; side_session_id?: string }

export const isBtw = (item: HostCommand) => item.source === 'builtin' && item.name === 'btw'

// Normalize only the lookup key. A path, the user's spelling and the exact
// whitespace in the composer must survive dismissal, cancellation or failure.
export function parseSlash(text: string) {
  const value = text.trimStart()
  if (!value.startsWith('/') && !value.startsWith('／')) return
  const end = value.search(/\s/u)
  const word = end < 0 ? value.slice(1) : value.slice(1, end)
  return { query: '/' + word.toLowerCase(), args: end < 0 ? '' : value.slice(end).trim() }
}

export function isCommandDraft(r: Room) {
  const query = parseSlash(r.draft)?.query
  return !!query && query !== r.commandAsText?.query
}

export function matchesCommand(cmd: HostCommand, query: string, args: string, agent?: string) {
  const name = '/' + cmd.name.toLowerCase()
  const side = agent === 'codex' && isBtw(cmd)
  // Never discard arguments or attach them to a different prefix match.
  if (args) return !!cmd.args && (name === query || (side && query === '/side'))
  if (name.startsWith(query) || (side && '/side'.startsWith(query))) return true
  // A leaf-name search can find a qualified skill. Selection completes its
  // full spelling before accepting arguments, even when two plugins match.
  return cmd.source === 'plugin' && name.includes(':') && ('/' + name.split(':').at(-1)).startsWith(query)
}

const unsafe = /[\x00-\x08\x0b\x0c\x0e-\x1f\x7f-\x9f\u202a-\u202e\u2066-\u2069\p{Cs}]/u
function field(s: unknown, max: number): s is string {
  return typeof s === 'string' && s.length > 0 && s.length <= max && s.trim() === s &&
    !unsafe.test(s) && !/[\t\r\n\u2028\u2029]/u.test(s) && utf8Length(s) <= max
}

function sameTarget(a: Target, b: Target) {
  return a.session_id === b.session_id && a.project === b.project
}

function validList(list: CommandList, target: Target) {
  if (!list || !sameTarget(list, target) || !Array.isArray(list.items) || list.items.length > 192 ||
      (list.incomplete !== undefined && typeof list.incomplete !== 'boolean')) return false
  const ids = new Set<string>()
  for (const cmd of list.items) {
    if (!cmd || !field(cmd.id, 256) || ids.has(cmd.id) ||
        !field(cmd.name, 128) || /[\s/／\\]/u.test(cmd.name) ||
        (cmd.args !== undefined && typeof cmd.args !== 'boolean') ||
        (cmd.description !== undefined && (typeof cmd.description !== 'string' ||
          unsafe.test(cmd.description) || utf8Length(cmd.description) > 512)) || !field(cmd.source, 80)) return false
    ids.add(cmd.id)
  }
  return true
}

export function validCommandArgs(args: string) {
  return args.length <= 4096 && utf8Length(args) <= 4096 && !unsafe.test(args)
}

type Visit = {
  room: Room
  key: string
  target: Target
  turn: string
  running: boolean
  side: boolean
  agent: string
  policy?: string
  version: number
  epoch: number
}
export type CommandReview = Readonly<{
  command: HostCommand
  args: string
  draft: { text: string }
}>
export type CommandOutcome =
  | { state: 'stale' | 'failed' | 'unknown' }
  | { state: 'done'; text?: string; started: boolean }

// Keep discovery and confirmation tied to the exact authorized room and
// connection. Names are display/search keys. Only the returned ID is sent.
export class SlashCommands {
  private readonly ctx: ClientRuntime
  private visit?: Visit
  private list?: CommandList
  private review?: CommandReview
  private readonly results = new WeakMap<Room, {
    key: string; agent: string; target: Target; outcome: CommandOutcome
  }>()

  constructor(ctx: ClientRuntime) { this.ctx = ctx }

  // A synchronous result has no chat bubble. Keep it until explicitly
  // dismissed, even when its original composer unmounted during the RPC.
  outcome(r: Room) {
    const saved = this.results.get(r)
    if (saved && this.ctx.client.active === r && r.action !== 'session.command' &&
        r.key === saved.key && r.agent === saved.agent && r.id === saved.target.session_id &&
        (r.project || GENERAL) === saved.target.project && this.ctx.catalog.inScope(r))
      return saved.outcome
  }

  dismiss(r: Room, expected: CommandOutcome) {
    if (expected !== this.outcome(r)) return
    this.results.delete(r)
    this.ctx.client.emit()
  }

  // When Claude Desktop has not exported a native /btw, offer only
  // explicitly linked chats. Never submit the argument as a parent turn.
  canChooseSide(r: Room) {
    const c = this.ctx.client
    return r.agent === 'cc' && !c.isCLI(r) && c.canEdit(r) && !r.pending && !r.question &&
      !r.upload && !r.attachments?.length && !c.desktopApprovalPending(r) &&
      c.capability(r, 'session.history') && c.panel.available(r)
  }

  chooseSide(r: Room, item: PanelItem, original: string) {
    const c = this.ctx.client, parsed = parseSlash(original)
    if (!c.current || original !== r.draft || !parsed || !'/btw'.startsWith(parsed.query) ||
        (parsed.args && parsed.query !== '/btw') || !this.canChooseSide(r) || !isCommandDraft(r) ||
        item.kind !== 'side' || !item.session_id || !c.panel.allows(r, item)) return false
    const existing = this.ctx.state.rooms.get(roomKey(c.current.device, r.agent, 'chat', item.session_id))
    if (parsed.args && (!item.can_send || existing?.draft || existing?.attachments?.length)) return false
    if (!c.openRelatedSession(item, r)) return false
    if (parsed.args && (!c.active || c.active.id !== item.session_id || !c.fillDraft(c.active, parsed.args))) return false
    r.draft = ''
    r.heldDraft = false
    c.emit()
    return true
  }

  private supportsSide(r: Room) {
    const c = this.ctx.client
    return r.agent === 'codex' && c.capability(r, 'session.commands.side') &&
      c.panel.available(r) && c.capability(r, 'session.history') && c.capability(r, 'message.send')
  }

  available(r: Room) {
    const c = this.ctx.client
    return !!r.id && this.ctx.connection.foreground && !!this.ctx.connection.handle &&
      c.canEdit(r) && !this.outcome(r) && !c.isCLI(r) && r.loaded && !r.historyRequest && !r.nextPermission &&
      (['completed', 'cancelled', 'failed'].includes(r.phase) || (r.phase === 'running' && this.supportsSide(r))) && !r.uncertain &&
      !r.pending && !r.question && !c.desktopApprovalPending(r) && !r.outgoing &&
      r.expiredApprovalTurn !== r.turn && !c.permissions.planExitConfirmation(r) &&
      !r.picking && !r.upload && !r.attachments?.length && !r.queue.length &&
      !c.permissions.changing(r) && !c.modelSettings.changing(r) &&
      c.capability(r, 'agent.route') && c.capability(r, 'session.commands') &&
      c.capability(r, 'session.read') && isCommandDraft(r)
  }

  clear(r?: Room) {
    if (r && r !== this.visit?.room) return
    this.visit = undefined
    this.list = undefined
    this.review = undefined
  }

  private current(r: Room) {
    const v = this.visit
    return v && v.room === r && r.key === v.key && v.epoch === this.ctx.connection.generation &&
      v.target.session_id === r.id && v.target.project === (r.project || GENERAL) &&
      v.agent === r.agent && v.policy === this.ctx.client.permissions.snapshot(r)?.revision &&
      v.version === r.version && v.turn === r.turn && v.running === (r.phase === 'running') &&
      v.side === this.supportsSide(r) && this.available(r)
  }

  async discover(r: Room) {
    if (!this.available(r)) return
    this.clear()
    const target = { session_id: r.id, project: r.project || GENERAL }
    const visit = this.visit = {
      room: r, key: r.key, target, turn: r.turn, version: r.version, epoch: this.ctx.connection.generation,
      running: r.phase === 'running', side: this.supportsSide(r),
      agent: r.agent, policy: this.ctx.client.permissions.snapshot(r)?.revision,
    }
    const reply = await this.ctx.connection.rpc('session.commands.read',
      { ...target, ...(visit.side && { include_side_chat: true }) }, r)
    if (this.visit !== visit || !this.current(r) || reply?.type !== 'session.commands' ||
        !validList(reply.body, target)) return
    const items = reply.body.items.filter(item => {
      if (item.name.toLowerCase() === 'btw') return isBtw(item) && !!item.args && (visit.side || r.agent === 'cc')
      return !visit.running
    })
    this.list = { ...reply.body, items: items.map(command => Object.freeze({ ...command })) }
    return this.list
  }

  cancel(review: CommandReview) {
    if (review === this.review) this.review = undefined
  }

  visible(r: Room, list: CommandList) {
    return list === this.list && !!this.current(r)
  }

  prepare(r: Room, command: HostCommand) {
    const c = this.ctx.client
    const draft = c.store.getState().draft
    const parsed = parseSlash(draft.text)
    if (!parsed || !this.current(r) || r.draft !== draft.text || !this.list?.items.includes(command) ||
        !matchesCommand(command, parsed.query, parsed.args, r.agent) || !validCommandArgs(parsed.args)) return
    this.review = undefined
    if (command.args && !parsed.args &&
        (isBtw(command) || draft.text.trimEnd() === draft.text || parsed.query !== '/' + command.name.toLowerCase())) {
      c.store.getState().actions.setDraft(r, '/' + command.name + ' ')
      return
    }
    this.review = Object.freeze({ command, args: parsed.args, draft })
    return this.review
  }

  canConfirm(r: Room, review: CommandReview) {
    return this.review === review && !!this.current(r) &&
      this.ctx.client.store.getState().draft === review.draft && r.draft === review.draft.text
  }

  async confirm(r: Room, review: CommandReview): Promise<CommandOutcome> {
    if (!this.visit || !this.canConfirm(r, review)) return { state: 'stale' }
    const { target, epoch, key, agent } = this.visit
    const { command, args } = review
    const side = this.visit.side && isBtw(command)
    // Consume the review before the first await. Neither a lost reply nor a
    // second tap may issue another write or fall through to message.send.
    this.clear()
    const c = this.ctx.client
    // A disconnect clears the room's action lock before the RPC returns.
    // In that case the unconfirmed result must still be visible on return.
    const saved = { key, agent, target, outcome: { state: 'unknown' } as CommandOutcome }
    this.results.set(r, saved)
    r.action = 'session.command'
    const version = ++r.version
    c.emit()
    const reply = await this.ctx.connection.rpc('session.command', {
      ...target, id: command.id, ...(args && { args }), ...(side && { side_chat: true }), confirmed: true,
    }, r)
    if (epoch !== this.ctx.connection.generation || r.version !== version ||
        r.action !== 'session.command') return { state: 'unknown' }
    r.action = ''
    if (reply?.type === 'session.result' && reply.body.accepted === false && reply.body.code === 'not_available') {
      saved.outcome = { state: 'failed' }
      c.emit()
      return saved.outcome
    }
    const result = reply?.type === 'session.command.result' ? reply.body : undefined
    if (!result || !sameTarget(result, target) || result.id !== command.id ||
        r.key !== key || r.agent !== agent || r.id !== target.session_id || (r.project || GENERAL) !== target.project ||
        !c.capability(r, 'agent.route') || !c.capability(r, 'session.commands') ||
        (result.started !== undefined && typeof result.started !== 'boolean') ||
        (result.text !== undefined && (typeof result.text !== 'string' || !validCommandArgs(result.text))) ||
        (side ? !field(result.side_session_id, 256) || result.side_session_id === target.session_id ||
          result.started || result.text !== undefined :
          result.side_session_id !== undefined || (!result.started && !result.text?.trim()))) {
      r.uncertain = true
      r.noteKey = 'note.actionUnconfirmed'
      c.emit()
      return { state: 'unknown' }
    }
    if (r.draft === review.draft.text) {
      r.draft = ''
      r.heldDraft = false
    }
    if (side) {
      // A receipt is not a navigation grant. Open only the exact side chat
      // independently offered by a fresh panel for this same parent.
      this.results.delete(r)
      this.ctx.connection.lastList = 0
      c.emit()
      if (c.active === r && this.supportsSide(r)) {
        await c.panel.read(r)
        const row = c.panel.snapshot(r)?.panel?.items.find(x => x.kind === 'side' &&
          x.session_id === result.side_session_id && x.project === target.project)
        if (c.active === r && r.version === version && !r.draft && epoch === this.ctx.connection.generation &&
            row && c.openRelatedSession(row, r)) return { state: 'done', started: false }
      }
      saved.outcome = { state: 'done', text: t('slash.sideDone'), started: false }
      this.results.set(r, saved)
      c.emit()
      return saved.outcome
    }
    if (result.started) {
      r.previousTurn = r.turn
      r.phase = 'waiting'
      r.requestedAt = Date.now()
      r.live = ''
      r.liveKey = undefined
      r.receiptKey = undefined
      r.receiptFor = undefined
    }
    saved.outcome = { state: 'done', text: result.text, started: !!result.started }
    if (!result.text) this.results.delete(r)
    this.ctx.connection.lastList = 0
    c.emit()
    // Follow the same turn transition as message.send, without inventing an
    // outgoing chat bubble or writing the command into the transcript.
    if (result.started && c.active === r) void this.ctx.state.read(r)
    return saved.outcome
  }
}
