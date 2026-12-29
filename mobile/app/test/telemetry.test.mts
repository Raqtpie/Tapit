import assert from 'node:assert/strict'
import { test, type TestContext } from 'node:test'
import { Client, type Json, type Room } from '../src/data/client.ts'

const tick = () => new Promise<void>(resolve => setImmediate(resolve))
const frame = (type: string, body: Json) => ({ type, body })
const unavailable = frame('session.result', { accepted: false, code: 'not_available' })
const capabilities = ['session.step', 'session.context', 'session.changes']
const file = (path: string) => ({ path, kind: 'update' })
const step = (session_id: string, turn_id: string, status = 'running') => ({
  session_id, turn_id, step_id: 'tool', sequence: 1, type: 'tool', tool: 'read', summary: 'a.ts', status,
})
const files = (body: Json) => frame('session.changes', { session_id: 's', ...body })

async function setup(ctx: TestContext, features = capabilities, agent = 'agy') {
  ctx.mock.timers.enable({ apis: ['Date', 'setTimeout', 'setInterval'], now: 100000 })
  const agents = [{
    name: agent, available: true,
    capabilities: ['session.list', 'session.history', 'session.read', 'message.send', ...features],
  }]
  const state = {
    turn: 't', phase: 'completed', text: '', used: 78, scope: 'workspace', next: 'page2',
    override: undefined as ((cmd: any) => Json | Promise<Json> | undefined) | undefined,
  }
  const requests: any[] = []
  const persisted: Json[] = []
  const c = new Client({
    async call(cmd: any) {
      if (cmd.op === 'list') return {
        devices: ['A', 'B'].map(device => ({ device, name: device, pin: 'test', relay: '' })),
      }
      if (cmd.op === 'open') return { handle: cmd.device, snapshot: { agents } }
      if (cmd.op === 'metadata') persisted.push(cmd)
      if (cmd.op !== 'request') return {}
      if (cmd.type === 'session.list') return frame('session.snapshot', {
        agent, projects: [{ id: 'p', name: 'Project' }],
        sessions: ['s', 'other'].map(id => ({ id, project: 'p', title: id })),
      })
      const { session_id, turn_id, scope, cursor } = cmd.body
      if (cmd.type === 'session.history') return frame('session.page', { session_id, entries: [] })
      if (cmd.type === 'session.read') return frame('message.delta', {
        session_id, turn_id: state.turn, step: 1, offset: state.text.length, text: state.text,
        reset: true, state: state.phase, final: state.phase !== 'running',
      })
      if (cmd.type === 'message.send') return frame('session.result', { accepted: true, code: 'submitted' })
      requests.push(cmd)
      const custom = state.override?.(cmd)
      if (custom) return custom
      if (cmd.type === 'session.steps.read') return frame('session.steps', {
        session_id, turn_id, steps: [
          { ...step(session_id, turn_id, state.phase), input: 'private args' },
          { session_id, turn_id, step_id: 'summary', sequence: 3, type: 'summary', summary: 'Public', status: 'completed', duration_ms: 0 },
        ],
      })
      if (cmd.type === 'session.context.read') return frame('session.context', {
        session_id, used_tokens: state.used, source: 'private trace',
      })
      if (cmd.type === 'session.changes.read') return frame('session.changes', {
        session_id, ...(turn_id && { turn_id }), scope: scope === 'branch' ? state.scope : scope,
        branch: 'work/new',
        files: scope === 'turn'
          ? [{ ...file('src/a.ts'), add: 0, del: 1, diff: '-old', truncated: true, raw: 'private diff metadata' }]
          : cursor ? [file('src/b.ts')] : [{ ...file('src/a.ts'), diff: '' }],
        ...(scope !== 'turn' && !cursor && state.next && { next: state.next }),
      })
      return unavailable
    },
  })
  ctx.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  async function open(room = r) {
    c.open(room)
    await tick()
  }
  return { c, r, open, state, requests, persisted }
}

