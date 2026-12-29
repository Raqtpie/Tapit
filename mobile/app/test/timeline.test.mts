import assert from 'node:assert/strict'
import { test } from 'node:test'
import type { TurnStep } from '../src/data/telemetry.ts'
import { setLanguage, t } from '../src/i18n.ts'
import { activeStep, presentStep, stepDuration, timelinePhase, timelineSummary, timelineTitle, visibleSteps } from '../src/ui/timelinePresentation.ts'

const read: TurnStep = {
  session_id: 's', turn_id: 't', step_id: 'one', sequence: 1,
  type: 'tool', tool: 'read', summary: 'Chat.tsx', status: 'running',
}

test('turn indicators describe the turn, independent of timing and individual command outcomes', ctx => {
  ctx.after(() => setLanguage('zh'))
  const commands = Array.from({ length: 10 }, (_, i): TurnStep => ({
    ...read, step_id: String(i), sequence: i + 1, tool: 'command', status: 'completed',
  }))
  const reply = { step: 3, role: 'assistant' as const, text: 'done', duration_ms: 133000 }
  assert.equal(timelineSummary('completed', [], t), '已完成')
  assert.equal(timelineSummary('completed', commands, t), '已完成 · 已运行 10 条命令')
  assert.equal(timelineSummary('completed', commands, t, reply), '已完成 · 已运行 10 条命令 · 用时 2 分 13 秒')
  assert.equal(timelineSummary('cancelled', commands, t, reply), '已中断 · 已运行 10 条命令')
  assert.equal(timelineSummary('failed', [], t, reply), '未完成')
  assert.equal(timelineSummary('running', [], t), '')
  assert.equal(timelineSummary(undefined, [], t), '')
  setLanguage('en')
  assert.equal(timelineSummary('completed', commands, t, reply), 'Complete · Ran 10 commands · 2m 13s')
})

test('running requires a live connection, and expired approvals are treated as interrupted', () => {
  for (const phase of ['running', 'completed', 'failed', 'cancelled'] as const) {
    assert.equal(timelinePhase(phase, true, false, false), phase)
    assert.equal(timelinePhase(phase, true, true, false), undefined)
  }
  for (const phase of ['pending', 'unknown', 'waiting'] as const)
    assert.equal(timelinePhase(phase, true, false, false), undefined)
  assert.equal(timelinePhase('running', false, false, false), undefined)
  assert.equal(timelinePhase('completed', true, false, true), 'cancelled')
})

test('timeline localizes tool targets and never prints the tool ID as an operation', (ctx) => {
  ctx.after(() => setLanguage('zh'))
  assert.equal(presentStep(read, t).label, '正在读取 Chat.tsx…')
  assert.equal(presentStep({ ...read, status: 'completed' }, t).label, '已读取 Chat.tsx')
  assert.equal(presentStep({ ...read, summary: undefined }, t).label, '正在读取文件…')
  assert.equal(presentStep({ ...read, tool: 'edit', status: 'cancelled' }, t).label, '已取消修改文件 · Chat.tsx')
  for (const tool of ['read_file', 'edit_file', '__proto__', 'toString']) {
    assert.equal(presentStep({ ...read, tool }, t).label, '正在执行 Chat.tsx…')
  }
  setLanguage('en')
  assert.equal(presentStep(read, t).label, 'Reading Chat.tsx…')
  assert.equal(presentStep({ ...read, status: 'completed' }, t).label, 'Read Chat.tsx')
  assert.equal(presentStep({ ...read, summary: undefined, status: 'failed' }, t).label, 'File read failed')
})

test('legacy step details preserve literal public summary text', () => {
  const summary = 'Reviewed $& {target} $t(nav.home)\nChecking next file'
  const event = {
    ...read, type: 'summary', tool: undefined, summary, status: 'completed',
    privateInput: 'never show', internal: { tag: 'private' },
  } as const
  assert.deepEqual(presentStep(event, t), { label: '过程摘要', detail: summary, duration: '' })
  const command = { ...read, tool: 'command', status: 'failed', summary: 'check\n1 test failed\nretry manually' } as const
  assert.deepEqual(presentStep(command, t), {
    label: '运行命令失败 · check', detail: '1 test failed\nretry manually', duration: '',
  })
  assert.equal(presentStep({ ...command, summary: 'check' }, t).detail, '')
  assert.equal(presentStep({ ...read, summary: '$t(nav.home) {target} $&' }, t).label,
    '正在读取 $t(nav.home) {target} $&…')
})

