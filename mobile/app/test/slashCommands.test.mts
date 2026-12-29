import assert from 'node:assert/strict'
import { test, type TestContext } from 'node:test'
import { setImmediate as flush } from 'node:timers/promises'
import { Client, type Json } from '../src/data/client.ts'
import { pendingQueueAction } from '../src/data/approvalQueue.ts'
import { matchesCommand, parseSlash, validCommandArgs } from '../src/data/slashCommands.ts'
import { localCommands } from '../src/ui/commandPresentation.ts'

const frame = (type: string, body: Json) => ({ type, body })
const compact = { id: 'opaque-a', name: 'compact', source: 'builtin' }
const review = { id: 'opaque-b', name: 'review', source: 'skill', args: true, description: 'Review edits' }
const target = { session_id: 's', project: 'p' }
const catalog = (items: Json[] = [compact, review]) => frame('session.commands', { ...target, items })
const submitted = frame('session.result', { accepted: true, code: 'submitted' })
const receipt = (props: Json) => frame('session.command.result', { ...target, id: compact.id, ...props })

async function fixture(t: TestContext, name = 'codex') {
  t.mock.timers.enable({ apis: ['Date', 'setInterval', 'setTimeout'], now: Date.now() })
  const agent = { name, available: true, capabilities: [
    'agent.route', 'session.list', 'session.read', 'session.history', 'message.steer',
    'message.send', 'session.commands', 'session.start', 'session.rename',
  ] }
  const state = { turn: 'turn1', phase: 'completed' }
  const hooks: Record<string, (body: Json) => Json | Promise<Json>> = {}
  const calls: { type: string; body: Json; agent: string }[] = []
  const c = new Client({
    async call(cmd: any) {
      if (cmd.op === 'list') return { devices: [{ device: 'test' }] }
      if (cmd.op === 'open') return { handle: 'h', snapshot: { agents: [agent] } }
      if (cmd.op !== 'request') return {}
      const { type, body } = cmd
      calls.push(cmd)
      if (hooks[type]) return hooks[type](body)
      switch (type) {
        case 'device.hello': return frame('device.snapshot', { agents: [agent] })
        case 'session.list': return frame('session.snapshot', {
          agent: name, projects: [{ id: 'p', name: 'P', can_create: true }],
          sessions: ['s', 'other'].map(id => ({ id, title: id, project: 'p', can_rename: true })),
        })
        case 'session.history': return frame('session.page', { session_id: body.session_id, entries: [] })
        case 'session.read': return frame('message.delta', {
          session_id: body.session_id, turn_id: state.turn, step: 1, offset: 0, text: '', reset: true,
          state: state.phase, final: state.phase === 'completed',
        })
        case 'session.commands.read': return catalog()
        case 'session.command': return receipt({ id: body.id, text: 'Complete' })
        default: return submitted
      }
    },
  })
  t.after(() => c.dispose())
  await c.start()
  const [r, other] = c.all
  c.open(r)
  await flush()
  const { setDraft, keepCommandText } = c.store.getState().actions
  const draft = (text: string) => setDraft(r, text)
  const writes = () => calls.filter(x => ['session.command', 'session.start', 'message.send', 'message.steer'].includes(x.type))
  const svc = c.slashCommands
  const prepare = async () => {
    draft('/compact')
    const list = await svc.discover(r)
    assert.ok(list)
    const pending = svc.prepare(r, list.items[0])
    assert.ok(pending)
    return pending
  }
  return { c, r, other, svc, calls, draft, keepCommandText, hooks, writes, state, prepare }
}

test('only the command word is normalized and arguments stay tied to an exact match', () => {
  assert.deepEqual(parseSlash('／'), { query: '/', args: '' })
  assert.deepEqual(parseSlash('  ／ReVIew   文件 A\nB  '), { query: '/review', args: '文件 A\nB' })
  assert.equal(parseSlash('task /review'), undefined)
  assert.ok(matchesCommand(review, '/re', ''))
  assert.ok(matchesCommand(review, '/review', 'a'))
  assert.ok(!matchesCommand(review, '/re', 'a'))
  assert.ok(!matchesCommand(compact, '/compact', 'a'))
  assert.ok(!matchesCommand(compact, '/wrong', ''))
  assert.ok(validCommandArgs('🙂'.repeat(1024)))
  assert.ok(!validCommandArgs('🙂'.repeat(1025)))
  assert.ok(!validCommandArgs('a\u202eb'))
})

