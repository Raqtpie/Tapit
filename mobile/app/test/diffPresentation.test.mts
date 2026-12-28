import assert from 'node:assert/strict'
import { test } from 'node:test'
import type { ChangedFile, ChangePage } from '../src/data/telemetry.ts'
import {
  changeBranch, changePages, changeTotals, contextUsage, diffItems, diffLines, fileCount, hasChanges,
} from '../src/ui/diffPresentation.ts'

const a: ChangedFile = { path: 'src/demo.ts', kind: 'update', diff: '@@ -4 +4 @@\n-a\n+b\n', add: 1, del: 1 }
const b: ChangedFile = { path: 'test/demo.ts', kind: 'add', diff: '@@ -0,0 +1 @@\n+test', truncated: true, add: 1, del: 0 }
const turn: ChangePage = { session_id: 's', scope: 'turn', turn_id: 't', files: [a] }
const branch: ChangePage = { session_id: 's', scope: 'branch', branch: 'feature/demo', files: [a, b] }
const workspace: ChangePage = { session_id: 's', scope: 'workspace', files: [b] }
const room = { id: 's', turn: 't' }

test('no visible files hides the pill, stale session and turn snapshots never fill it', () => {
  assert.equal(hasChanges(room), false)
  assert.equal(hasChanges({ ...room, changes: { turn: { ...turn, files: [] } } }), false)
  assert.equal(hasChanges({ ...room, turn: 'new', changes: { turn } }), false)
  assert.equal(hasChanges({ ...room, changes: { branch: workspace } }), false)
  assert.equal(changeBranch({ ...room, id: 'other', changes: { branch } }), undefined)
  assert.equal(changePages({ ...room, id: 'other', changes: { branch } }).overview, undefined)
})

test('pill prefers this turn, overview prefers the branch and workspace stays distinct', () => {
  const both = { ...room, changes: { turn, branch } }
  assert.equal(changePages(both).pill, turn)
  assert.equal(changePages(both).overview, branch)
  assert.equal(changeBranch(both), 'feature/demo')
  const fallback = changePages({ ...room, changes: { turn, workspace } })
  assert.equal(fallback.pill, turn)
  assert.equal(fallback.overview, workspace)
  assert.equal(fallback.branch, undefined)
  assert.equal(changePages({ ...room, changes: { workspace } }).pill, workspace)
  assert.equal(changePages({ ...room, changes: { turn, branch: { ...branch, files: [] } } }).overview, turn)
  assert.equal(changePages({ ...room, changes: { branch, turn: { ...turn, files: [] } } }).pill, branch)
})

test('only complete pages and available counters contribute exact totals', () => {
  assert.deepEqual(changeTotals(branch), { add: 2, del: 1 })
  assert.deepEqual(changeTotals({ ...branch, files: [a, { ...b, del: undefined }] }), { add: 2, del: undefined })
  assert.deepEqual(changeTotals({ ...branch, files: [] }), {})
  assert.deepEqual(changeTotals({ ...branch, next: 'more' }), {})
  assert.equal(fileCount(branch), '2')
  assert.equal(fileCount({ ...branch, next: 'more' }), '2+')
  assert.equal(changeTotals({ ...branch, files: [a, { ...b, add: Number.MAX_SAFE_INTEGER }] }).add, undefined)
})

test('context bar requires an observed positive limit, zero usage stays real and overflow caps at 100%', () => {
  assert.equal(contextUsage(), undefined)
  assert.equal(contextUsage({ used_tokens: -1, limit_tokens: 200000 }), undefined)
  assert.deepEqual(contextUsage({ used_tokens: 30980 }), { used: '31K' })
  assert.deepEqual(contextUsage({ used_tokens: 7, limit_tokens: 0 }), { used: '7' })
  assert.deepEqual(contextUsage({ used_tokens: 0, limit_tokens: 200000 }), { used: '0', limit: '200K', percent: 0 })
  assert.deepEqual(contextUsage({ used_tokens: 750000, limit_tokens: 1000000 }), { used: '750K', limit: '1.0M', percent: 75 })
  assert.deepEqual(contextUsage({ used_tokens: 1200, limit_tokens: 900 }), { used: '1K', limit: '900', percent: 100 })
})

test('unified hunks skip file metadata, distinguish source and destination lines and count only proven gaps', () => {
  const lines = [
    'diff --git a/demo b/demo', 'index 111..222', '--- a/demo', '+++ b/demo',
    '@@ -44,3 +44,4 @@ function', ' start', '-before', '+after', '+  extra', ' end',
    '@@ -53 +54 @@', '---code', '+++code', '\\ No newline at end of file', '',
  ]
  assert.deepEqual(diffLines(lines.join('\r\n')), [
    { type: 'context', number: 44, text: 'start' },
    { type: 'del', number: 45, text: 'before' },
    { type: 'add', number: 45, text: 'after' },
    { type: 'add', number: 46, text: '  extra' },
    { type: 'context', number: 47, text: 'end' },
    { type: 'gap', count: 6 },
    { type: 'del', number: 53, text: '--code' },
    { type: 'add', number: 54, text: '++code' },
    { type: 'context', text: '\\ No newline at end of file' },
  ])
})

test('zero-length ranges use the adjacent line and preserve blank lines and tabs', () => {
  assert.deepEqual(diffLines('@@ -0,0 +1,2 @@\n+\n+\tx\n@@ -3 +4,0 @@\n-old\n'), [
    { type: 'add', number: 1, text: '' },
    { type: 'add', number: 2, text: '\tx' },
    { type: 'gap', count: 2 },
    { type: 'del', number: 3, text: 'old' },
  ])
})

test('missing, incomplete or inconsistent ranges cannot invent coordinates or unchanged spans', () => {
  assert.deepEqual(diffLines(''), [])
  assert.deepEqual(diffLines('+literal\n'), [{ type: 'context', text: '+literal' }])
  for (const diff of [
    '@@ -1,2 +1,2 @@\n line\n@@ -7 +7 @@\n tail',
    '@@ -1 +1 @@\n line\n@@ -7 +9 @@\n tail',
    '@@ -1 +1 @@\n line\n@@ -3',
  ]) assert.equal(diffLines(diff).some(row => row.type === 'gap'), false)
  const long = '字'.repeat(4096)
  assert.deepEqual(diffLines('@@ -0,0 +1 @@\n+' + long), [{ type: 'add', number: 1, text: long }])
})

test('sticky indexes follow full paths across collapse and append, metadata-only entries never expand', () => {
  const files = [a, b, { path: 'blob', kind: 'delete' }, { path: 'move', kind: 'rename', diff: '' }]
  const open = diffItems(files, new Set())
  assert.deepEqual(open.headers, [0, 3, 6, 7])
  assert.deepEqual(open.items[open.headers[1]], { type: 'header', file: b, expanded: true })
  assert.deepEqual(open.items[5], { type: 'truncated' })
  assert.deepEqual(open.items[6], { type: 'header', file: files[2], expanded: false })
  assert.deepEqual(open.items[7], { type: 'header', file: files[3], expanded: false })
  const compact = diffItems(files, new Set([a.path]))
  assert.deepEqual(compact.headers, [0, 1, 4, 5])
  assert.deepEqual(compact.items[1], { type: 'header', file: b, expanded: true })
  assert.equal(diffItems(files, new Set([b.path])).items.some(row => row.type === 'truncated'), false)
  assert.deepEqual(diffItems([a, b], new Set()).headers, open.headers.slice(0, 2))
})