test('foreground steps, exact token observations and actual diff scopes only update the transcript', async ctx => {
  const { c, r, open, requests, persisted, state } = await setup(ctx)
  await open()
  assert.deepEqual(requests.map(q => [q.agent, q.type, q.body]), [
    ['agy', 'session.steps.read', { session_id: 's', turn_id: 't' }],
    ['agy', 'session.context.read', { session_id: 's' }],
    ['agy', 'session.changes.read', { session_id: 's', scope: 'turn', turn_id: 't' }],
    ['agy', 'session.changes.read', { session_id: 's', scope: 'branch' }],
  ])
  const before = c.store.getState()
  assert.equal(before.transcript?.steps, r.steps)
  assert.equal(before.transcript?.context, r.context)
  assert.equal(before.transcript?.changes, r.changes)
  assert.deepEqual(r.steps?.[0], step('s', 't', 'completed'))
  assert.equal(r.steps?.[1].duration_ms, 0)
  assert.deepEqual(r.context, { used_tokens: 78 })
  assert.deepEqual(r.changes?.turn?.files, [{ ...file('src/a.ts'), add: 0, del: 1, diff: '-old', truncated: true }])
  assert.deepEqual(r.changes?.workspace?.files, [{ ...file('src/a.ts'), diff: '' }])
  assert.equal(r.changes?.branch, undefined)
  assert.doesNotMatch(JSON.stringify([r.steps, r.context, r.changes]), /private/)
  assert.doesNotMatch(JSON.stringify(persisted), /used_tokens|a\.ts|Public|private/)
  c.refreshTelemetry(r, true)
  await tick()
  assert.equal(c.store.getState().transcript, before.transcript)
  state.used = 0
  c.refreshTelemetry(r, true)
  await tick()
  assert.deepEqual(r.context, { used_tokens: 0 })
  const after = c.store.getState()
  assert.notEqual(after.transcript, before.transcript)
  assert.equal(after.route, before.route)
  assert.equal(after.workspace, before.workspace)
  assert.equal(after.draft, before.draft)
})

test('old agents do not get telemetry requests, and idle is not a real turn', async ctx => {
  const { c, r, requests, open, state } = await setup(ctx, ['session.timing'], 'cc')
  await open()
  await c.loadChanges(r, 'turn')
  c.refreshTelemetry(r, true)
  assert.deepEqual(requests, [])
  c.groups[0].capabilities.push(...capabilities)
  state.phase = 'completed'
  state.turn = 'idle'
  await c.read(r)
  await tick()
  assert.deepEqual(requests.map(q => q.body), [{ session_id: 's' }, { session_id: 's', scope: 'branch' }])
  assert.equal(r.steps, undefined)
  assert.equal(r.changes?.turn, undefined)
  assert.equal(r.changes?.workspace?.scope, 'workspace')
})

test('the client never awaits a stalled step poll for text or accepts its stale status after completion', async ctx => {
  const { c, r, state, requests, open } = await setup(ctx, capabilities, 'codex')
  state.phase = 'running'
  const gate = Promise.withResolvers<Json>()
  state.override = () => gate.promise
  await open()
  state.text = 'First visible text'
  for (let i = 0; i < 3; ++i) {
    c.refreshTelemetry(r, true)
    await c.read(r)
  }
  assert.equal(r.live, state.text)
  assert.equal(requests.length, 1)
  state.override = undefined
  state.phase = 'completed'
  await c.read(r)
  await tick()
  assert.equal(r.steps?.[0].status, 'completed')
  gate.resolve(frame('session.steps', { session_id: 's', turn_id: 't', steps: [step('s', 't')] }))
  await tick()
  assert.equal(r.steps?.[0].status, 'completed')
  assert.equal(requests.length, 5)
  await c.read(r)
  assert.equal(requests.length, 5)
  assert.equal(r.steps?.[0].turn_id, 't')
  r.draft = 'next'
  await c.send(r)
  assert.equal(r.phase, 'waiting')
  assert.equal(r.turn, 't')
  assert.equal(r.steps, undefined)
  assert.equal(r.context, undefined)
  assert.equal(r.changes, undefined)
  state.turn = 'new-turn'
  state.phase = 'running'
  await c.read(r)
  await tick()
  assert.equal(r.steps?.[0].turn_id, 'new-turn')
  assert.equal(r.changes, undefined)
  state.phase = 'completed'
  await c.read(r)
  await tick()
  assert.equal(r.changes?.turn?.turn_id, 'new-turn')
})