test('new drafts and rooms without command support have only supported local actions', async t => {
  const { c, r, svc, draft, writes, calls } = await fixture(t)
  draft('/')
  assert.deepEqual(localCommands(c, r, '/', '').map(([cmd]) => cmd), ['/new', '/sessions', '/details', '/status', '/rename'])
  assert.equal(localCommands(c, r, '/details', 'something').length, 0)
  const group = c.groups[0]
  group.capabilities = group.capabilities.filter(k => k !== 'agent.route')
  assert.equal(await svc.discover(r), undefined)
  group.capabilities.push('agent.route')
  group.capabilities = group.capabilities.filter(k => k !== 'session.commands')
  assert.equal(await svc.discover(r), undefined)
  c.newRoom(group, group.projects[0])
  const blank = c.active!
  assert.equal(blank.id, '')
  c.store.getState().actions.setDraft(blank, '／compact')
  assert.deepEqual(localCommands(c, blank, '/', '').map(([cmd]) => cmd), ['/sessions', '/details'])
  assert.equal(await svc.discover(blank), undefined)
  await c.send(blank)
  assert.equal(blank.draft, '／compact')
  assert.deepEqual(writes(), [])
  assert.ok(!calls.some(row => row.type === 'session.commands.read'))
})

test('Codex shortcuts follow project and session grants and do not write when filtering', async t => {
  const { c, r, draft, writes } = await fixture(t)
  const group = c.groups[0]
  group.capabilities.push('message.model', 'message.effort', 'session.archive')
  group.models = [{ id: 'm', name: 'Example', efforts: ['low', 'high'] }]
  c.thread(r)!.can_archive = true
  draft('/')
  const names = (query = '/') => localCommands(c, r, query, '').map(([name]) => name)
  assert.ok(names().includes('/reasoning'))
  assert.ok(!names().includes('/fast'))
  assert.deepEqual(names('/eff'), ['/effort'])
  assert.ok(names().includes('/archive'))
  group.capabilities = group.capabilities.filter(k => k !== 'session.start')
  r.phase = 'running'
  assert.ok(!names().includes('/new'))
  assert.ok(!names().includes('/archive'))
  assert.deepEqual(writes(), [])
})

test('a qualified plugin can be found by leaf and confirmed only by its full name', async t => {
  const { svc, hooks, r, draft, writes } = await fixture(t)
  const plugin = { name: 'pages:write-page', source: 'plugin', args: true, id: 'opaque' }
  hooks['session.commands.read'] = () => catalog([plugin])
  draft('/write')
  const list = await svc.discover(r)
  const cmd = list!.items[0]
  assert.ok(matchesCommand(cmd, '/write', ''))
  assert.equal(svc.prepare(r, cmd), undefined)
  assert.equal(r.draft, '/pages:write-page ')
  draft('/write-page demo')
  assert.equal(svc.prepare(r, cmd), undefined)
  draft('/pages:write-page demo')
  const pending = svc.prepare(r, cmd)!
  assert.equal(pending.args, 'demo')
  assert.deepEqual(writes(), [])
  assert.equal((await svc.confirm(r, pending)).state, 'done')
  assert.deepEqual(writes().map(q => q.body), [{ ...target, id: 'opaque', args: 'demo', confirmed: true }])
})

