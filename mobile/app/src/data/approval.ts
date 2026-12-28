import { utf8Length } from './utf8.ts'
export type Ref = {
  approval_id: string
  session_id: string
  turn_id: string
  call_id: string
  instance_id: string
}
export type FileChange = { path: string; kind: 'add' | 'update'; diff: string }
export type ApprovalChoice = 'once' | 'deny' | 'session' | 'directory_session' | 'persistent'
export type Approval = Ref & {
  expires_at_ms: number
  host_managed?: boolean
  details: {
    operation: string; target_kind: string; target: string; content: string; negative: string
    changes?: FileChange[]; allow_session?: boolean; network_protocol?: string; session_directory?: string
    session_rule?: string; persistent_rule?: string; persistent_argv?: string[]; persistent_scope?: 'user' | 'project'
    outside_sandbox?: boolean; directory_access?: 'read' | 'write'
  }
}
export type Details = {
  operation: 'command' | 'create' | 'overwrite' | 'replace' | 'patch' | 'network' | 'command_file_write'
    | 'read' | 'web_fetch' | 'directory_read' | 'directory_write'
  path: string
  content: string
  negative?: string
  changes?: FileChange[]
  allowSession?: boolean
  sessionDirectory?: string
  directoryAccess?: 'read' | 'write'
  sessionRule?: string
  persistentRule?: string
  persistentScope?: 'user' | 'project'
  outsideSandbox?: boolean
}

export function isLiveApproval(q: Approval, now = Date.now()): boolean {
  return q.host_managed === true ? q.expires_at_ms === 0 :
    (q.host_managed === undefined || !q.host_managed) && Number.isSafeInteger(q.expires_at_ms) && q.expires_at_ms > now
}

const controls = /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f\u202a-\u202e\u2066-\u2069]/u
const hidden = /[\p{Cc}\p{Cf}\p{Cs}\u2028\u2029\ufffd]/u
// Only the fixed, saved AGY read rule uses the protocol's PlainTextFileName.
// A normal approval displays the visible filename supplied by the host.
const savedReadName = /^[a-zA-Z0-9][a-zA-Z0-9_-]{0,80}\.(txt|md)$/
type Card = Approval['details']

function absoluteTarget(path: string) {
  if (typeof path !== 'string' || !path.startsWith('/') || utf8Length(path) > 1024 ||
      controls.test(path) || /[\\:\r\n\t]/u.test(path)) return false
  const parts = path.slice(1).split('/')
  return parts.length >= 2 && parts.every(p => !!p && !p.startsWith('.') && !p.endsWith('.') && p.trim() === p)
}

function rule(value: unknown): value is string {
  return typeof value === 'string' && !!value && value.trim() === value &&
    utf8Length(value) <= 1024 && !hidden.test(value)
}

function fileName(name: unknown) {
  return rule(name) && !name.startsWith('.') && !name.endsWith('.') && !/[\\/:\r\n\t]/u.test(name)
}

// Match the desktop adapter's literal session prefix, including word
// boundaries. A saved read grant never implies a saved command grant.
function agyCommand(d: Details) {
  if (d.negative !== 'decline' || d.persistentRule || utf8Length(d.content) > 5000) return false
  if (!d.sessionRule) return !d.allowSession && !!d.outsideSandbox
  const prefix = d.sessionRule
  return d.allowSession === true && /^[a-zA-Z0-9_./+-]+( [a-zA-Z0-9_./+-]+)*$/.test(prefix) &&
    (d.content === prefix || d.content.startsWith(prefix + ' '))
}

function exactRule(raw: string, prefix: string, value: string) {
  return raw.startsWith(prefix) && raw.endsWith(')') && raw.slice(prefix.length, -1) === value
}

// The ordered prefix belongs to the host. JSON below is display text only.
function argvPrefix(args: unknown) {
  if (!Array.isArray(args) || !args.length || args.length > 64) return false
  let bytes = 0
  for (const arg of args) {
    if (!rule(arg)) return false
    bytes += utf8Length(arg)
    if (bytes > 1024) return false
  }
  return true
}

