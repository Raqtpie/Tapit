import { roomKey, type Room } from './session.ts'

export type Pull = Readonly<{ owner: string; repo: string; number: string }>
type Target = Readonly<{ device: string; key: string }>
export type RemovedPull = Readonly<{ key: string; pull: Pull; index: number }>
export type PullChange =
  | { action: 'add' | 'remove'; pull: Pull }
  | { action: 'undo'; removed: RemovedPull }

// Validate the three literal segments before constructing a link. Do not let
// a URL parser normalize dot segments, encoded separators or user info.
function fields(raw: unknown): Pull | undefined {
  if (!raw || typeof raw !== 'object') return
  const { owner, repo, number } = raw as Pull
  if (typeof owner !== 'string' || !/^[a-z0-9][a-z0-9-]{0,38}$/i.test(owner) ||
      owner.endsWith('-') || owner.includes('--') ||
      typeof repo !== 'string' || !/^[a-z0-9_.-]{1,100}$/i.test(repo) || repo === '.' || repo === '..' ||
      typeof number !== 'string' || !/^[1-9]\d{0,15}$/.test(number)) return
  return { owner, repo, number }
}

export function parsePull(value: string) {
  const match = /^(?:https:\/\/)?github\.com\/([^/]+)\/([^/]+)\/pull\/([1-9]\d{0,15})\/?$/i.exec(value.trim())
  if (match) return fields({ owner: match[1], repo: match[2], number: match[3] })
}
export const pullName = (p: Pull) => p.owner + '/' + p.repo + '#' + p.number
export const pullId = (p: Pull) => pullName(p).toLowerCase()
export const pullURL = (p: Pull) => 'https://github.com/' + p.owner + '/' + p.repo + '/pull/' + p.number

export function pullTarget(device: string, r: Pick<Room, 'key' | 'agent' | 'id'>): Target | undefined {
  if (!device || !['codex', 'cc', 'agy'].includes(r.agent) || typeof r.id !== 'string' ||
      !r.id || r.id.length > 256 || /[\s\p{Cc}?#]|:\/\//u.test(r.id) ||
      r.key !== roomKey(device, r.agent, 'chat', r.id)) return
  return { device, key: r.key }
}

function matches({ device, key }: Target) {
  try {
    const [, agent, , id] = JSON.parse(key)
    return !!pullTarget(device, { key, agent, id })
  } catch { return false }
}

type Index = Map<string, Pull[]>
type Store = {
  getItem(key: string): Promise<string | null>
  setItem(key: string, value: string): Promise<void>
}

// Only user-added references are stored. Nothing here enters the desktop
// snapshot or the recent-visit trail, and storage is never used for routing.
export function localPulls(store: Store, storageKey: (device: string) => string) {
  // A second panel can open before a previous save completes. Serialize each
  // read / modify / write and device deletion so an old save cannot undo it.
  let pending = Promise.resolve()
  function serialize<T>(op: () => Promise<T>) {
    const result = pending.then(op)
    pending = result.then(() => {}, () => {})
    return result
  }
  async function read(target: Target) {
    if (!matches(target)) throw Error('invalid_target')
    const raw = await store.getItem(storageKey(target.device))
    const index: Index = new Map()
    if (raw === null) return index
    const decoded = JSON.parse(raw)
    if (!decoded || typeof decoded !== 'object' || Array.isArray(decoded)) throw Error('storage')
    for (const [key, rows] of Object.entries(decoded)) {
      if (!matches({ device: target.device, key }) || !Array.isArray(rows)) continue
      const unique = new Map<string, Pull>()
      for (const row of rows) {
        const p = fields(row)
        if (p && !unique.has(pullId(p))) unique.set(pullId(p), p)
      }
      if (unique.size) index.set(key, [...unique.values()])
    }
    return index
  }
  return {
    list: (target: Target) => serialize(async () => (await read(target)).get(target.key) ?? []),
    change: (target: Target, op: PullChange) => serialize(async () => {
      const undo = op.action === 'undo' ? op.removed : undefined
      const pull = fields(op.action === 'undo' ? op.removed.pull : op.pull)
      if (!pull || (undo && undo.key !== target.key)) throw Error('invalid_pull')
      const index = await read(target)
      const items = index.get(target.key) ?? []
      const position = items.findIndex(row => pullId(row) === pullId(pull))
      let removed: RemovedPull | undefined
      if (op.action === 'remove') {
        if (position < 0) return { items, removed, duplicate: false }
        removed = { key: target.key, index: position, pull: items.splice(position, 1)[0] }
      } else {
        if (position >= 0) return { items, removed, duplicate: true }
        items.splice(undo?.index ?? items.length, 0, pull)
      }
      if (items.length) index.set(target.key, items)
      else index.delete(target.key)
      await store.setItem(storageKey(target.device), JSON.stringify(Object.fromEntries(index)))
      return { items, removed, duplicate: false }
    }),
    serialize,
  }
}
