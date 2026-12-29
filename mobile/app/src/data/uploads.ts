import { t } from '../i18n.ts'
import { utf8Length } from './utf8.ts'
import type { ClientRuntime, Room, Entry, Json, Reply } from './client.ts'

export type Upload = { id: string; name: string; size: number; media_type: string; sha256: string }
export type UploadSource = 'camera' | 'image' | 'file'
export type UploadProgress = { percent: number; cancelled: boolean }
const chunkBytes = 128 * 1024
const maxBytes = 128 * 1024 * 1024
const hexID = /^[a-f0-9]{32}$/
const maxFiles = 16

function validName(name: string) {
  return typeof name === 'string' && !!name && name.trim() === name && name !== '.' && name !== '..' &&
    !name.endsWith('.') && !/[\\/:*?"<>|\x00-\x1f\x7f-\x9f\u2028-\u202e\u2066-\u2069]/.test(name) && utf8Length(name) <= 255
}
function validBatch(files: Upload[]) {
  return files.length > 0 && files.length <= maxFiles &&
    new Set(files.map(f => f.id)).size === files.length &&
    files.every(f => hexID.test(f.id) && validName(f.name) && Number.isSafeInteger(f.size) && f.size > 0 &&
      /^[a-f0-9]{64}$/.test(f.sha256) && /^[a-z0-9][a-z0-9!#$&^_.+-]*\/[a-z0-9][a-z0-9!#$&^_.+-]*$/.test(f.media_type) && f.media_type.length <= 255) &&
    files.reduce((n,f) => n + f.size, 0) <= maxBytes
}

export function draftText(r: Room) {
  return r.draft.trim() || (r.attachments?.length ? t('upload.filesOnly') : '')
}

// History may include the host's explicit attachment paths. This is only
// presentation: never open, fetch, or replay a file inferred from text.
export function uploadLabels(e: Entry): Entry {
  if (e.role !== 'user' || e.replies?.length) return e
  const marker = '\n\n[Tapit attachments]\n'
  const i = e.text.lastIndexOf(marker)
  if (i < 1) return e
  const paths = e.text.slice(i+marker.length).split('\n')
  if (paths.length > maxFiles) return e
  const names: string[] = []
  for (const path of paths) {
    const m = /(?:^|\/)Tapit\/uploads\/[0-9a-f]{32}\/data\/([^/]+)$/.exec(path.replace(/\\/g, '/'))
    if (!m || !validName(m[1])) return e
    names.push(m[1])
  }
  return { ...e, text: e.text.slice(0,i), uploadNames: names }
}

function accepted(res?: Reply) {
  return res?.type === 'session.result' && res.body.accepted === true && res.body.code === 'submitted'
}

export class Uploads {
  private readonly ctx: ClientRuntime
  constructor(ctx: ClientRuntime) { this.ctx = ctx }
  supported(r: Room) {
    const c = this.ctx.client
    return c.capability(r, 'attachment.chunks') && c.capability(r, 'agent.route') &&
      c.capability(r, r.id ? 'message.send' : 'session.start')
  }
  release(files?: Upload[]) {
    for (const f of files ?? []) if (hexID.test(f.id))
      void this.ctx.io.call({ op: 'dropUpload', id: f.id }).catch(() => {})
  }
  discard(r: Room) {
    this.release(r.attachments)
    r.attachments = undefined
    for (const item of r.queue) this.release(item.attachments)
  }
  remove(r: Room, file: Upload) {
    if (!this.ctx.client.canEdit(r) || !r.attachments?.includes(file)) return
    r.attachments = r.attachments.filter(x => x !== file)
    this.release([file])
    r.uploadError = undefined
    this.ctx.client.emit()
  }
  async pick(r: Room, source: UploadSource) {
    const c = this.ctx.client
    if (r.picking || !c.canEdit(r) || !this.supported(r)) return
    const device = c.current?.device, key = r.key
    // Android's document picker backgrounds and reconnects the app. Bind
    // the result to this exact local draft, not the former network handle.
    const current = () => c.active === r && c.current?.device === device && r.key === key && !r.action
    r.picking = true
    r.uploadError = undefined
    c.emit()
    try {
      const reply = await this.ctx.io.call({ op: 'pickUploads', source })
      const files = reply.files as Upload[]
      if (!Array.isArray(files) || !files.length) return
      const next = [...(r.attachments ?? []), ...files]
      if (!current() || !validBatch(next)) {
        this.release(files.filter(f => !r.attachments?.some(existing => existing.id === f.id)))
        if (current()) r.uploadError = 'upload.selectFailed'
        return
      }
      r.attachments = next
    } catch (error) {
      if (current()) r.uploadError = error instanceof Error && error.message === 'camera_denied'
        ? 'upload.cameraDenied' : 'upload.selectFailed'
    } finally {
      r.picking = false
      c.emit()
    }
  }
  cancel(r: Room) {
    if (!r.upload || this.ctx.client.active !== r) return
    r.upload.cancelled = true
    this.ctx.client.emit()
  }
  // Local cache IDs never cross the wire. Each attempt gets fresh IDs
  // scoped by the desktop to this authenticated connection and destination.
  async transfer(r: Room, files: Upload[], progress: UploadProgress, version: number, stillValid = () => true) {
    const { connection, client: c, io } = this.ctx
    const epoch = connection.generation
    const target: Json = r.id ? { session_id: r.id } : { project: r.project }
    const ids: string[] = []
    const current = () => c.active === r && r.version === version && r.upload === progress &&
      !progress.cancelled && connection.generation === epoch && this.supported(r) && stillValid()
    const check = () => { if (!current()) throw Error('cancelled') }
    try {
      check()
      if (!validBatch(files)) throw Error('invalid')
      const bytes = files.reduce((sum, f) => sum + f.size, 0)
      let sent = 0
      for (const { id, ...file } of files) {
        const ticket = (await io.call({ op: 'newUploadId' })).id
        check()
        if (typeof ticket !== 'string' || !hexID.test(ticket) || ids.includes(ticket)) throw Error('invalid')
        const ref = { ...target, attachment_id: ticket }
        if (!accepted(await connection.rpc('attachment.begin', { ...ref, ...file }, r))) throw Error('begin')
        ids.push(ticket)
        for (let offset = 0; offset < file.size;) {
          check()
          const { data } = await io.call({ op: 'uploadBlock', id, offset })
          check()
          const size = Math.min(chunkBytes, file.size - offset)
          if (typeof data !== 'string' || data.length !== Math.ceil(size / 3) * 4 ||
              !/^[A-Za-z0-9+/]+={0,2}$/.test(data) ||
              data.length / 4 * 3 - (data.endsWith('==') ? 2 : data.endsWith('=') ? 1 : 0) !== size)
            throw Error('block')
          const final = offset + size === file.size
          if (!accepted(await connection.rpc('attachment.chunk', { ...ref, data, offset, final }, r)))
            throw Error('chunk')
          check()
          offset += size
          sent += size
          const percent = Math.floor(sent * 100 / bytes)
          if (progress.percent !== percent) {
            progress.percent = percent
            c.emit()
          }
        }
      }
      check()
      return ids
    } catch {
      for (const id of ids) {
        if (connection.generation !== epoch || !this.supported(r)) break
        await connection.rpc('attachment.cancel', { ...target, attachment_id: id }, r)
      }
    }
  }
}
