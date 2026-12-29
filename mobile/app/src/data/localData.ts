import type { Desktop, Json, Trail } from './client.ts'
import { localPulls } from './localPulls.ts'
import { pushPreferences } from './push.ts'

type Store = {
  getItem(key: string): Promise<string | null>
  setItem(key: string, value: string): Promise<void>
  multiRemove(keys: string[]): Promise<void>
}
const settings = 'tapit.ui.v1'
const key = (device: string, field: 'name' | 'trail' | 'push' | 'pulls') => `tapit.ui.v1/${device}/${field}`

function parse(value?: string | null): Json | undefined {
  if (!value) return
  try {
    const result = JSON.parse(value)
    if (result && typeof result === 'object' && !Array.isArray(result)) return result
  } catch {
    // An invalid preference must never prevent opening a paired computer.
  }
}

function preferences(source: Json) {
  const { language, mode, haptics, midTurn } = source
  return {
    ...(['system', 'zh', 'en'].includes(String(language)) && { language }),
    ...(['system', 'light', 'dark'].includes(String(mode)) && { mode }),
    ...((midTurn === 'queue' || midTurn === 'steer') && { midTurn }),
    ...(typeof haptics === 'boolean' && { haptics }),
  }
}
function publicTrail(source: Json) {
  const entries: Trail = Object.create(null)
  for (const [id, row] of Object.entries(source)) {
    if (!row || typeof row !== 'object' || !('seen' in row) || typeof row.seen !== 'number') continue
    entries[id] = {
      seen: row.seen,
      ...('steps' in row && typeof row.steps === 'number' && { steps: row.steps }),
    }
  }
  return entries
}

// Store only presentation data. Keep independent keys for the name and trail
// so concurrent updates do not overwrite each other or re-encrypt a binding.
export function localData(store: Store) {
  const pulls = localPulls(store, device => key(device, 'pulls'))
  async function get(k: string) { return store.getItem(k).catch(() => null) }
  return {
    pulls: { list: pulls.list, change: pulls.change },
    async load(list: Json) {
      const devices = await Promise.all((list.devices as Desktop[]).map(async (d) => {
        const [name, data, saved] = await Promise.all([get(key(d.device, 'name')), get(key(d.device, 'trail')), get(key(d.device, 'push'))])
        const push = pushPreferences(parse(saved))
        const trail = parse(data)
        return {
          device: d.device, pin: d.pin ?? '', relay: d.relay ?? '', name: name || d.name || '',
          ...(d.locked && { locked: true }),
          ...(push && { push }),
          ...(trail && { trail: publicTrail(trail) }),
        }
      }))
      const ui = parse(await get(settings))
      return { devices: devices.sort((a,b) => Number(!!a.locked) - Number(!!b.locked)), settings: preferences(ui ?? {}) }
    },
    async save(cmd: Json) {
      if (cmd.op === 'settings') return store.setItem(settings, JSON.stringify(preferences(cmd.value as Json)))
      if (cmd.op !== 'metadata' || typeof cmd.device !== 'string') throw Error('storage')
      const push = pushPreferences(cmd.push)
      if (push) await store.setItem(key(cmd.device, 'push'), JSON.stringify(push))
      if (typeof cmd.name === 'string') await store.setItem(key(cmd.device,'name'),cmd.name)
      if (cmd.trail && typeof cmd.trail === 'object')
        await store.setItem(key(cmd.device,'trail'),JSON.stringify(publicTrail(cmd.trail as Json)))
    },
    forget: (id: string) => pulls.serialize(() => store.multiRemove([
      key(id, 'name'), key(id, 'trail'), key(id, 'push'), key(id, 'pulls'),
    ])),
  }
}