test('command labels and output come from separate fields, even with no summary', (ctx) => {
  ctx.after(() => setLanguage('zh'))
  const command = {
    ...read, tool: 'command', status: 'completed', summary: undefined,
    command: 'echo probe', output: 'probe',
  } as const
  assert.deepEqual(presentStep(command, t), {
    label: '已运行 echo probe', command: 'echo probe', detail: 'probe', duration: '',
  })
  const commands = [1, 2, 3].map(i => ({ ...command, sequence: i, step_id: String(i), command: 'echo ' + i }))
  assert.equal(timelineTitle(commands, t), '已运行 3 条命令')
  setLanguage('en')
  assert.equal(timelineTitle(commands, t), 'Ran 3 commands')
  assert.equal(timelineTitle([command], t), 'Ran echo probe')
  assert.equal(timelineTitle([command, { ...command, status: 'failed' }], t), 'Command failed · echo probe')
  assert.equal(timelineTitle([command, { ...command, status: 'running' }], t), 'Running echo probe…')
  assert.deepEqual(presentStep({ ...command, output: undefined }, t), {
    label: 'Ran echo probe', command: 'echo probe', detail: '', duration: '',
  })
  assert.equal(presentStep({ ...command, output: undefined, truncated: true }, t).truncated, true)
  assert.deepEqual(presentStep({ ...command, command: undefined }, t), {
    label: 'Command complete', detail: 'probe', duration: '',
  })
})

test('read excerpts preserve line ranges, indentation and truncation exactly as reported', () => {
  const summary = 'mobile/src/session/sync.ts （L58–78）'
  const output = '  function sync() {\n\treturn "$t(nav.home)"\n\n  }\n'
  const step = { ...read, summary, output, truncated: true, status: 'completed' } as const
  assert.deepEqual(presentStep(step, t), {
    label: '已读取 ' + summary, detail: output, duration: '', truncated: true,
  })
  assert.equal(presentStep({ ...step, summary: 'mobile/src/session/sync.ts:58-78' }, t).label, '已读取 ' + summary)
  assert.equal(presentStep({ ...step, summary: 'sync.ts:58' }, t).label, '已读取 sync.ts （L58）')
  const excerpt = ' '.repeat(20) + 'x'.repeat(4000)
  assert.deepEqual(presentStep({ ...step, output: excerpt, truncated: false, summary: 'sync.ts' }, t),
    { label: '已读取 sync.ts', detail: excerpt, duration: '' })
  assert.deepEqual(presentStep({ ...step, output: ' \n ', command: 'ignored' }, t),
    { label: '已读取 ' + summary, detail: '', duration: '' })
})

test('unrelated tools and public summaries cannot display command or excerpt fields', () => {
  const extra = { command: 'ignored command', output: 'ignored output', truncated: true }
  for (const tool of ['write', 'edit', 'search', 'web', 'agent', 'other']) {
    const step = { ...read, tool }
    assert.deepEqual(presentStep({ ...step, ...extra }, t), presentStep(step, t))
  }
  const summary = { ...read, tool: undefined, type: 'summary', summary: 'A short update' } as const
  assert.deepEqual(presentStep({ ...summary, ...extra }, t), presentStep(summary, t))
})

test('compact step times preserve a measured zero but never invent missing elapsed time', () => {
  for (const value of [undefined, NaN, -1, 2.4, Infinity, Number.MAX_SAFE_INTEGER + 1]) {
    assert.equal(stepDuration(value, t), '')
  }
  for (const [ms, expected] of [
    [0, '0ms'], [90, '90ms'], [999, '999ms'], [1000, '1s'], [1400, '1.4s'],
    [10200, '10.2s'], [59999, '59.9s'], [60000, '1m'], [68000, '1m 8s'],
  ] as const) {
    assert.equal(presentStep({ ...read, duration_ms: ms }, t).duration, expected)
  }
})

test('a collapsed title uses public observations without inferring a command or change count', () => {
  const edited = { ...read, tool: 'edit', status: 'completed' } as const
  const command = { ...read, step_id: 'two', sequence: 2, tool: 'command', summary: undefined }
  const later = { ...edited, step_id: 'three', sequence: 3, summary: 'Later.ts' }
  assert.equal(timelineTitle([], t), '')
  assert.equal(timelineTitle([edited, { ...read, sequence: 2, summary: 'Session.ts' }], t),
    '已修改 Chat.tsx · 正在读取 Session.ts…')
  assert.equal(timelineTitle([command], t), '正在运行命令…')
  assert.equal(timelineTitle([edited, command, later], t), '已修改 Chat.tsx · 正在运行命令…')
  assert.equal(timelineTitle([edited, { ...command, status: 'failed' }], t), '运行命令失败')
  assert.equal(timelineTitle([{ ...edited, type: 'summary', tool: undefined, summary: 'First\nline' }], t),
    'First line')
})

test('the live bar follows the latest still-running operation, including parallel completion', () => {
  const latest = { ...read, step_id: 'two', sequence: 2, tool: 'command', summary: 'go test' }
  const completed = { ...read, step_id: 'three', sequence: 3, status: 'completed' } as const
  const snapshot = Object.freeze([read, latest, completed])
  assert.equal(visibleSteps(snapshot, true), snapshot)
  assert.equal(activeStep(snapshot), latest)
  assert.equal(activeStep([read, { ...latest, status: 'completed' }, completed]), read)
  assert.deepEqual(visibleSteps(snapshot, false), [completed])
  assert.equal(activeStep(visibleSteps(snapshot, false)), undefined)
  assert.equal(activeStep([completed]), undefined)
  assert.equal(activeStep([]), undefined)
  assert.equal(visibleSteps(undefined, true), undefined)
  assert.equal(visibleSteps(undefined, false), undefined)
})
