import { test } from 'node:test'
import assert from 'node:assert/strict'
import { isWebLink, parseAssistant, type Block } from '../src/data/markdown.ts'
import { clockLabel, completionLabel, replyFooters } from '../src/data/messageTime.ts'
import { LinkTap, userBubbleText } from '../src/ui/chatInteraction.ts'

test('user bubbles omit trailing blank lines and preserve indentation, code and internal paragraph breaks', () => {
  const body = '  first\n\n    line 1\n    line 2  '
  for (const suffix of ['\n', '\r\n', '\r', '\n\t\n ', '\u2028', '\u2029\n']) {
    assert.equal(userBubbleText(body + suffix), body)
  }
  assert.equal(userBubbleText('好的\n'), '好的')
  assert.equal(userBubbleText(body), body)
  assert.equal(userBubbleText(''), '')
})

test('link activation ignores scrolling, selecting and multitouch without blocking the next tap', () => {
  const tap = new LinkTap()
  assert.ok(tap.accept()) // keyboard or accessibility activation without a touch
  tap.begin(15, 20, 1)
  tap.move(16, 90, 1)
  tap.move(15, 20, 1)
  assert.equal(tap.accept(), false)
  tap.begin(15, 20, 1)
  tap.move(40, 21, 1)
  assert.equal(tap.accept(), false)
  tap.begin(15, 20, 1)
  tap.cancel()
  assert.equal(tap.accept(), false)
  tap.begin(15, 20, 1)
  tap.move(15, 20, 2)
  assert.equal(tap.accept(), false)
  tap.begin(15, 20, 1)
  tap.move(19, 22, 1)
  assert.ok(tap.accept())
})

test('a running tail, even with a timestamp, has no tools until its final reply', () => {
  const user = { role: 'user' as const, step: 1, text: 'hello' }
  const first = { role: 'assistant' as const, step: 2, text: 'checking', sent_at_ms: 1798186151852 }
  const second = { ...first, step: 3, text: 'done' }
  assert.equal(replyFooters([user, first], false).size, 0)
  assert.equal(replyFooters([user, first, second], false).size, 0)
  assert.deepEqual([...replyFooters([user, first, second], true)], [second])
  const next = { ...user, step: 4 }
  assert.deepEqual([...replyFooters([user, first, second, next, { ...first, step: 5 }], false)], [second])
})

test('a steering message does not turn marked progress into a completed reply', () => {
  const progress = { role: 'assistant' as const, intermediate: true, text: 'working', step: 3 }
  const hint = { role: 'user' as const, step: 4, text: 'also test' }
  const last = { role: 'assistant' as const, step: 5, text: 'finished' }
  assert.equal(replyFooters([progress, hint], true).size, 0)
  assert.equal(replyFooters([progress], true).size, 0)
  assert.deepEqual([...replyFooters([progress, hint, last], true)], [last])
  const unmarked = { ...progress, intermediate: undefined }
  assert.equal(replyFooters([unmarked, { ...hint, step: -3 }], false).size, 0)
  assert.equal(replyFooters([unmarked, { ...hint, replies: [{ question: 'Q?', answer: 'A' }] }], false).size, 0)
})
const text = (block: Block) =>
  block.kind === 'text' ? block.spans.map((span) => span.text).join('') : ''
const sample =
  '- 先确认网络已恢复，必要时切换 Wi-Fi 或移动数据。\n- 退出并重新打开聊天应用，或强制停止后再启动。\n- 仍连不上时，重启手机并检查应用是否需要更新。\n65'