function domain(host: string) {
  return typeof host === 'string' && host.length <= 253 && host.split('.').every(label =>
    /^[A-Za-z0-9-]{1,63}$/.test(label) && !label.startsWith('-') && !label.endsWith('-'))
}

function usesScopes(d: Card) {
  return ['directory_read','directory_write','read','web_fetch'].includes(d.operation) ||
    d.session_rule !== undefined || d.persistent_rule !== undefined || d.persistent_scope !== undefined ||
    d.persistent_argv !== undefined || d.session_directory !== undefined ||
    d.directory_access !== undefined || d.outside_sandbox !== undefined
}

function scopedDetails(d: Card): Details | null {
  const { operation, target: path, content, negative } = d
  if (d.changes !== undefined || !['cancel', 'decline'].includes(negative) ||
      typeof content !== 'string' || controls.test(content) || utf8Length(content) > 32768 ||
      typeof path !== 'string' || hidden.test(path) || utf8Length(path) > 1024) return null
  if (operation !== 'web_fetch' && d.network_protocol !== undefined) return null
  if (operation !== 'command' && (d.outside_sandbox !== undefined || d.session_rule !== undefined)) return null
  if (d.allow_session !== undefined && typeof d.allow_session !== 'boolean') return null
  const persistent = d.persistent_rule !== undefined || d.persistent_scope !== undefined || d.persistent_argv !== undefined
  if (d.persistent_argv !== undefined) {
    if (operation !== 'command' || d.persistent_rule !== undefined || d.persistent_scope !== 'user' ||
        !argvPrefix(d.persistent_argv)) return null
  } else if (persistent && ((operation !== 'command' && operation !== 'web_fetch' && operation !== 'read') ||
      !rule(d.persistent_rule) || (d.persistent_scope !== 'user' && d.persistent_scope !== 'project'))) return null
  const grant = persistent ? {
    persistentRule: d.persistent_argv ? JSON.stringify(d.persistent_argv) : d.persistent_rule,
    persistentScope: d.persistent_scope,
  } : {}
  if (operation === 'directory_read' || operation === 'directory_write') {
    if (d.target_kind !== 'directory' || !absoluteTarget(path) || content || negative !== 'decline' || d.allow_session !== true ||
        d.session_directory !== undefined || d.directory_access !== undefined) return null
    return { operation, path, content, negative, allowSession: true }
  }
  if (operation === 'read' || operation === 'create' || operation === 'overwrite' || operation === 'replace') {
    if (d.target_kind !== 'file' || d.allow_session !== undefined ||
        !absoluteTarget(path) || (operation === 'read' && content)) return null
    const dir = d.session_directory
    if (!dir || !absoluteTarget(dir) || hidden.test(dir) || d.directory_access !== (operation === 'read' ? 'read' : 'write'))
      return null
    const slash = path.lastIndexOf('/')
    if (path.slice(0, slash) !== dir || !path.slice(slash + 1)) return null
    if (persistent && (d.persistent_scope !== 'user' || negative !== 'decline' ||
        !savedReadName.test(path.slice(slash + 1)) || /[*?\[\](){},|]/u.test(path) ||
        !d.persistent_rule || !exactRule(d.persistent_rule, 'read_file(', path))) return null
    return { operation, path, content, negative, sessionDirectory: dir, directoryAccess: d.directory_access, ...grant }
  }
  if (d.session_directory !== undefined || d.directory_access !== undefined) return null
  if (operation === 'web_fetch') {
    if (d.target_kind !== 'host' || !domain(path) || !/\.[A-Za-z]{2,63}$/.test(path) ||
        (d.network_protocol !== 'http' && d.network_protocol !== 'https') || content ||
        d.allow_session !== undefined || (persistent && (d.persistent_scope !== 'project' ||
          !d.persistent_rule || !exactRule(d.persistent_rule, 'WebFetch(domain:', path)))) return null
    return { operation, path: d.network_protocol + ' · ' + path, content, negative, ...grant }
  }
  if (operation !== 'command' || d.target_kind !== 'project' || !path.trim() ||
      /[\\/]/u.test(path) || path === '.' || path === '..' || !content.trim() ||
      (d.session_rule !== undefined && (!rule(d.session_rule) || d.allow_session !== true)) ||
      (d.outside_sandbox !== undefined && typeof d.outside_sandbox !== 'boolean')) return null
  return { operation, path, content, negative, ...grant,
    ...(d.allow_session && { allowSession: true }),
    ...(d.session_rule && { sessionRule: d.session_rule }),
    ...(d.outside_sandbox && { outsideSandbox: true }) }
}

