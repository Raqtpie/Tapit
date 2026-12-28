// Track only the lengths and monotonic arrival times of recent deltas. A
// rendered frame is always a prefix of the most recent authoritative text.
type Arrival = { at: number; length: number }
export type LiveFrame = {
  source: string
  streamKey: string
  shown: number
  painted: number
  arrivals: Arrival[]
}

const interval = 16
const bufferMs = 960

// The native renderer parses the visible Markdown on every change. Limit
// passes on long replies without skipping large deltas.
function cadence(length: number) {
  if (length > 32768) return 96
  if (length > 16384) return 80
  if (length > 8192) return 64
  if (length > 4096) return 48
  if (length > 2048) return 32
  return interval
}

// Some Hermes builds lack Intl.Segmenter. In that case allow only cuts
// between two known standalone characters. Keep unfamiliar clusters intact.
const plain = /[\t\n -~\u3000-\u301f\u3400-\u9fff\uff01-\uff5e]/
const markers = /[`~*_]/
let graphemes: Intl.Segmenter | undefined

function boundary(text: string, index: number) {
  // Don't manufacture an incomplete destination from a complete link. A
  // simple URL can be consumed as one unit. A destination with nested
  // parentheses, escapes or a title cannot cross a blank paragraph break.
  const link = text.lastIndexOf('](', index)
  if (link >= 0 && text.indexOf(')', index) >= 0) {
    const close = text.indexOf(')', link + 2)
    if (/[(<"'\\]/.test(text.slice(link + 2, close))) {
      const end = text.indexOf('\n\n', link)
      if (end < 0) return text.length
      index = Math.max(index, end)
    } else if (close >= index) index = close + 1
  }
  // Bare URLs and Markdown reference definitions can also turn into
  // clickable partial targets, for example at a dot inside a hostname.
  const scheme = text.lastIndexOf('://', index)
  if (scheme >= 0 && /(?:https?|file)$/i.test(text.slice(Math.max(0, scheme - 5), scheme))) {
    const end = /[\s。，、；：！？（）【】《》「」『』“”‘’…]/g
    end.lastIndex = scheme + 3
    const stop = end.exec(text)?.index ?? text.length
    if (stop > index) index = stop
  }
  while (index < text.length) {
    const before = text[index - 1], after = text[index]
    if (before === after && markers.test(before)) {
      index++
      continue
    }
    if (plain.test(before) && plain.test(after)) break
    if (typeof Intl !== 'undefined' && typeof Intl.Segmenter === 'function') {
      graphemes ??= new Intl.Segmenter(undefined, { granularity: 'grapheme' })
      const group = graphemes.segment(text).containing?.(index)
      if (!group) return text.length
      if (group.index === index) break
      index = group.index + group.segment.length
    } else index++
  }
  return index
}

export function paintFrame(frame: LiveFrame, now: number): LiveFrame {
  const { source, shown, painted, arrivals } = frame
  if (shown === source.length) return frame
  const latest = arrivals.at(-1)
  if (!latest || now >= latest.at + bufferMs)
    return { ...frame, painted: now, shown: source.length, arrivals: [] }
  if (now - painted < cadence(source.length)) return frame

  // Each packet contributes at a constant rate for one window. Sum the
  // remaining fractions before rounding, so a stream of tiny packets can't
  // reset older deadlines or accumulate one rounding error per packet.
  let remaining = 0
  for (const packet of arrivals) {
    remaining += packet.length * Math.max(0, packet.at + bufferMs - now)
  }
  const target = source.length - Math.floor(remaining / bufferMs)
  if (target <= shown) return frame
  return { ...frame, painted: now, shown: boundary(source, target) }
}

export function receiveFrame(
  previous: LiveFrame | undefined,
  source: string,
  streamKey: string,
  now: number,
  immediate = false,
): LiveFrame {
  const same = previous?.streamKey === streamKey
  const pending = previous && previous.shown < previous.source.length
  if (same && source === previous.source && (!pending || !immediate)) return previous
  if (!source || immediate || (previous && (!same || !source.startsWith(previous.source)))) {
    return { streamKey, source, shown: source.length, painted: now, arrivals: [] }
  }

  const length = source.length - (previous?.source.length ?? 0)
  // Merge sub-frame arrivals into the earlier slot. Even a very fast stream
  // needs at most 60 slots, and no previous snapshots are retained.
  const arrivals = pending ? previous.arrivals.filter(a => a.at + bufferMs > now) : []
  const last = arrivals.at(-1)
  if (last && now - last.at < interval)
    arrivals[arrivals.length - 1] = { at: last.at, length: last.length + length }
  else arrivals.push({ at: now, length })

  const shown = previous?.shown ?? 0
  if (!pending) {
    // If the last visible cluster continues in a new packet, complete it
    // even when the regular paint isn't due yet (e.g. CR + LF or a ZWJ).
    const fresh = !previous || now - previous.painted >= cadence(source.length)
    const edge = boundary(source, shown + (fresh ? 1 : 0))
    if (edge > shown) return { streamKey, source, shown: edge, painted: now, arrivals }
  }
  return paintFrame({ streamKey, source, shown, painted: previous?.painted ?? now, arrivals }, now)
}