test('Chinese messages use three bullet rows and a separate numeric result at the left margin', () => {
  const [list, end, ...other] = parseAssistant(sample)
  assert.equal(list.kind, 'list')
  assert.equal(list.start, undefined)
  assert.deepEqual(
    list.items.map((i) => text(i.parts[0])),
    sample
      .split('\n')
      .slice(0, 3)
      .map((s) => s.slice(2)),
  )
  assert.equal(text(end), '65')
  assert.equal(other.length, 0)
  for (const source of [
    '- keep\n  65',
    '- keep\n`65`',
    '- keep\n**65**',
    '- keep\n  - nested\n    65',
    '- no\n  12.5',
  ]) {
    assert.equal(parseAssistant(source).length, 1, source)
  }
  assert.equal(text(parseAssistant('- first\r\n- second\r\n42\r\n')[1]), '42')
})
test('ordered lists start at the declared number and preserve nested read-only tasks', () => {
  const [list] = parseAssistant('9. 一个段落\n   - [x] **已处理**\n   - [ ] 还有 `code`\n10. 下一段')
  assert.equal(list.kind, 'list')
  assert.equal(list.start, 9)
  assert.equal(list.items.length, 2)
  const sub = list.items[0].parts[1]
  assert.equal(sub.kind, 'list')
  assert.deepEqual(
    sub.items.map((t) => t.checked),
    [true, false],
  )
  assert.deepEqual(
    sub.items.map((t) => text(t.parts[0])),
    ['已处理', '还有 code'],
  )
  const one = sub.items[0].parts[0],
    two = sub.items[1].parts[0]
  assert.ok(one.kind === 'text' && one.spans.some((s) => s.bold))
  assert.ok(two.kind === 'text' && two.spans.some((s) => s.code))
})
test('headings, quote paragraphs, divider, inline nesting and hard breaks survive parsing', () => {
  const [h, quote, divider, p] = parseAssistant(
    '## 结构\n\n> 第一段\n>\n> **粗 *斜***\n\n---\n\n~~旧~~  \n新',
  )
  assert.ok(h.kind === 'text' && h.heading === 2)
  assert.equal(quote.kind, 'quote')
  assert.equal(quote.parts.length, 2)
  const q = quote.parts[1]
  assert.ok(q.kind === 'text' && q.spans.some((s) => s.bold && s.italic))
  assert.equal(divider.kind, 'rule')
  assert.ok(p.kind === 'text' && p.spans[0].strike)
  assert.equal(text(p), '旧\n新')
})
test('unfinished streamed fences keep source text, including long lines and literal list markers', () => {
  const code = '- **literal**\n  65\n' + '中'.repeat(3600)
  const stream = '```ts\n' + code
  for (const src of [stream, stream + '\n```']) {
    const [pre] = parseAssistant(src)
    assert.equal(pre.kind, 'code')
    assert.equal(pre.text, code)
    assert.equal(pre.language, 'ts')
  }
  for (let i = 1; i <= sample.length; i++) assert.ok(parseAssistant(sample.slice(0, i)).length > 0)
})
test('inline code keeps consecutive selectable text, including identifiers, Chinese and links', () => {
  const [block] = parseAssistant('这是 `sample-project` 的一个 git worktree，当前分支是 `feature/分支`。查看[文档](https://example.org/)。')
  assert.equal(block.kind, 'text')
  assert.equal(text(block), '这是 sample-project 的一个 git worktree，当前分支是 feature/分支。查看文档。')
  assert.deepEqual(block.spans.filter(r => r.code).map(r => r.text), ['sample-project', 'feature/分支'])
  assert.deepEqual(block.spans.filter(r => r.href).map(r => r.href), ['https://example.org/'])
})
test('each block supplies only its own code, preserving spaces, tabs, empty lines and a long path', () => {
  const body = '  const s = "中英文"  \n\n\t// **literal** &amp; `tick`\n'
  const path = '/demo/' + 'a'.repeat(12500) + '/中文'
  const src = '标题\n\n```ts metadata\n' + body + '\n```\n\n~~~\n' + path +
    '\n~~~\n\n    one\n      two  \n\n    end\n\n正文'
  const blocks = parseAssistant(src).filter(b => b.kind === 'code')
  assert.deepEqual(blocks.map(b => b.text), [body, path, 'one\n  two  \n\nend'])
  assert.deepEqual(blocks.map(b => b.language), ['ts', '', ''])
  assert.ok(blocks.every(b => !b.growing))
})
test('a growing code block waits for its own full delimiter, independent of prior blocks', () => {
  const first = '```\nfirst\n```'
  const next = '\n\n~~~~sh\n  echo hi\n~~~\n'
  for (const source of [first + next, first + next + '~~~']) {
    const [a, b] = parseAssistant(source, true)
    assert.ok(a.kind === 'code' && !a.growing && a.text === 'first')
    assert.ok(b.kind === 'code' && b.growing)
  }
  const closed = parseAssistant(first + next + '~~~~', true)[1]
  assert.ok(closed.kind === 'code' && !closed.growing && closed.text === '  echo hi\n~~~')
  const [implicit] = parseAssistant('```js\n  x()')
  assert.ok(implicit.kind === 'code' && !implicit.growing && implicit.text === '  x()')
  const [quote] = parseAssistant('> ```js\r\n>  x()\r\n> ```\r\n', true)
  assert.equal(quote.kind, 'quote')
  const inner = quote.parts[0]
  assert.ok(inner.kind === 'code' && !inner.growing && inner.text === ' x()')
  const [partial] = parseAssistant('    x\n\n    y', true)
  assert.ok(partial.kind === 'code' && partial.growing)
  const [done] = parseAssistant('    x\n\n    y\n\n下一段', true)
  assert.ok(done.kind === 'code' && !done.growing && done.text === 'x\n\ny')
})
test('a cut history row or a smoothed partial line cannot offer to copy an incomplete tail', () => {
  const src = '~~~\nfirst\n~~~\n\n```js\n  hello\n'
  const [a, b] = parseAssistant(src, false, 'cc', true)
  assert.ok(a.kind === 'code' && !a.growing && a.text === 'first')
  assert.ok(b.kind === 'code' && b.growing)
  const clipped = parseAssistant(src + '```', true, 'codex', true)[1]
  assert.ok(clipped.kind === 'code' && clipped.growing)
  const complete = parseAssistant(src + '```still-code\n```\n', true, 'codex', true)[1]
  assert.ok(complete.kind === 'code' && !complete.growing && complete.text === '  hello\n```still-code')
})
test('tables retain alignment, escaped pipes and formatted cells', () => {
  const [table] = parseAssistant(
    '| 名称 | 状态 | 次数 |\n| :--- | :---: | ---: |\n| A\\|B | **ok** | `2` |',
  )
  assert.equal(table.kind, 'table')
  assert.deepEqual(table.align, ['left', 'center', 'right'])
  assert.equal(table.rows[1][0][0].text, 'A|B')
  assert.ok(table.rows[1][1].some((s) => s.bold))
  assert.ok(table.rows[1][2].some((s) => s.code))
})
test('HTML stays literal and only web links retain destinations, not image sources', () => {
  const [block] = parseAssistant(
    '<b>hello</b> ![说明](https://image.invalid/a.png) [资料](https://docs.invalid/path)',
  )
  assert.equal(block.kind, 'text')
  assert.ok(text(block).startsWith('<b>hello</b>'))
  assert.deepEqual(
    block.spans.filter((s) => s.href || s.image),
    [
      { text: '说明', image: true },
      { text: '资料', href: 'https://docs.invalid/path' },
    ],
  )
  assert.ok(!text(block).includes('.invalid'))
  assert.ok(!JSON.stringify(block).includes('image.invalid'))
  for (const url of [
    'javascript:example',
    'file:///sample',
    'data:text/plain,example',
    'tapit://example',
    'mailto:user@example.invalid',
    'intent://example.invalid',
    'https://',
    'https:///missing-host',
    'https://user:password@example.invalid',
    'https://example.invalid:650000/url',
  ]) {
    assert.equal(isWebLink(url), false)
    const [raw] = parseAssistant('[只读](' + url + ')')
    assert.ok(raw.kind === 'text' && raw.spans.every((s) => !s.href))
  }
})