function verifiedChanges(changes: FileChange[]) {
  if (!Array.isArray(changes) || !changes.length || changes.length > 16) return false
  const names = new Set<string>()
  let bytes = 0
  for (const c of changes) {
    if (!c || typeof c.path !== 'string' || typeof c.diff !== 'string' ||
      !['add','update'].includes(c.kind) || (c.kind === 'update' && !c.diff) ||
      controls.test(c.path) || /[\\:\r\n\t]/u.test(c.path) || controls.test(c.diff) ||
      c.path.split('/').some(s => !s || s.startsWith('.') || s.endsWith('.') || s.trim() !== s) ||
      names.has(c.path.toLowerCase()) || utf8Length(c.path) > 768) return false
    names.add(c.path.toLowerCase())
    bytes += utf8Length(c.path) + utf8Length(c.diff)
  }
  return bytes <= 32768
}

export function details(req: Approval): Details | null {
  try {
    const card = req.details
    if (!card || 'summary' in req) return null
    if (usesScopes(card))
      return req.host_managed === true && req.expires_at_ms === 0 ? scopedDetails(card) : null
    if (card.operation === 'network') {
      const host = card.target
      if (card.target_kind !== 'host' || typeof host !== 'string' || !host.length || host.length > 253 ||
        !(host.includes(':') ? /^[0-9a-fA-F:.]+$/.test(host) : domain(host)) ||
        typeof card.network_protocol !== 'string' || !['http','https','socks5Tcp','socks5Udp'].includes(card.network_protocol) ||
        typeof card.content !== 'string' || controls.test(card.content) || utf8Length(card.content) > 5000 ||
        card.changes !== undefined || !['cancel','decline'].includes(card.negative) ||
        (card.allow_session !== undefined && typeof card.allow_session !== 'boolean')) return null
      return { operation: 'network', path: card.network_protocol + ' · ' + host, content: card.content,
        negative: card.negative, allowSession: card.allow_session === true }
    }
    if (card.network_protocol !== undefined) return null
    if (card.operation === 'command_file_write') {
      if (card.target_kind !== 'file' || !fileName(card.target) ||
          card.changes !== undefined || card.allow_session !== undefined ||
          !['cancel', 'decline'].includes(card.negative) ||
          typeof card.content !== 'string' || !card.content.trim() || controls.test(card.content) ||
          utf8Length(card.content) > 5000) return null
      return { operation: card.operation, path: card.target, content: card.content, negative: card.negative }
    }
    if (card.operation === 'patch') {
      if (card.target_kind !== 'changes' || card.target !== '' || card.content !== '' ||
        !['cancel','decline'].includes(card.negative) || card.allow_session ||
        !card.changes || !verifiedChanges(card.changes)) return null
      return {operation:'patch', path:'', content:'', changes:card.changes, negative:card.negative}
    }
    const { operation, target: path, content, negative } = card
    if (operation !== 'create' && operation !== 'overwrite' && operation !== 'replace' && operation !== 'command') return null
    if (card.changes !== undefined || card.target_kind !== (operation === 'command' ? 'project' : 'file') ||
        (card.allow_session !== undefined && (operation !== 'command' || typeof card.allow_session !== 'boolean')) ||
        typeof content !== 'string' || typeof path !== 'string' ||
        !path.trim() || /[\\/\r\n\t]/u.test(path) || controls.test(path) ||
        ['.', '..'].includes(path) || controls.test(content) ||
        (operation === 'command' && !content.trim()) || !['cancel', 'decline'].includes(negative)) return null
    return { operation, path, content, negative, ...(card.allow_session && { allowSession: true }) }
  } catch {
    return null
  }
}