test('paths and unknown slash commands cannot send until explicitly kept as text', async t => {
  const { c, r, draft, keepCommandText, writes } = await fixture(t)
  const path = '/tmp/Two words/report'
  draft(path)
  assert.equal(c.store.getState().draft.slash, '/tmp/two')
  await c.send(r)
  const old = c.store.getState().draft
  draft('/wrong')
  draft(path)
  assert.equal(keepCommandText(r, old, r.version), false)
  assert.equal(keepCommandText(r, c.store.getState().draft, r.version - 1), false)
  await c.send(r)
  assert.equal(r.draft, path)
  assert.equal(keepCommandText(r, c.store.getState().draft, r.version), true)
  assert.equal(c.store.getState().draft.slash, '')
  assert.equal(r.draft, path)
  assert.deepEqual(writes(), [])
  draft(path + ' more')
  assert.equal(c.store.getState().draft.slash, '')
  draft('/changed')
  await c.send(r)
  assert.deepEqual(writes(), [])
  draft(path)
  assert.equal(keepCommandText(r, c.store.getState().draft, r.version), true)
  await c.send(r)
  assert.deepEqual(writes().map(row => [row.type, row.body.text]), [['message.send', path]])
})

for (const name of ['codex', 'cc', 'agy']) {
  test(name + ' command drafts cannot enter the queue or steer a turn, including a delayed save', async t => {
    const { c, r, draft, svc, writes } = await fixture(t, name)
    r.phase = 'pending'
    r.pending = { turn_id: r.turn, session_id: r.id } as any
    draft('save')
    const save = pendingQueueAction(c, r)!
    draft('／review demo')
    assert.equal(save(), false)
    assert.equal(pendingQueueAction(c, r), undefined)
    assert.equal(localCommands(c, r, '/', '').length, 0)
    r.phase = 'running'
    r.pending = undefined
    assert.equal(await svc.discover(r), undefined)
    assert.equal(c.canSteer(r), false)
    assert.equal(await c.steer(r), false)
    assert.equal(c.canEnqueue(r), false)
    c.enqueue(r)
    assert.deepEqual(r.queue, [])
    assert.deepEqual(writes(), [])
  })
}

test('discovery never leaks the draft, argument selection prefills, confirmation sends only the chosen ID', async t => {
  const { svc, draft, r, calls, writes } = await fixture(t)
  draft('／Re')
  const list = (await svc.discover(r))!
  const read = calls.find(row => row.type === 'session.commands.read')!
  assert.equal(read.agent, r.agent)
  assert.deepEqual(read.body, target)
  assert.equal(svc.prepare(r, { ...list.items[1] }), undefined)
  assert.equal(svc.prepare(r, list.items[1]), undefined)
  assert.equal(r.draft, '/review ')
  draft('／REVIEW   文件  A\nB')
  const request = svc.prepare(r, list.items[1])!
  assert.equal(request.args, '文件  A\nB')
  assert.deepEqual(writes(), [])
  const first = svc.confirm(r, request)
  assert.equal(r.action, 'session.command')
  assert.deepEqual(await svc.confirm(r, request), { state: 'stale' })
  assert.deepEqual(await first, { state: 'done', text: 'Complete', started: false })
  assert.deepEqual(writes().map(x => [x.type, x.agent, x.body]), [
    ['session.command', 'codex', { ...target, id: review.id, args: '文件  A\nB', confirmed: true }],
  ])
  assert.equal(r.draft, '')
  assert.equal(r.action, '')
  assert.deepEqual(r.history, [])
})

test('stale drafts, refreshed IDs, cancellation and a different visit invalidate confirmation', async t => {
  const { c, r, other, svc, draft, hooks, writes, prepare } = await fixture(t)
  const oldDraft = await prepare()
  draft('/other')
  draft('/compact')
  assert.equal((await svc.confirm(r, oldDraft)).state, 'stale')
  const cancelled = await prepare()
  svc.cancel(cancelled)
  assert.equal((await svc.confirm(r, cancelled)).state, 'stale')
  const staleID = await prepare()
  hooks['session.commands.read'] = () => catalog([{ ...compact, id: 'new' }])
  const refreshed = (await svc.discover(r))!
  assert.equal((await svc.confirm(r, staleID)).state, 'stale')
  assert.equal(svc.prepare(r, staleID.command), undefined)
  const otherRoom = svc.prepare(r, refreshed.items[0])!
  c.open(other)
  await flush()
  c.open(r)
  await flush()
  assert.equal((await svc.confirm(r, otherRoom)).state, 'stale')
  const lost = await prepare()
  c.groups[0].capabilities = c.groups[0].capabilities.filter(k => k !== 'session.commands')
  assert.equal((await svc.confirm(r, lost)).state, 'stale')
  assert.deepEqual(writes(), [])
})