test('formatted labels, autolinks, references and table links keep their exact targets', () => {
  const url = 'https://docs.invalid/a(b)?name=a%20b&lang=zh#part'
  const [block, table] = parseAssistant(
    '[**查看** `详情`](' + url + ' "说明")、<http://localhost:9090/test> 和 [参考][ref]\n\n' +
    '| 标题 |\n| --- |\n| [单元格](' + url + ') |\n\n[ref]: https://docs.invalid/reference',
  )
  assert.ok(block.kind === 'text' && table.kind === 'table')
  assert.deepEqual(block.spans.filter(s => s.href).map(s => s.href), [
    url, url, url, 'http://localhost:9090/test', 'https://docs.invalid/reference',
  ])
  assert.equal(table.rows[1][0][0].href, url)
})

test('bare links stop at Chinese punctuation, without changing the original message', () => {
  const source = '看这里：https://demo.invalid/wiki/Sample_(one)?a=1&b=2#ok，或 http://localhost:3000/文档。'
  const [p] = parseAssistant(source)
  assert.equal(p.kind, 'text')
  assert.equal(text(p), source)
  assert.deepEqual(p.spans.filter(s => s.href).map(s => s.href), [
    'https://demo.invalid/wiki/Sample_(one)?a=1&b=2#ok',
    'http://localhost:3000/%E6%96%87%E6%A1%A3',
  ])
  const code = parseAssistant('`https://ignored.invalid`\n\n```\nhttps://ignored.invalid/a\n```')
  assert.equal(JSON.stringify(code).includes('"href"'), false)
})

