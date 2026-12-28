import assert from 'node:assert/strict'
import { test } from 'node:test'
import { parseAssistant } from '../src/data/markdown.ts'
import { paintFrame, receiveFrame, type LiveFrame } from '../src/ui/liveFrames.ts'

function play(packet: string, previous?: LiveFrame, start = 0) {
  const source = (previous?.source ?? '') + packet
  let frame = receiveFrame(previous, source, 'one', start)
  const samples: { text: string; time: number }[] = []
  for (let time = 0; time <= 1024; time += 16) {
    if (time) frame = paintFrame(frame, start + time)
    assert.equal(frame.source, source)
    const text = source.slice(0, frame.shown)
    assert.ok(text.startsWith(samples.at(-1)?.text ?? previous?.source ?? ''))
    assert.ok(text.length > (previous?.source.length ?? 0))
    if (text !== samples.at(-1)?.text) samples.push({ text, time })
    if (text === source) break
  }
  assert.equal(samples[0].time, 0)
  assert.equal(samples.at(-1)?.text, source)
  return { frame, samples }
}

test('a burst starts immediately, advances linearly over about a second and catches up after a missed frame', () => {
  assert.deepEqual(play('a').samples, [{ text: 'a', time: 0 }])
  for (const size of [3, 6, 48, 180, 400]) {
    const samples = play('文'.repeat(size)).samples
    assert.equal(samples[0].text.length, 1)
    assert.equal(samples.length, Math.min(size, 61))
    for (const { text, time } of samples) {
      assert.ok(Math.abs(text.length - size * time / 960) <= 1)
    }
    if (size >= 48) assert.ok(samples.at(-1)!.time >= 928 && samples.at(-1)!.time <= 960)
  }
  const first = receiveFrame(undefined, 'x'.repeat(480), 'one', 0)
  const late = paintFrame(first, 240)
  assert.equal(late.shown, 120)
  assert.equal(paintFrame(late, 240), late)
  assert.equal(paintFrame(late, 2000).shown, 480)
})

test('history displayed directly and live data of the same length have independent behavior', t => {
  for (const [size, expected] of [[513, 61], [8193, 16], [16385, 13], [65536, 11]]) {
    const text = '长'.repeat(size)
    const historical = receiveFrame(undefined, text, 'one', 0, true)
    assert.equal(historical.shown, text.length)
    assert.equal(paintFrame(historical, 320), historical)
    const live = play(text)
    assert.equal(live.samples.length, expected)
    assert.equal(live.samples.at(-1)?.time, 960)
    const followUp = play('追加内容'.repeat(1024), historical, 100)
    assert.ok(followUp.samples.length >= 11)
    assert.equal(followUp.samples.at(-1)?.time, 960)
    t.diagnostic(`${size} UTF-16 units, ${live.samples.length} initial paints, ${followUp.samples.length} paints for 4096 more units`)
  }
})

test('packets faster than refresh do not postpone the old text or accumulate an unbounded queue', t => {
  let frame = receiveFrame(undefined, 'a'.repeat(64), 'one', 0)
  let maxSlots = 0, peak = 0
  for (let now = 4; now <= 6000; now += 4) {
    const prior = frame
    frame = receiveFrame(frame, frame.source + '中文', 'one', now)
    assert.ok(frame.shown >= prior.shown)
    assert.ok(frame.shown <= frame.source.length)
    if (now % 16 !== 0) assert.equal(frame.shown, prior.shown)
    if (now >= 960) assert.ok(frame.shown >= 64 + Math.max(0, now - 992) / 2)
    maxSlots = Math.max(maxSlots, frame.arrivals.length)
    peak = Math.max(peak, frame.source.length - frame.shown)
  }
  assert.ok(maxSlots <= 60)
  assert.ok(peak < 300)
  assert.ok(frame.shown < frame.source.length)
  const done = paintFrame(frame, 6960)
  assert.equal(done.shown, done.source.length)
  assert.deepEqual(done.arrivals, [])
  t.diagnostic(`1500 arrivals every 4 ms, peak ${peak} UTF-16 units pending, ${maxSlots} arrival slots`)
})

type Packet = { time: number; text: string }

