import type { Reply } from './session.ts'

export type FileRef = { id: string; uri: string }
export type FileRequest = { session_id: string; ref: string; offset: number; version?: string }
export type FileBlock = FileRequest & { version: string; name: string; size: number; data: string }
export type FileDownloadRequest = {
  session_id: string
  ref: string
  name: string
  dest: string
  offset: number
  version?: string
  limit?: number
  max_bytes?: number
}
export type FileDownloadBatch = {
  version: string
  name: string
  size: number
  offset: number
  done: boolean
  file_error?: string
}
export type FileTarget = { uri: string; ref?: FileRef; gallery?: FileRef[]; index?: number }

// Keep interactive documents inside the offline viewer. Other files can be
// handed to Android or, when supported, to iOS Quick Look on an explicit tap.
export function replyOpenAction(name: string, platform: string, installerEnabled = false) {
  if (!name || /\.(?:html?|xhtml|svgz?)$/i.test(name)) return
  if (/\.apk$/i.test(name)) return platform === 'android' && installerEnabled ? 'installer' : undefined
  if (platform === 'android') return 'viewer'
  if (platform === 'ios') return 'quickLook'
}

// Display only native deliveries registered by the computer. Markdown links
// and arbitrary paths in an assistant reply still require an explicit tap.
export function deliveredName(ref: FileRef) {
  if (!ref.id || !/^tapit-output:\/\/\/[^/?#]+$/.test(ref.uri)) return
  try {
    const name = decodeURIComponent(ref.uri.slice('tapit-output:///'.length))
    if (name && name !== '.' && name !== '..' && !/[\/\\:\x00-\x1f\x7f]/.test(name)) return name
  } catch {}
}

export function fileTarget(entry: { files?: FileRef[] }, uri: string): FileTarget {
  const normalized = (value: string) => {
    try {
      return decodeURI(value).replace(/^([a-z]:[\\/].*)$/i, path => path.replace(/\\/g, '/'))
    } catch {
      return value
    }
  }
  // Never substitute a same-named file from another message.
  const matches = entry.files?.filter((f) => normalized(f.uri) === normalized(uri)) ?? []
  return {
    uri,
    ref: entry.files?.find((f) => f.uri === uri) ?? (matches.length === 1 ? matches[0] : undefined),
  }
}
export function fileName(uri: string) {
  const path = uri.split('#')[0]
  const tail = (value: string) => value.split(/[\\/]/).at(-1) ?? ''
  try {
    return tail(decodeURIComponent(path))
  } catch {
    return tail(path)
  }
}
export function lineRange(uri: string) {
  const m = /#L([1-9]\d{0,7})(?:-L?([1-9]\d{0,7}))?$/.exec(uri)
  if (!m || Number(m[2] ?? m[1]) < Number(m[1])) return
  return { start: Number(m[1]), end: Number(m[2] ?? m[1]) }
}
export function sourceWindow(text: string, uri: string) {
  const lines = text.split(/\r?\n/)
  const range = lineRange(uri)
  const start = range && range.start <= lines.length ? Math.max(1, range.start - 3) : 1
  const visible = lines.slice(start - 1, start - 1 + 160)
  return visible.map((line, i) => ({
    number: start + i,
    text: line.slice(0, 2048),
    marked: !!range && start + i >= range.start && start + i <= range.end,
  }))
}

export async function fetchReplyFile(
  session: string,
  ref: FileRef,
  active: () => boolean,
  read: (q: FileRequest) => Promise<Reply | undefined>,
  append: (block: FileBlock) => Promise<void>,
) {
  let offset = 0,
    size: number | undefined,
    version: string | undefined
  for (;;) {
    if (!active()) throw Error('cancelled')
    const result = await read({ session_id: session, ref: ref.id, offset, ...(version && { version }) })
    if (!active() || result?.type !== 'session.file.block') throw Error('file_unavailable')
    const b = result.body
    if (
      b.session_id !== session ||
      b.ref !== ref.id ||
      b.offset !== offset ||
      !b.version ||
      b.name !== fileName(ref.uri) ||
      /[\/\\:\x00-\x1f]/.test(b.name) ||
      b.name === '..' ||
      b.name === '.' ||
      !Number.isSafeInteger(b.size) ||
      b.size < 0 ||
      typeof b.data !== 'string' ||
      (version && (b.version !== version || b.size !== size))
    )
      throw Error('changed_file')
    size = b.size
    version = b.version
    const length = (b.data.length * 3) / 4 - (b.data.endsWith('==') ? 2 : b.data.endsWith('=') ? 1 : 0)
    if (length !== Math.min(size - offset, 128 * 1024)) throw Error('invalid_file')
    await append(b)
    offset += length
    if (offset === size) return size
  }
}

export async function downloadReplyFile(
  session: string,
  ref: FileRef,
  dest: string,
  maxBytes: number,
  active: () => boolean,
  pull: (q: FileDownloadRequest) => Promise<FileDownloadBatch | undefined>,
  onProgress?: (bytes: number, size: number) => void,
) {
  let limit = 128 * 1024
  const expected = fileName(ref.uri)
  if (!expected || /[\/\\:\x00-\x1f]/.test(expected) || expected === '.' || expected === '..')
    throw Error('changed_file')
  let offset = 0,
    size: number | undefined,
    version: string | undefined
  for (;;) {
    if (!active()) throw Error('cancelled')
    const started = Date.now()
    const res = await pull({
      session_id: session,
      ref: ref.id,
      name: expected,
      dest,
      offset,
      ...(version && { version }),
      limit,
      ...(offset === 0 && maxBytes > 0 && { max_bytes: maxBytes }),
    })
    if (!active() || !res || res.file_error) throw Error(res?.file_error || 'file_unavailable')
    if (
      !res.version ||
      res.name !== expected ||
      !Number.isSafeInteger(res.size) ||
      res.size < 0 ||
      !Number.isSafeInteger(res.offset) ||
      res.offset < offset ||
      res.offset > res.size ||
      (res.size > 0 && res.offset === offset) ||
      (version && (res.version !== version || res.size !== size))
    )
      throw Error('changed_file')
    size = res.size
    version = res.version
    // Release the shared control link between batches. Aim for half a
    // second of traffic, allowing a fast link to grow to 1 MiB per RPC.
    limit = downloadWindow(res.offset - offset, Date.now() - started)
    offset = res.offset
    onProgress?.(offset, size)
    if (res.done || offset === size) {
      if (offset !== size) throw Error('invalid_file')
      return size
    }
  }
}

export function downloadWindow(bytes: number, elapsedMs: number) {
  const target = Math.floor((bytes * 500) / Math.max(1, elapsedMs))
  return Math.max(32 * 1024, Math.min(1024 * 1024, bytes * 4, target))
}