test('late discovery, cross-project lists and invalid metadata never authorize a command', async t => {
  const { r, draft, svc, hooks } = await fixture(t)
  draft('/')
  const pending = Promise.withResolvers<Json>()
  hooks['session.commands.read'] = () => pending.promise
  const read = svc.discover(r)
  r.turn = 'turn2'
  pending.resolve(catalog())
  assert.equal(await read, undefined)
  for (const bad of [
    frame('session.commands', { ...target, project: 'wrong', items: [compact] }),
    catalog([compact, compact]), catalog([{ ...compact, name: '/name' }]),
    catalog([{ ...compact, source: '' }]), catalog([{ ...compact, id: '🙂'.repeat(65) }]),
    catalog([{ ...compact, description: 'bad\u202etext' }]), catalog([{ ...compact, args: 'no' }]),
  ]) {
    hooks['session.commands.read'] = () => bad
    assert.equal(await svc.discover(r), undefined)
  }
})

test('a started command follows the next turn without sending an outgoing chat message', async t => {
  const { r, svc, state, calls, hooks, writes, prepare } = await fixture(t)
  const request = await prepare()
  hooks['session.command'] = () => receipt({ started: true })
  const reads = () => calls.filter(x => x.type === 'session.read').length
  const before = reads()
  assert.equal((await svc.confirm(r, request)).state, 'done')
  assert.equal(r.phase, 'waiting')
  assert.equal(r.previousTurn, 'turn1')
  assert.equal(r.outgoing, undefined)
  assert.equal(r.draft, '')
  await flush()
  assert.equal(reads(), before + 1)
  state.turn = 'turn2'
  state.phase = 'running'
  t.mock.timers.tick(101)
  await flush()
  assert.equal(r.turn, 'turn2')
  assert.equal(r.phase, 'running')
  assert.equal(writes().length, 1)
})

for (const [reason, reply] of [
  ['denied', frame('session.result', { accepted: false, code: 'not_available' })],
  ['uncertain', frame('session.result', { accepted: false, code: 'rejected_or_unknown' })],
  ['wrong target', receipt({ text: 'wrong', project: 'other' })],
  ['wrong ID', receipt({ text: 'wrong', id: 'other' })],
  ['empty result', receipt({})],
  ['transport error', undefined],
] as const) {
  test(reason + ' leaves the draft intact, with no resend or fallback to message.send', async t => {
    const { c, r, svc, hooks, writes, prepare } = await fixture(t)
    const request = await prepare()
    hooks['session.command'] = () => { if (!reply) throw Error('lost'); return reply }
    const result = await svc.confirm(r, request)
    assert.equal(result.state, reason === 'denied' ? 'failed' : 'unknown')
    assert.equal(!!r.uncertain, reason !== 'denied')
    assert.equal(r.draft, '/compact')
    assert.equal(r.action, '')
    assert.equal((await svc.confirm(r, request)).state, 'stale')
    await c.send(r)
    assert.deepEqual(writes().map(x => x.type), ['session.command'])
  })
}

test('CLI, staged permissions, files and queued messages do not offer native actions', async t => {
  const { c, r, svc, calls, draft } = await fixture(t, 'cc')
  draft('/compact')
  assert.equal(svc.available(r), true)
  const group = c.groups[0]
  group.capabilities.push('session.origins')
  group.projects[0].origin = 'cli'
  assert.equal(await svc.discover(r), undefined)
  delete group.projects[0].origin
  r.nextPermission = { turn: r.turn, mode: 'plan', from: 'default' }
  assert.equal(await svc.discover(r), undefined)
  r.nextPermission = undefined
  r.attachments = [{ name: 'image' } as any]
  assert.equal(await svc.discover(r), undefined)
  r.attachments = undefined
  r.queue = [{ text: 'queued' }]
  assert.equal(await svc.discover(r), undefined)
  assert.equal(calls.some(x => x.type === 'session.commands.read'), false)
})