// Feed actual arrival times and a separate simulated animation clock. Check
// every frame against the full host snapshot and every packet's own deadline.
function replay(packets: Packet[], check?: (prefix: string) => void) {
  let frame: LiveFrame | undefined
  let source = '', visible = '', next = 0, due = 0
  const ends: number[] = []
  const paints: { time: number; advance: number }[] = []
  let worst = 0
  for (let time = 0; time <= packets.at(-1)!.time + 1024; time += 16) {
    while (next < packets.length && packets[next].time === time) {
      const packet = packets[next++]
      source += packet.text
      ends.push(source.length)
      frame = receiveFrame(frame, source, 'one', packet.time)
    }
    assert.ok(frame)
    frame = paintFrame(frame, time)
    assert.equal(frame.source, source)
    assert.ok(frame.shown <= source.length)
    const text = source.slice(0, frame.shown)
    assert.ok(text.startsWith(visible))
    if (text !== visible) {
      check?.(text)
      paints.push({ time, advance: text.length - visible.length })
      visible = text
    }
    while (due < ends.length && ends[due] <= frame.shown) {
      worst = Math.max(worst, time - packets[due++].time)
    }
    if (due === packets.length) break
  }
  assert.equal(due, packets.length)
  assert.equal(visible, packets.map(p => p.text).join(''))
  assert.ok(worst <= 1024)
  return { paints, worst, source }
}

test('slow and irregular SSE chunks keep flowing between arrivals without a jump at packet boundaries', t => {
  for (const gaps of [[480], [192, 752, 416, 640, 304]]) {
    let now = 0
    const packets = Array.from({ length: 20 }, (_, i) => {
      const time = now
      now += gaps[i % gaps.length]
      return { time, text: '文字'.repeat(24) }
    })
    const { paints, worst } = replay(packets)
    const maxGap = Math.max(...paints.slice(1).map(({ time }, i) => time - paints[i].time))
    const maxStep = Math.max(...paints.map(p => p.advance))
    assert.ok(maxGap <= 32)
    assert.ok(maxStep <= 3)
    assert.ok(worst >= 928)
    if (gaps.length === 1) {
      // Once warm, a 100 character/s source should advance 100 per second.
      const middle = paints.filter(p => p.time > 960 && p.time <= 8960)
      assert.equal(middle.reduce((n, p) => n + p.advance, 0), 800)
    }
    t.diagnostic(`${gaps.join('/')} ms spacing, ${paints.length} paints, max gap ${maxGap} ms, largest step ${maxStep}, worst packet delay ${worst} ms`)
  }
})

test('completion, direct display and replacement snapshots never replay an earlier suffix', () => {
  const initial = receiveFrame(undefined, 'first '.repeat(12), 'one', 0)
  assert.ok(initial.shown < initial.source.length)
  assert.equal(receiveFrame(initial, initial.source, 'one', 1), initial)
  for (const frame of [
    receiveFrame(initial, initial.source, 'one', 1, true),
    receiveFrame(initial, initial.source + 'final answer', 'one', 1, true),
    receiveFrame(initial, initial.source + 'next answer', 'two', 1),
    receiveFrame(initial, '', 'one', 1),
    receiveFrame(initial, initial.source.slice(0, 48), 'one', 1),
    receiveFrame(initial, initial.source.slice(0, initial.shown) + 'rewritten text', 'one', 1),
  ]) {
    assert.equal(frame.shown, frame.source.length)
    assert.equal(paintFrame(frame, 1000), frame)
  }
})

test('intermediate cuts preserve emoji, marks, flags, CRLF and surrogate pairs with and without Intl.Segmenter', () => {
  const segmenter = new Intl.Segmenter(undefined, { granularity: 'grapheme' })
  const descriptor = Object.getOwnPropertyDescriptor(Intl, 'Segmenter')!
  try {
    for (const native of [true, false]) {
      if (!native) Object.defineProperty(Intl, 'Segmenter', { ...descriptor, value: undefined })
      for (let pad = 0; pad < 16; pad++) {
        const source = '中'.repeat(pad) + 'e\u0301🇨🇳🧑🏿‍💻❤️‍🔥1️⃣𠮷\r\n印'.repeat(4) + 'end!'
        const ends = new Set(Array.from(segmenter.segment(source), unit => unit.index + unit.segment.length))
        for (const { text } of play(source).samples) assert.ok(ends.has(text.length))
      }
    }
  } finally {
    Object.defineProperty(Intl, 'Segmenter', descriptor)
  }
})