test('stream telemetry is throttled even without text and spends at most one regular RPC per tick', async ctx => {
  const { c, r, state, requests, open } = await setup(ctx)
  state.phase = 'running'
  await open()
  requests.length = 0
  state.text = ''
  for (const now of [100010, 100120, 100230, 100340, 100450]) {
    ctx.mock.timers.setTime(now)
    await c.read(r)
  }
  assert.equal(requests.length, 0)
  ctx.mock.timers.setTime(100550)
  await c.read(r)
  await tick()
  assert.deepEqual(requests.map(q => q.type), ['session.steps.read'])
  for (let i = 1; i <= 5; i++) {
    ctx.mock.timers.setTime(100550 + i * 750)
    await c.read(r)
    await tick()
    assert.equal(requests.length, i + 1)
  }
  assert.deepEqual(requests.map(q => q.body.scope ?? q.type), [
    'session.steps.read', 'session.context.read', 'session.steps.read', 'turn', 'session.steps.read', 'branch',
  ])
})

test('live text defers background Git and context, then a pause lets each scope catch up', async ctx => {
  const { c, r, open, state, requests } = await setup(ctx)
  state.phase = 'running'
  await open()
  for (let i = 1; i <= 100; i++) {
    ctx.mock.timers.setTime(100000 + i * 120)
    state.text += '字'
    await c.read(r, i === 50)
  }
  assert.ok(requests.length > 1)
  assert.ok(requests.every(q => q.type === 'session.steps.read'))
  assert.equal(r.changes, undefined)
  for (let i = 1; i <= 14; i++) {
    ctx.mock.timers.setTime(112000 + i * 120)
    await c.read(r)
    await tick()
    if (i < 10) assert.equal(r.context, undefined)
  }
  assert.deepEqual(r.context, { used_tokens: 78 })
  assert.equal(r.changes?.turn?.scope, 'turn')
  assert.equal(r.changes?.workspace?.scope, 'workspace')
  assert.equal(r.live, state.text)
})

test('new sessions, visits, connections and capability changes cannot inherit telemetry', async ctx => {
  const { c, r, open, state, requests } = await setup(ctx)
  await open()
  const gate = Promise.withResolvers<Json>()
  state.override = q => q.type === 'session.context.read' ? gate.promise : undefined
  c.refreshTelemetry(r, true)
  await tick()
  c.setForeground(false)
  assert.deepEqual([r.steps, r.context, r.changes], [undefined, undefined, undefined])
  state.override = undefined
  state.used = 99
  c.setForeground(true)
  await tick()
  gate.resolve(frame('session.context', { session_id: 's', used_tokens: 43, limit_tokens: 500 }))
  await tick()
  assert.deepEqual(r.context, { used_tokens: 99 })
  c.groups[0].capabilities = c.groups[0].capabilities.filter(k => k !== 'session.changes')
  c.emit()
  assert.equal(r.changes, undefined)
  assert.equal(r.steps?.length, 2)
  const count = requests.length
  await c.loadChanges(r, 'branch')
  assert.equal(requests.length, count)
  await open(c.all[1])
  assert.deepEqual([r.steps, r.context, r.changes], [undefined, undefined, undefined])
  assert.equal(c.active?.steps?.[0].session_id, 'other')
  await c.select(c.desktops[1])
  await open(c.all[0])
  assert.notEqual(c.active, r)
  const after = requests.length
  await c.loadChanges(r, 'turn')
  c.refreshTelemetry(r, true)
  assert.equal(requests.length, after)
  assert.equal(requests.at(-1).handle, 'B')
})