export function ref(req: Approval): Ref {
  const { approval_id, session_id, turn_id, instance_id, call_id } = req
  return { approval_id, session_id, turn_id, instance_id, call_id }
}

// Both the rendered choices and the final tap must match the current
// capabilities. Grant text, paths and arguments never accompany a decision.
export function permitsApproval(q: Approval, agent: string, caps: readonly string[], choice: ApprovalChoice) {
  const d = details(q)
  if (!d || Object.values(ref(q)).some(value => typeof value !== 'string' || !value)) return false
  if (!caps.includes('approval.details')) return false
  const scoped = caps.includes('approval.host-lifetime') && caps.includes('approval.scopes')
  if (usesScopes(q.details)) {
    if (!scoped || !['cc', 'agy', 'codex'].includes(agent)) return false
    if ((d.operation === 'directory_read' || d.operation === 'directory_write') && agent !== 'codex') return false
    if (d.operation === 'read' && (agent === 'codex' ||
        (d.persistentRule && (agent !== 'agy' || caps.includes('approval.read-parents'))))) return false
    if (d.operation === 'web_fetch' && agent !== 'cc') return false
    if (d.directoryAccess === 'write' && agent !== 'cc' && !(agent === 'agy' && d.operation === 'create')) return false
    if (d.operation === 'replace' && !caps.includes('approval.changes')) return false
    if (d.operation === 'command') {
      if (agent === 'agy' && !agyCommand(d)) return false
      if (agent === 'cc' && ((d.persistentRule && d.persistentScope !== 'project') ||
          [d.sessionRule, d.persistentRule].some(s => s && !exactRule(s, 'Bash(', d.content)))) return false
      if (agent === 'codex' && (d.sessionRule || q.details.persistent_rule !== undefined)) return false
    }
  }
  if (d.operation === 'command' && agent !== 'codex' && d.allowSession && !d.sessionRule) return false
  if (d.operation === 'network' && (agent !== 'codex' || !caps.includes('approval.network'))) return false
  if (d.operation === 'command_file_write' && (agent !== 'codex' || !caps.includes('approval.command-file')))
    return false
  switch (choice) {
    case 'once':
    case 'deny':
      return true
    case 'directory_session':
      return !!d.sessionDirectory
    case 'session':
      return d.allowSession === true && caps.includes('approval.session-choice')
    case 'persistent':
      return scoped && !!d.persistentRule && !!d.persistentScope
    default:
      return false
  }
}

// Each step is relative to the original, still-live host card. No path
// entered on the phone is ever passed into an agent rule.
export function directoryAt(q: Approval, agent: string, caps: readonly string[], levels: number): string | undefined {
  if (!Number.isSafeInteger(levels) || levels < 0 || !permitsApproval(q, agent, caps, 'directory_session')) return
  const d = details(q)
  if (!d?.sessionDirectory) return
  let dir = d.sessionDirectory
  if (!levels) return dir
  if (!d.directoryAccess || (agent !== 'cc' && agent !== 'agy') ||
      !caps.includes('approval.' + d.directoryAccess + '-parents')) return
  for (let i = 0; i < levels; i++) {
    dir = dir.slice(0, dir.lastIndexOf('/'))
    if (!absoluteTarget(dir)) return
  }
  return dir
}