test('Markdown receives original prefixes without new partial link destinations', () => {
  for (const source of [
    '细节见 [文档](https://example.invalid/docs/long/documentation/path) 和 **最终结果**',
    '[test](https://e.invalid/a(b)' + 'x'.repeat(200) + ')',
  ]) {
    for (const { text } of play(source).samples) {
      const [p] = parseAssistant(text, true)
      if (p?.kind === 'text') {
        assert.ok(!p.spans.some(s => s.text.includes('https://')))
        for (const run of p.spans) if (run.href) assert.ok(source.includes('](' + run.href + ')'))
      }
    }
  }
  const { samples } = play('```ts\n' + 'const n = 128\n'.repeat(3) + '```')
  for (const { text } of samples) assert.ok(!/(?:^|\n)`{1,2}$/.test(text))
})

test('replay mixed Chinese, English and long fenced code in host packets every 112 ms', t => {
  const packets = [
    '下面是本次改动的复现方式。先检查实时回复，再对照最终文本，确认没有缺字、重排或重复。\n\n',
    'The visible reply follows the host while the copy button keeps the exact original source.\n\n',
    '```ts\n',
    ...Array.from({ length: 120 }, (_, i) =>
      'const sample' + i + ' = "双语代码样例 ' + i + ' / check the selected paragraph and verify the copied text"\n'),
    '```\n\n**完成。**',
  ]
  const { paints, worst, source } = replay(
    packets.map((text, i) => ({ time: 112 * i, text })),
    prefix => assert.ok(parseAssistant(prefix, true).length > 0),
  )
  assert.ok(paints.length > packets.length * 2)
  const code = parseAssistant(source).find(b => b.kind === 'code')
  assert.equal(code?.text, packets.slice(3, -1).join('').trimEnd())
  t.diagnostic(`${source.length} UTF-16 units, ${packets.length} packets, ${paints.length} paints, worst packet delay ${worst} ms on a 16 ms clock`)
})

test('a continuation arriving inside the same display interval completes the visible grapheme', () => {
  const segmenter = new Intl.Segmenter(undefined, { granularity: 'grapheme' })
  for (const [start, suffix] of [['e', '\u0301'], ['\r', '\n'], ['👩', '🏽‍💻'], ['🇨', '🇳'], ['1', '️⃣']]) {
    const initial = receiveFrame(undefined, start, 'one', 0)
    const source = start + suffix + '下一部分'.repeat(5)
    const frame = receiveFrame(initial, source, 'one', 4)
    assert.ok(frame.shown >= start.length + suffix.length)
    assert.ok(segmenter.segment(source).containing(frame.shown)?.index === frame.shown)
    assert.equal(paintFrame(frame, 1000).shown, source.length)
  }
})

test('a partial hostname, query or reference definition never becomes an artificial clickable link', () => {
  const url = 'https://docs.example.invalid/a/b?param=12&more=34#section'
  for (const source of [
    '查看 ' + url + '，然后返回页面。',
    '说明 <' + url + '> ends here.',
    '[跳转][target]\n\n[target]: ' + url + '\n\n完成',
  ]) {
    let found = false
    for (const { text } of play(source).samples) {
      for (const block of parseAssistant(text, true)) {
        if (block.kind !== 'text') continue
        for (const run of block.spans) {
          if (!run.href) continue
          assert.equal(run.href, url)
          found = true
        }
      }
    }
    assert.equal(found, true)
  }
})

test('a delayed animation clock consumes only the old prefix when a new packet arrives', () => {
  const initial = receiveFrame(undefined, 'a'.repeat(512), 'one', 0)
  const next = receiveFrame(initial, initial.source + 'b'.repeat(2048), 'one', 1500)
  assert.equal(next.shown, initial.source.length)
  assert.equal(paintFrame(next, 1980).shown, initial.source.length + 1024)
  assert.equal(paintFrame(next, 2460).shown, next.source.length)
  const paused = receiveFrame(next, next.source, 'one', 1501, true)
  const resumed = receiveFrame(paused, next.source + '下一段'.repeat(8), 'one', 1700)
  assert.ok(resumed.shown > paused.source.length && resumed.shown < resumed.source.length)
})

test('a nested Markdown link does not flush a whole later code block', () => {
  const link = '[test](https://e.invalid/a(b)' + 'x'.repeat(80) + ')'
  const source = link + '\n\n```ts\n' + 'console.log("ok")\n'.repeat(1000) + '```'
  const { samples } = play(source)
  assert.ok(samples.length >= 10)
  assert.ok(samples.every(({ text }) => text.length < 6 || text.length >= link.length))
  assert.equal(samples.at(-1)?.time, 960)
})