test('workspace fallback is explicit, deduplicated and retained across an identical first page', async ctx => {
  const { c, r, open, requests, state } = await setup(ctx, ['session.changes'])
  await open()
  const changes = r.changes!
  const first = changes.workspace!
  await c.loadChanges(r, 'branch', true)
  assert.equal(requests.length, 2)
  await Promise.all([c.loadChanges(r, 'workspace', true), c.loadChanges(r, 'workspace', true)])
  assert.equal(requests.length, 3)
  assert.deepEqual(requests[2].body, { session_id: 's', scope: 'workspace', cursor: 'page2' })
  assert.notEqual(r.changes, changes)
  assert.equal(r.changes?.turn, changes.turn)
  assert.equal(first.files.length, 1)
  const full = r.changes?.workspace
  assert.deepEqual(full?.files.map(f => f.path), ['src/a.ts', 'src/b.ts'])
  assert.equal(full?.next, undefined)
  assert.equal(full?.files[1].diff, undefined)
  await c.loadChanges(r, 'branch')
  assert.equal(r.changes?.workspace, full)
  state.scope = 'branch'
  await c.loadChanges(r, 'branch')
  assert.equal(r.changes?.workspace, undefined)
  assert.equal(r.changes?.branch?.scope, 'branch')
  assert.equal(r.changes?.branch?.files.length, 1)
  state.scope = 'workspace'
  await c.loadChanges(r, 'branch')
  assert.equal(r.changes?.branch, undefined)
  assert.equal(r.changes?.workspace?.scope, 'workspace')
})

test('paging during a head check waits for that exact snapshot, and a stale cursor triggers a fresh head', async ctx => {
  const { c, r, state, requests, open } = await setup(ctx, ['session.changes'])
  await open()
  const gate = Promise.withResolvers<Json>()
  state.override = q => q.body.cursor ? undefined : gate.promise
  const head = c.loadChanges(r, 'branch')
  const first = c.loadChanges(r, 'workspace', true)
  const second = c.loadChanges(r, 'workspace', true)
  gate.resolve(files({
    scope: 'workspace', branch: 'work/new', files: [{ ...file('src/a.ts'), diff: '' }], next: 'page2',
  }))
  await Promise.all([head, first, second])
  assert.equal(requests.filter(q => q.body.cursor).length, 1)
  assert.equal(r.changes?.workspace?.files.length, 2)
  state.override = undefined
  state.next = 'obsolete'
  await c.loadChanges(r, 'branch')
  state.override = () => unavailable
  await c.loadChanges(r, 'workspace', true)
  assert.equal(requests.at(-1).body.cursor, 'obsolete')
  state.override = undefined
  state.next = 'replacement'
  c.refreshTelemetry(r)
  await tick()
  assert.deepEqual(requests.at(-1).body, { session_id: 's', scope: 'branch' })
  assert.equal(r.changes?.workspace?.next, 'replacement')
})