test('do not linkify a growing URL or a partial Markdown destination', () => {
  for (const url of ['https://demo.invalid', 'https://demo.invalid/a(b)']) {
    for (const prefix of ['', '[label](', '![image](', '<']) {
      assert.equal(JSON.stringify(parseAssistant(prefix + url, true)).includes('"href"'), false)
    }
    for (const source of ['[label](' + url + ')', '<' + url + '>', url + ' 后文']) {
      const [p] = parseAssistant(source, true)
      assert.ok(p.kind === 'text' && p.spans.some(s => s.href === url))
    }
    const [final] = parseAssistant(url)
    assert.ok(final.kind === 'text' && final.spans[0].href === url)
  }
})
test('large or highly fragmented messages fall back to intact selectable plain text', () => {
  for (const source of ['正文'.repeat(40000), '- 一\n'.repeat(1500)]) {
    const blocks = parseAssistant(source)
    assert.equal(blocks.length, 1)
    assert.equal(text(blocks[0]), source)
  }
})
test('message clocks use local calendar dates and ignore missing or invalid timestamp units', () => {
  const now = new Date(2027, 0, 1, 0, 5).getTime()
  const last = new Date(2026, 11, 31, 23, 59).getTime()
  const older = new Date(2026, 11, 20, 9, 1).getTime()
  assert.equal(clockLabel(now, 'zh-CN', now), '00:05')
  assert.equal(clockLabel(last, 'zh-CN', now), '昨天 23:59')
  assert.equal(clockLabel(last, 'en-US', now), 'Yesterday 23:59')
  assert.equal(clockLabel(older, 'zh-CN', now), '12月20日 09:01')
  assert.equal(clockLabel(older, 'en-US', now), 'Dec 20 09:01')
  for (const bad of [undefined, 0, 1234567890, now * 1000, Infinity, NaN])
    assert.equal(clockLabel(bad, 'zh-CN', now), '')
})
test('completed replies keep their status with or without a valid elapsed time', () => {
  const row = { role: 'assistant' as const, step: 5, text: 'answer', duration_ms: 4100 }
  const duration = (ms?: number) => completionLabel({ ...row, duration_ms: ms }, 'zh-CN')
  assert.equal(duration(345), '已完成 · 用时 345 毫秒')
  assert.equal(duration(4100), '已完成 · 用时 4.1 秒')
  assert.equal(duration(61000), '已完成 · 用时 1 分 1 秒')
  assert.equal(
    completionLabel({ ...row, duration_ms: 3780000 }, 'en-US', 'completed'),
    'Completed in 1h 3m',
  )
  for (const ms of [undefined, 0, -1, 604800001, NaN, Infinity]) assert.equal(duration(ms), '已完成')
  const untimed = { ...row, duration_ms: undefined }
  assert.equal(completionLabel(untimed, 'zh-CN', 'completed'), '已完成')
  assert.equal(completionLabel(untimed, 'en-US', 'completed'), 'Complete')
  assert.equal(completionLabel({ ...untimed, intermediate: true }, 'zh-CN'), '')
  for (const phase of ['failed', 'cancelled', 'pending', 'running', 'waiting', 'unknown'] as const) {
    assert.equal(completionLabel(row, 'zh-CN', phase), '')
    assert.equal(completionLabel(untimed, 'zh-CN', phase), '')
  }
  assert.equal(completionLabel({ ...row, step: -2 }, 'zh-CN'), '')
  assert.equal(completionLabel({ ...row, role: 'user' }, 'zh-CN'), '')
})