for (const decision of ['question', 'pending'] as const) {
  test(decision + ' permits an explicit text-only choice and a separate paused save', async t => {
    const { c, r, draft, keepCommandText, writes } = await fixture(t)
    r.phase = 'pending'
    r[decision] = { turn_id: r.turn, session_id: r.id } as any
    draft('previous text')
    const oldSave = pendingQueueAction(c, r)!
    const path = '/tmp/demo.txt'
    draft(path)
    assert.equal(pendingQueueAction(c, r), undefined)
    const current = c.store.getState().draft
    assert.equal(keepCommandText(r, current, r.version), true)
    assert.equal(keepCommandText(r, current, r.version), false)
    assert.equal(oldSave(), false)
    assert.equal(r.draft, path)
    assert.deepEqual(r.queue, [])
    const save = pendingQueueAction(c, r)!
    assert.equal(save(), true)
    assert.deepEqual(r.queue.map(item => item.text), [path])
    assert.ok(r.paused)
    assert.deepEqual(writes(), [])
  })
}

test('a queued slash edit needs explicit text consent for this exact item, value and visit', async t => {
  const { c, r, writes } = await fixture(t)
  const { editQueued, pauseForEdit } = c.store.getState().actions
  const item = { text: 'ordinary message' }
  r.queue = [item]
  const value = '  ／review test'
  const consent = { item, value, version: r.version }
  assert.equal(editQueued(r, item, value, consent), false)
  assert.equal(pauseForEdit(r, item), true)
  assert.equal(editQueued(r, item, value), false)
  assert.equal(editQueued(r, item, value, { ...consent, item: { ...item } }), false)
  assert.equal(editQueued(r, item, value, { ...consent, version: r.version - 1 }), false)
  assert.equal(editQueued(r, item, '/compact', consent), false)
  assert.equal(r.queue[0], item)
  assert.equal(editQueued(r, item, value, consent), true)
  assert.equal(editQueued(r, item, value, consent), false)
  assert.equal(r.queue[0].text, value.trim())
  assert.equal(r.paused, true)
  assert.deepEqual(writes(), [])
})

for (const ok of [true, false]) {
  test((ok ? 'synchronous output' : 'ambiguous failure') + ' is retained in the original room until dismissed', async t => {
    const { c, r, other, svc, hooks, writes, prepare } = await fixture(t)
    const pending = Promise.withResolvers<Json>()
    hooks['session.command'] = () => pending.promise
    const request = await prepare()
    const call = svc.confirm(r, request)
    assert.equal(svc.outcome(r), undefined)
    c.open(other)
    await flush()
    pending.resolve(ok ? receipt({ text: 'Only for this chat' })
      : frame('session.result', { accepted: false, code: 'rejected_or_unknown' }))
    const response = await call
    assert.equal(response.state, ok ? 'done' : 'unknown')
    assert.equal(svc.outcome(other), undefined)
    assert.equal(svc.outcome(r), undefined)
    assert.deepEqual(other.history, [])
    c.open(r)
    await flush()
    const saved = svc.outcome(r)!
    assert.equal(saved.state, ok ? 'done' : 'unknown')
    if (saved.state === 'done') assert.equal(saved.text, 'Only for this chat')
    assert.equal(r.draft, ok ? '' : '/compact')
    assert.deepEqual(r.history, [])
    assert.equal(svc.available(r), false)
    svc.dismiss(r, { ...saved })
    assert.equal(svc.outcome(r), saved)
    r.project = 'different'
    assert.equal(svc.outcome(r), undefined)
    r.project = 'p'
    svc.dismiss(r, saved)
    assert.equal(svc.outcome(r), undefined)
    assert.equal(writes().length, 1)
  })
}

const btw = { id: 'side-offer', name: 'btw', args: true, source: 'builtin' }