test('a new first page supersedes an old cursor and pages cannot change scope, branch or repeat files', async ctx => {
  const { c, r, open, state } = await setup(ctx, ['session.changes'])
  state.scope = 'branch'
  await open()
  const original = r.changes?.branch
  const page = { scope: 'branch', branch: 'work/new', files: [file('second.ts')], next: 'page3' }
  for (const bad of [
    { session_id: 'other' }, { turn_id: 't' }, { scope: 'workspace' }, { branch: 'main' },
    { next: 'page2' }, { files: [file('src/a.ts')] }, { files: [] },
  ]) {
    state.override = () => files({ ...page, ...bad })
    await c.loadChanges(r, 'branch', true)
    assert.equal(r.changes?.branch, original)
    assert.equal(r.changes?.workspace, undefined)
  }
  state.override = () => files(page)
  await c.loadChanges(r, 'branch', true)
  const second = r.changes?.branch
  assert.equal(second?.files.length, 2)
  state.override = () => files({ ...page, files: [file('third.ts')], next: 'page2' })
  await c.loadChanges(r, 'branch', true)
  assert.equal(r.changes?.branch, second)
  const gate = Promise.withResolvers<Json>()
  state.override = () => gate.promise
  const late = c.loadChanges(r, 'branch', true)
  state.override = () => files({ ...page, files: [file('new-head.ts')], next: 'new-cursor' })
  await c.loadChanges(r, 'branch')
  gate.resolve(files({ ...page, files: [file('late.ts')], next: 'page4' }))
  await late
  assert.deepEqual(r.changes?.branch?.files.map(f => f.path), ['new-head.ts'])
  assert.equal(r.changes?.branch?.next, 'new-cursor')
})

test('turn pages keep their original turn and stale replies never enter a later turn or a reopened room', async ctx => {
  const { c, r, open, state, requests } = await setup(ctx, ['session.changes'])
  const first = { scope: 'turn', turn_id: 't', files: [file('first.ts')], next: 'turn-page' }
  state.override = q => q.body.scope === 'turn' ? files(first) : unavailable
  await open()
  assert.equal(r.changes?.workspace, undefined)
  state.override = () => files({ ...first, turn_id: 'different', files: [file('wrong.ts')], next: 'x' })
  await c.loadChanges(r, 'turn', true)
  assert.deepEqual(requests.at(-1).body, { session_id: 's', scope: 'turn', turn_id: 't', cursor: 'turn-page' })
  assert.deepEqual(r.changes?.turn?.files.map(f => f.path), ['first.ts'])
  for (const switchRoom of [false, true]) {
    const gate = Promise.withResolvers<Json>()
    state.override = () => gate.promise
    const late = c.loadChanges(r, 'turn', true)
    state.override = q => q.body.scope === 'turn' ? files({ ...first, turn_id: state.turn }) : unavailable
    if (switchRoom) {
      c.back()
      await open()
    } else {
      state.turn = 't2'
      await c.read(r)
      await tick()
    }
    const fresh = r.changes
    gate.resolve(files({ scope: 'turn', turn_id: switchRoom ? 't2' : 't', files: [file('late.ts')] }))
    await late
    assert.equal(r.changes, fresh)
    assert.equal(r.changes?.turn?.turn_id, 't2')
    assert.deepEqual(r.changes?.turn?.files.map(f => f.path), ['first.ts'])
  }
})

test('malformed, private, cross-session and unavailable fields never create placeholder telemetry', async ctx => {
  const { c, r, open, state } = await setup(ctx)
  state.override = () => unavailable
  await open()
  const s = step('s', 't')
  const safeSteps = { session_id: 's', turn_id: 't', steps: [s] }
  const malformed = [
    frame('session.steps', { ...safeSteps, session_id: 'other' }),
    frame('session.steps', { ...safeSteps, turn_id: 'another' }),
    ...[
      { session_id: 'other' }, { turn_id: 'wrong' }, { type: 'reasoning' }, { tool: 'read_file' },
      { tool: 'text', type: 'summary' }, { type: 'summary', tool: undefined, summary: '' },
      { sequence: 0 }, { duration_ms: -1 }, { status: 'allowed' }, { summary: '字'.repeat(161) },
      { summary: '/private/sample.ts' }, { summary: 'C:\\sample' },
      { summary: 'name\u202esuffix' },
    ].map(patch => frame('session.steps', { ...safeSteps, steps: [{ ...s, ...patch }] })),
    frame('session.steps', { ...safeSteps, steps: [s, { ...s, sequence: 2 }] }),
    frame('session.steps', { ...safeSteps, steps: [s, { ...s, step_id: 'other' }] }),
    ...[{}, { session_id: 'other', used_tokens: 5 }, { used_tokens: -1 }, { used_tokens: 1.5 },
      { used_tokens: 4, limit_tokens: 0 }, { used_tokens: Number.MAX_SAFE_INTEGER + 1 },
    ].map(patch => frame('session.context', { session_id: 's', ...patch })),
    ...[
      { path: '/private/sample' }, { path: 'a/../b' }, { path: 'C:\\test' }, { path: 'a//b' },
      { path: 'b\u202ec' }, { truncated: true }, { kind: 'unknown' }, { add: -1 }, { del: 2.5 },
    ].map(patch => files({ scope: 'branch', files: [{ ...file('a.ts'), ...patch }] })),
    files({ scope: 'branch', branch: '/private/test', files: [file('a.ts')] }),
    files({ scope: 'turn', files: [file('missing-turn.ts')] }),
    files({ scope: 'branch', files: [file('a.ts'), file('a.ts')] }),
  ]
  for (const bad of malformed) {
    state.override = q => q.type === bad.type + '.read' ? bad : unavailable
    c.refreshTelemetry(r, true)
    await tick()
    assert.deepEqual([r.steps, r.context, r.changes], [undefined, undefined, undefined])
  }
  assert.equal(c.status, 'online')
  assert.equal(r.phase, 'completed')
  assert.equal(r.note, '')
})

