import type { Client, Json, Model, Pick, Room } from './client.ts'

// Host settings are distinct from both a queued message override and the
// model recorded by a previous answer. Never route a write by history ID alone.
export type CurrentModel = Pick & { revision: string; writable: boolean; models?: Model[] }

// The initial slider position is a suggestion, not a Desktop setting.
// Only a user action turns it into an override on the outgoing message.
export function effortPreset(efforts: string[], current?: string) {
  if (current && efforts.includes(current)) return current
  return efforts.includes('medium') ? 'medium' : (efforts[0] ?? '')
}
type Request = (kind: 'model.read' | 'model.set', body: Json, r: Room) => Promise<unknown>
type Scope = {
  room: Room
  last: number
  value?: CurrentModel
  reading?: Promise<void>
  writing: boolean
}
const label = (s: unknown, max: number): s is string =>
  typeof s === 'string' && s.length <= max && s.trim() === s && !/[\p{Cc}\p{Cf}]/u.test(s)

export function parseModel(r: Room, response: unknown): CurrentModel | undefined {
  const reply = response as { type?: string; body?: Json } | undefined
  const b = reply?.body
  if (!b || !r.id || reply?.type !== 'model.snapshot' || b.session_id !== r.id ||
    !label(b.model, 256) || !label(b.revision, 160) ||
    typeof b.writable !== 'boolean' || (b.writable && (!b.revision || !b.model)) ||
    (b.effort !== undefined && !label(b.effort, 48)) ||
    (b.fast !== undefined && (typeof b.fast !== 'boolean' || !b.model))) return
  let models: Model[] | undefined
  if (b.models !== undefined) {
    if (!Array.isArray(b.models)) return
    const seen = new Set<string>()
    models = []
    for (const m of b.models) {
      if (!m || !label(m.id, 256) || !m.id || seen.has(m.id) || !label(m.name, 256) ||
          (m.fast !== undefined && typeof m.fast !== 'boolean') ||
          !Array.isArray(m.efforts) ||
          !m.efforts.every((e: unknown) => label(e, 48) && !!e)) return
      seen.add(m.id)
      models.push({ id: m.id, name: m.name, efforts: m.efforts, ...(m.fast === true && { fast: true }) })
    }
  }
  return { model: b.model, effort: (b.effort as string | undefined) ?? '', writable: b.writable, revision: b.revision, models,
    ...(typeof b.fast === 'boolean' && { fast: b.fast }) }
}

export class ModelSync {
  private scope?: Scope
  private host: Client
  private request: Request
  constructor(host: Client, request: Request) {
    this.host = host
    this.request = request
  }
  clear() { this.scope = undefined }
  readable(r: Room) {
    return !!r.id && this.host.active === r && this.host.capability(r, 'model.read')
  }
  private current(r: Room) {
    return this.scope?.room === r && this.readable(r) ? this.scope : undefined
  }
  snapshot(r: Room) { return this.current(r)?.value }
  changing(r: Room) { return !!this.current(r)?.writing }
  private async fetch(r: Room) {
    return parseModel(r, await this.request('model.read', { session_id: r.id }, r).catch(() => undefined))
  }
  async read(r: Room, force = true) {
    if (!this.readable(r)) {
      if (this.scope?.room === r) this.clear()
      return
    }
    if (this.scope?.room !== r) this.scope = { room: r, last: -Infinity, writing: false }
    const s = this.scope
    if (s.reading) return s.reading
    if (s.writing || (!force && Date.now() - s.last < 2000)) return
    s.reading = this.fetch(r).then(value => {
      if (this.current(r) !== s) return
      s.last = Date.now()
      s.reading = undefined
      if (JSON.stringify(s.value) === JSON.stringify(value)) return
      s.value = value
      if (r.noteKey === 'note.modelDesktop' && value?.writable) r.noteKey = undefined
      this.host.emit()
    })
    return s.reading
  }
  async set(r: Room, expected: CurrentModel, pick: Pick) {
    const s = this.current(r)
    const valid = () => !!s && this.current(r) === s && s.value === expected &&
      expected.writable && this.host.capability(r, 'model.set') &&
      (pick.fast === undefined || this.host.canFast(r, pick)) &&
      !r.pending && !r.question && !r.uncertain && !r.action && !r.queue.length &&
      !this.host.permissions.changing(r) && r.loaded && ['completed','failed','cancelled'].includes(r.phase)
    if (!s || s.writing || !valid()) return false
    s.writing = true
    this.host.emit()
    try {
      if (s.reading) await s.reading
      if (!valid()) return false
      if (pick.model === expected.model && pick.effort === expected.effort &&
          (pick.fast === undefined || pick.fast === expected.fast)) return true
      const effort = this.host.capability(r, 'model.single-field') && pick.model !== expected.model
        ? '' : pick.effort
      const reply = await this.request('model.set', {
        session_id: r.id, revision: expected.revision, model: pick.model, effort,
        ...(pick.fast !== undefined && { fast: pick.fast }),
      }, r).catch(() => undefined)
      const parsed = parseModel(r, reply)
      const result = pick.fast === undefined || parsed?.fast === pick.fast ? parsed : undefined
      const waiting = (reply as {body?: {code?:string}} | undefined)?.body?.code === 'desktop_confirmation'
      if (this.current(r) !== s) return false
      const value = result ?? await this.fetch(r)
      if (this.current(r) !== s) return false
      s.value = value
      s.last = Date.now()
      if (waiting) r.noteKey = 'note.modelDesktop'
      return !!result && result.model === pick.model && (!effort || result.effort === effort)
    } finally {
      s.writing = false
      if (this.current(r) === s) this.host.emit()
    }
  }
}