test('only Codex accepts /side as an exact alias of the attached /btw action', async ctx => {
  const { c, r, svc, hooks, draft, writes } = await fixture(ctx)
  c.groups[0].capabilities.push('session.commands.side', 'session.panel')
  hooks['session.commands.read'] = () => catalog([btw])
  assert.ok(!matchesCommand(btw, '/side', 'text', 'cc'))
  assert.ok(!matchesCommand(btw, '/sid', 'text', 'codex'))
  assert.ok(matchesCommand(btw, '/sid', '', 'codex'))
  draft('/side original question')
  const list = await svc.discover(r)
  const prepared = svc.prepare(r, list!.items[0])
  assert.equal(prepared?.command.id, btw.id)
  assert.equal(prepared?.args, 'original question')
  assert.deepEqual(writes(), [])
})
const sideRow = { id: 'item', kind: 'side', title: 'Side', project: 'p', session_id: 'side', can_open: true, can_send: true }

test('a running Codex parent offers only /btw and follows the independently verified receipt', async ctx => {
  const { c, r, svc, hooks, draft, calls, writes } = await fixture(ctx)
  c.groups[0].capabilities.push('session.commands.side', 'session.panel')
  r.phase = 'running'
  const currentTurn = r.turn
  hooks['session.commands.read'] = () => catalog([compact, btw, review])
  hooks['session.command'] = () => receipt({ id: btw.id, side_session_id: 'side' })
  hooks['session.panel.read'] = () => frame('session.panel', { ...target, items: [sideRow] })
  draft('/btw')
  const list = await svc.discover(r)
  assert.deepEqual(list?.items, [btw])
  assert.equal(calls.at(-1)?.body.include_side_chat, true)
  assert.equal(svc.prepare(r, list!.items[0]), undefined)
  assert.equal(r.draft, '/btw ')
  draft('/btw separate question')
  const reviewSide = svc.prepare(r, list!.items[0])
  assert.ok(reviewSide)
  assert.equal((await svc.confirm(r, reviewSide)).state, 'done')
  await flush()
  assert.equal(c.active?.id, 'side')
  assert.equal(r.phase, 'running')
  assert.equal(r.turn, currentTurn)
  assert.equal(r.draft, '')
  assert.deepEqual(writes().map(row => row.body), [
    { ...target, id: btw.id, args: 'separate question', confirmed: true, side_chat: true },
  ])
})

test('the new Codex ID alone is not an authorization to enter a side chat', async ctx => {
  const { c, r, svc, hooks, draft, calls } = await fixture(ctx)
  c.groups[0].capabilities.push('session.commands.side', 'session.panel')
  hooks['session.commands.read'] = () => catalog([btw])
  hooks['session.command'] = () => receipt({ id: btw.id, side_session_id: 'unexpected' })
  hooks['session.panel.read'] = () => frame('session.panel', { ...target, items: [sideRow] })
  draft('/btw question')
  const list = await svc.discover(r)
  const confirm = svc.prepare(r, list!.items[0])
  assert.equal((await svc.confirm(r, confirm!)).state, 'done')
  assert.equal(c.active, r)
  assert.ok(!calls.some(x => x.body.session_id === 'unexpected'))
})

test('Claude /btw can draft in an existing chat without a native command or a send', async ctx => {
  const { c, r, svc, hooks, draft, writes } = await fixture(ctx, 'cc')
  c.groups[0].capabilities.push('session.panel')
  hooks['session.panel.read'] = () => frame('session.panel', { ...target, items: [sideRow] })
  r.phase = 'running'
  draft('/btw keep this')
  assert.deepEqual(localCommands(c, r, '/btw', 'keep this').map(x => x[2]), ['side'])
  await c.panel.read(r)
  const item = c.panel.snapshot(r)!.panel!.items[0]
  assert.equal(svc.chooseSide(r, { ...item }, r.draft), false)
  assert.equal(svc.chooseSide(r, item, '/btw stale'), false)
  assert.equal(svc.chooseSide(r, item, r.draft), true)
  await flush()
  assert.equal(c.active?.id, 'side')
  assert.equal(c.active?.draft, 'keep this')
  assert.equal(r.draft, '')
  c.back()
  await flush()
  draft('/btw another question')
  await c.panel.read(r)
  assert.equal(svc.chooseSide(r, c.panel.snapshot(r)!.panel!.items[0], r.draft), false)
  assert.equal(c.active, r)
  assert.deepEqual(writes(), [])
})