function timeline(...rows: Json[]) {
  return frame('session.steps', {
    session_id: 's', turn_id: 't',
    steps: rows.map((row, i) => ({
      ...step('s', 't', 'completed'), sequence: i + 1, step_id: 'id' + i, summary: undefined, ...row,
    })),
  })
}

test('tool previews update the changed row only, and do not survive a scope change or enter metadata', async ctx => {
  const { c, r, open, persisted, state } = await setup(ctx, ['session.step'], 'codex')
  const cmd = { tool: 'command', command: 'go test ./...', output: 'PASS\n', truncated: true }
  const read = { tool: 'read', summary: 'src/例子.ts:3-7', output: '   hello\r\n\tworld\n', args: 'never show' }
  state.override = () => timeline(cmd, read)
  await open()
  const rows = r.steps!
  assert.equal(rows[0].command, cmd.command)
  assert.equal(rows[0].output, cmd.output)
  assert.equal(rows[0].truncated, true)
  assert.equal(rows[1].output, read.output)
  assert.ok(!('args' in rows[1]))
  const before = c.store.getState().transcript
  c.refreshTelemetry(r, true)
  await tick()
  assert.equal(c.store.getState().transcript, before)
  cmd.output = 'new output'
  c.refreshTelemetry(r, true)
  await tick()
  const changed = r.steps!
  assert.notEqual(changed, rows)
  assert.equal(rows[0].output, 'PASS\n')
  assert.equal(changed[0].output, cmd.output)
  assert.equal(changed[1], rows[1])
  cmd.truncated = false
  c.refreshTelemetry(r, true)
  await tick()
  assert.equal(r.steps?.[0].truncated, undefined)
  cmd.command = 'go test -race ./...'
  c.refreshTelemetry(r, true)
  await tick()
  assert.equal(r.steps?.[0].command, cmd.command)
  assert.doesNotMatch(JSON.stringify(persisted), /go test|hello|PASS|new output/)
  c.groups[0].capabilities = c.groups[0].capabilities.filter(k => k !== 'session.step')
  c.emit()
  assert.equal(r.steps, undefined)
  assert.equal(c.store.getState().transcript?.steps, undefined)
  await open(c.all[1])
  assert.equal(c.active?.steps, undefined)
})

