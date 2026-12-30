import test from 'node:test'
import assert from 'node:assert/strict'
import {
  deliveredName,
  fileTarget,
  replyOpenAction,
  fileName, downloadWindow,
  lineRange,
  sourceWindow,
  fetchReplyFile,
  downloadReplyFile,
  type FileBlock,
  type FileDownloadBatch,
} from '../src/data/replyFiles.ts'

test('only an Android APK gets the explicit installer action', () => {
  for (const uri of ['/work/app.apk', 'tapit-output:///build%20%231.APK', 'C:\\files\\app.Apk']) {
    const name = fileName(uri)
    assert.equal(replyOpenAction(name, 'android', true), 'installer')
    assert.equal(replyOpenAction(name, 'android', false), undefined)
    assert.equal(replyOpenAction(name, 'android'), undefined)
    assert.equal(replyOpenAction(name, 'ios', true), undefined)
    assert.equal(replyOpenAction(name, 'ios'), undefined)
  }
  for (const name of ['note.apk.txt', 'bundle.apks', 'image.png', 'report.pdf', 'table.xlsx', 'archive.zip']) {
    assert.equal(replyOpenAction(name, 'android'), 'viewer')
    assert.equal(replyOpenAction(name, 'ios'), 'quickLook')
  }
})

test('the offline document sandbox is never replaced by an external open action', () => {
  for (const platform of ['android', 'ios']) {
    for (const name of ['', 'demo.HTM', 'page.html', 'app.apk.html', 'widget.xhtml', 'chart.SVG', 'plot.svgz']) {
      assert.equal(replyOpenAction(name, platform), undefined)
    }
  }
})

test('only native delivered handles qualify for an automatic attachment preview', () => {
  const parse=(uri:string)=>deliveredName({id:'opaque',uri})
  assert.equal(parse('tapit-output:///shot%20%232.png'),'shot #2.png')
  for(const uri of ['file:///tmp/shot.png','https://host/shot.png','tapit-output:///../shot.png',
    'tapit-output:///bad%2Fname','tapit-output:///%2e%2e','tapit-output:///bad%0Aname','tapit-output:///a?b','tapit-output:///%']){
    assert.equal(parse(uri),undefined)
  }
})
import { parseAssistant } from '../src/data/markdown.ts'

test('local assistant links are distinct from web destinations, include images and preserve line selection', () => {
  const uri = 'file:///work/目录/example.ts#L2-L3'
  const [block] = parseAssistant(
    '[代码](' + uri + ') ![screen](/demo/s.png) [Web](https://example.invalid)',
  )
  assert(block.kind === 'text')
  const first = block.spans[0]
  assert(!first.href && first.local)
  const ref = { uri, id: 'ref' }
  assert.deepEqual(fileTarget({ files: [ref] }, first.local).ref, ref)
  assert(!fileTarget({ files: [ref] }, '/work/目录/example.ts#L2-L3').ref)
  assert.equal(block.spans.find((x) => x.image)?.local, '/demo/s.png')
  assert.equal(block.spans.at(-1)?.href, 'https://example.invalid')
  assert.deepEqual(lineRange(first.local), { start: 2, end: 3 })
  assert.deepEqual(
    sourceWindow('a\nb\nc\nd', uri).map((x) => x.marked),
    [false, true, true, false],
  )
})
test('Codex directives preserve code, references and other agents, suppress incomplete streaming tokens', () => {
  const label = '::browser-complete{title="已检查排版"}'
  const vis = '\ue200visualize\ue202{"path":"/work/panel.html"}\ue201'
  assert.deepEqual(parseAssistant(label, false, 'codex'), [{ kind: 'browser', title: '已检查排版' }])
  assert.equal(parseAssistant(label, false, 'cc')[0].kind, 'text')
  assert.equal(parseAssistant(vis, false, 'codex')[0].kind, 'visual')
  for (const body of [vis, label]) {
    for (let n = 1; n <= body.length; n++)
      assert.equal(parseAssistant(body.slice(0, n), true, 'codex')[0].kind, 'pending')
    assert.equal(parseAssistant('~~~\n' + body + '\n~~~', false, 'codex')[0].kind, 'code')
    assert.equal(parseAssistant('> ' + body, false, 'codex')[0].kind, 'quote')
    assert.equal(parseAssistant('Text ' + body, false, 'codex')[0].kind, 'text')
  }
})
test('pull reads exact reply blocks and rejects mismatched file identity or offset', async () => {
  const ref = { uri: '/work/example.ts', id: 'ref' }
  const meta: FileBlock = {
    session_id: 's',
    ref: 'ref',
    name: 'example.ts',
    version: 'v',
    offset: 0,
    size: 131073,
    data: 'A'.repeat(174763) + '=',
  }
  const pieces = [meta, { ...meta, offset: 131072, data: 'YQ==' }]
  const received: number[] = []
  const read = async (tail: Partial<FileBlock>) =>
    fetchReplyFile(
      's',
      ref,
      () => true,
      async (q) => {
        if (q.offset) assert.equal(q.version, 'v')
        return { type: 'session.file.block', body: q.offset ? { ...pieces[1], ...tail } : meta }
      },
      async (b) => {
        received.push(b.offset)
      },
    )
  assert.equal(await read({}), meta.size)
  assert.deepEqual(received, [0, 131072])
  for (const bad of [
    { version: 'changed' },
    { offset: 1 },
    { size: 9 },
    { session_id: 'other' },
    { name: 'hidden' },
    { data: '' },
  ])
    await assert.rejects(read(bad))
})

test('streamed native download tracks multi-batch progress and rejects mismatched metadata or errors', async () => {
  const ref = { uri: '/work/tapit.apk', id: 'ref' }
  const progress: [number, number][] = []
  const run = async (override: Partial<FileDownloadBatch> = {}) =>
    downloadReplyFile(
      's',
      ref,
      'file:///cache/tapit-replies/1/tapit.apk',
      10 * 1024 * 1024,
      () => true,
      async (q) => {
        if (q.offset === 0) {
          return { version: 'v1', name: 'tapit.apk', size: 1_500_000, offset: 1_048_576, done: false }
        }
        assert.equal(q.version, 'v1')
        return { version: 'v1', name: 'tapit.apk', size: 1_500_000, offset: 1_500_000, done: true, ...override }
      },
      (bytes, total) => progress.push([bytes, total]),
    )
  assert.equal(await run(), 1_500_000)
  assert.deepEqual(progress, [
    [1_048_576, 1_500_000],
    [1_500_000, 1_500_000],
  ])
  for (const bad of [
    { version: 'v2' },
    { name: 'other.apk' },
    { size: 2_000_000 },
    { offset: 1_048_576 },
    { file_error: 'file_unavailable' },
  ])
    await assert.rejects(run(bad))
})

test('Windows links keep their drive and recover the matching download name', () => {
  const ref = {id:'win',uri:'D:\\repo\\src\\sample.ts#L3'}
  const [block] = parseAssistant('[src](' + ref.uri + ')')
  assert(block.kind === 'text')
  const link=block.spans[0]?.local
  assert.ok(link)
  assert.equal(fileName(link), 'sample.ts')
  assert.equal(fileTarget({files:[ref]},link).ref, ref)
  assert.equal(fileName('file:///C:/data/my%20file.txt'), 'my file.txt')
})

test('download window adapts after slow and fast batches without limiting total size', () => {
  assert.equal(downloadWindow(128*1024,2000),32*1024)
  assert.equal(downloadWindow(128*1024,100),512*1024)
  assert.equal(downloadWindow(1024*1024,1),1024*1024)
})