test('invalid detail fields or read target shapes remove only those details, preserving the other rows', async ctx => {
  const { r, open, state } = await setup(ctx, ['session.step'], 'cc')
  const forbidden = [
    { type: 'summary', tool: undefined, summary: 'Public' },
    ...['write', 'edit', 'search', 'web', 'agent', 'other'].map(tool => ({ tool })),
    { tool: 'read', command: 'echo test', summary: 'a.ts' },
    ...[undefined, '', '/absolute.ts', 'c:\\file.ts', '../outside', 'src/../bad', '~/file.ts', 'src//file.ts',
      'a.ts:0', 'file:1-bad', 'app.ts:7-3',
      'a.ts:4294967296', 'unsafe\u2066.ts', '字'.repeat(161),
    ].map(summary => ({ tool: 'read', summary })),
    { tool: 'command', truncated: 'false' },
  ]
  state.override = () => timeline(
    ...forbidden.map(row => ({ output: 'rejected', truncated: true, ...row })),
    { tool: 'command', output: 'test result', command: undefined },
    { tool: 'read', summary: 'app.ts:3', output: 'line three' },
    { tool: 'command', truncated: true },
  )
  await open()
  assert.equal(r.steps?.length, forbidden.length + 3)
  for (const row of r.steps!.slice(0, forbidden.length)) {
    assert.equal(row.command, undefined)
    assert.equal(row.output, undefined)
    assert.equal(row.truncated, undefined)
    assert.equal(row.status, 'completed')
  }
  assert.equal(r.steps?.[0].summary, 'Public')
  assert.equal(r.steps?.at(-3)?.output, 'test result')
  assert.equal(r.steps?.at(-2)?.output, 'line three')
  assert.equal(r.steps?.at(-1)?.truncated, undefined)
})

test('controls, BiDi, broken Unicode or invalid field types never become tool details', async ctx => {
  const { r, state, open } = await setup(ctx, ['session.step'])
  const unsafe = [
    'x\u001b[32m', 'x\0y', 'x\ry', 'x\u2067y', 'x\u200by', 'x\u202ey', 'x\u061cy', 'x\ud800y',
    'x\u200fy', 'x\u2028y', '   ', null, { args: 'hidden' }, ['raw'],
  ]
  state.override = () => timeline(
    ...unsafe.map(command => ({ tool: 'command', command, output: 'echoed material', truncated: true })),
    ...unsafe.map(output => ({ tool: 'command', command: 'echo test', output })),
    ...unsafe.map(output => ({ tool: 'read', summary: 'src/test.ts', output })),
    { tool: 'command', command: 'npm run check', output: 'OK' },
  )
  await open()
  assert.equal(r.steps?.length, unsafe.length * 3 + 1)
  for (const [i, row] of r.steps!.slice(0, -1).entries()) {
    assert.equal(row.command, i >= unsafe.length && i < 2 * unsafe.length ? 'echo test' : undefined)
    assert.equal(row.output, undefined)
    assert.equal(row.truncated, undefined)
  }
  assert.equal(r.steps?.at(-1)?.output, 'OK')
})

test('Go-projected paths, logs, Git hashes and redacted lines survive unchanged within their turn', async ctx => {
  const { c, r, state, open } = await setup(ctx, ['session.step'])
  const sha = '0123456789abcdef'.repeat(2) + '01234567'
  const command = 'git log -1 ' + sha + ' -- src/auth/token.ts'
  const output = '[home]/project/src/auth/token.ts:123\nINFO token count 25\n[redacted]\ncommit ' + sha
  const summary = 'src/auth/token.ts:5-8'
  state.override = () => timeline(
    { tool: 'command', command, output, input: 'hidden' },
    { tool: 'read', summary, output, result: 'hidden' },
    { type: 'summary', tool: undefined, summary: 'Checked src/auth/token.ts, commit ' + sha, reasoning: 'hidden' },
  )
  await open()
  assert.equal(r.steps?.[0].command, command)
  assert.equal(r.steps?.[0].output, output)
  assert.equal(r.steps?.[1].summary, summary)
  assert.equal(r.steps?.[1].output, output)
  assert.equal(r.steps?.[2].summary, 'Checked src/auth/token.ts, commit ' + sha)
  assert.doesNotMatch(JSON.stringify(r.steps), /hidden/)
  for (const stale of [{ session_id: 'other' }, { turn_id: 't2' }]) {
    state.override = () => timeline({ ...stale, tool: 'command', command: 'echo other', output: 'other' })
    c.refreshTelemetry(r, true)
    await tick()
    assert.equal(r.steps, undefined)
  }
})

test('change pages preserve normal relative paths and 40-character Git hashes', async ctx => {
  const { r, state, open } = await setup(ctx, ['session.changes'])
  const sha = '0123456789abcdef'.repeat(2) + '01234567'
  const path = 'packages/cli/src/commands/history/readCommit.ts'
  const diff = '@@ -1 +1 @@\n-' + sha + '\n+src/auth/tokenizer.ts\n'
  state.override = q => files({
    scope: q.body.scope, turn_id: q.body.turn_id, files: [{ ...file(path), diff, raw: 'hidden' }],
  })
  await open()
  for (const scope of ['turn', 'branch'] as const)
    assert.deepEqual(r.changes?.[scope]?.files, [{ ...file(path), diff }])
})

for (const agent of ['cc', 'codex']) test(agent + ' live plan copies only bounded fields on the active turn', async ctx => {
  const { c, r, state, open } = await setup(ctx, ['session.step'], agent)
  state.phase = 'running'
  const item = { text: 'Inspect /tmp/project', state: 'in_progress' }
  const snapshot = (plan: unknown) => frame('session.steps', { session_id: 's', turn_id: 't', steps: [], plan })
  state.override = () => snapshot([{ ...item, raw: 'hidden' }])
  await open()
  assert.deepEqual(r.currentPlan, { turn: 't', items: [item] })
  for (const bad of [[{ ...item, text: '字'.repeat(241) }], [{ ...item, text: 'x\u202ey' }],
    [{ ...item, state: 'unknown' }], Array(25).fill(item), 'not an array']) {
    state.override = () => snapshot(bad)
    c.refreshTelemetry(r, true)
    await tick()
    assert.equal(r.currentPlan, undefined)
    assert.deepEqual(r.steps, [])
  }
})

test('detail limits use UTF-8 bytes and reserve the page for the most recent observations', async ctx => {
  const { c, r, state, open } = await setup(ctx, ['session.step'])
  const command = 'echo ' + '字'.repeat(339) + 'ab'
  const output = '例'.repeat(1365) + '.'
  state.override = () => timeline(
    { tool: 'command', command, output },
    { tool: 'command', command: command + '!', output },
    { tool: 'command', command, output: output + '!' },
  )
  await open()
  assert.equal(r.steps?.[0].command, command)
  assert.equal(r.steps?.[0].output, output)
  assert.equal(r.steps?.[1].command, undefined)
  assert.equal(r.steps?.[1].output, undefined)
  assert.equal(r.steps?.[2].command, command)
  assert.equal(r.steps?.[2].output, undefined)
  const bytes = (fields: Json) => Buffer.byteLength(JSON.stringify(fields).replace(/[<>&]/gu, '123456')) - 1
  const tail = { output: '<>&\n', truncated: true }
  const fill = 24576 - 4 * bytes({ command, output }) - bytes(tail)
  tail.output += 'x'.repeat(fill)
  state.override = () => timeline(
    { tool: 'command', command: 'x' },
    ...Array.from({ length: 4 }, () => ({ tool: 'command', command, output })),
    { tool: 'read', summary: 'sample.ts', ...tail },
  )
  c.refreshTelemetry(r, true)
  await tick()
  assert.equal(r.steps?.length, 6)
  assert.equal(r.steps?.[0].truncated, undefined)
  assert.equal(r.steps?.[0].command, undefined)
  assert.equal(r.steps?.[0].output, undefined)
  assert.equal(r.steps?.at(-1)?.output, tail.output)
  assert.equal(r.steps!.slice(1).reduce((n, { command, output, truncated }) =>
    n + bytes({ command, output, truncated }), 0), 24576)
})
