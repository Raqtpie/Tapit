import assert from 'node:assert/strict'
import { test, type TestContext } from 'node:test'
import { Client, type Project, type Room } from '../src/data/client.ts'
import { GENERAL } from '../src/data/projects.ts'

const flush = () => new Promise<void>(resolve => setImmediate(resolve))
const main = { name: 'main', revision: 'a'.repeat(40) }
const next = { name: 'release/next', revision: 'b'.repeat(64) }
const file = { id: '1'.repeat(32), name: 'a.txt', size: 1, media_type: 'text/plain', sha256: 'c'.repeat(64) }
const submitted = { type: 'session.result', body: { code: 'submitted', accepted: true } }
const refused = (code: string) => ({ type: 'session.result', body: { code, accepted: false } })
const workspace = (fields = {}) => ({
  type: 'session.workspace',
  body: { agent: 'codex', project: 'p', current: 'main', branches: [main, next], ...fields },
})

async function setup(t: TestContext, name = 'codex') {
  const requests: any[] = []
  const devices = ['A', 'B'].map(device => ({ device, name: device, pin: '', relay: '' }))
  const agent = { name, available: true, capabilities: ['agent.route', 'session.list', 'session.start',
    'session.history', 'session.read', 'session.worktree', 'attachment.chunks', 'message.send'] }
  const projects: Project[] = [
    { id: 'p', name: 'Project', can_create: true, start_permissions: ['on-request'] },
    { id: 'other', name: 'Other', can_create: true },
    { id: GENERAL, name: 'General', can_create: true },
    { id: 'cli', name: 'Shell', can_create: true, origin: 'cli' },
    { id: 'locked', name: 'Locked', can_create: false },
  ]
  const hooks: Record<string, (body: any) => any> = {}
  const c = new Client({
    async call(cmd: any) {
      if (cmd.op === 'list') return { devices }
      if (cmd.op === 'open') return { handle: cmd.device, snapshot: { agents: [agent] } }
      requests.push(cmd)
      if (cmd.op === 'newUploadId') return { id: '2'.repeat(32) }
      if (cmd.op === 'uploadBlock') return { data: 'WA==' }
      if (cmd.op !== 'request') return {}
      const { type, body } = cmd
      if (hooks[type]) return hooks[type](body)
      switch (type) {
        case 'device.hello': return { type: 'device.snapshot', body: { agents: [agent] } }
        case 'session.list': return { type: 'session.snapshot', body: {
          agent: name, projects: projects.filter(p => !body.project || p.id === body.project).map(p => ({ ...p })),
          sessions: [], models: [{ id: 'm', name: 'Model', efforts: ['high'] }],
        } }
        case 'session.workspace.read': return workspace({ agent: name, project: body.project })
        case 'session.start': return { type: 'session.snapshot', body: {
          agent: name, sessions: [{ id: 'new', title: 'New', project: body.project }],
        } }
        case 'session.history': return { type: 'session.page', body: { session_id: body.session_id, entries: [] } }
        case 'session.read': return { type: 'message.delta', body: { session_id: body.session_id, turn_id: 't',
          step: 1, offset: 0, final: true, text: '', state: 'completed', reset: true } }
        case 'message.send': case 'attachment.begin': case 'attachment.chunk': case 'attachment.cancel': return submitted
        default: throw Error('unexpected ' + type)
      }
    },
  })
  t.after(() => c.dispose())
  await c.start()
  const open = (id = 'p') => {
    const g = c.groups[0]
    c.newRoom(g, c.projectById(g, id)!)
    return c.active!
  }
  const state = (r: Room) => c.worktree.snapshot(r)!
  const calls = (type: string) => requests.filter(cmd => cmd.type === type)
  const starts = () => calls('session.start').map(cmd => cmd.body)
  const enable = async () => {
    const r = open()
    c.store.getState().actions.setDraft(r, '  build  ')
    await flush()
    c.worktree.setEnabled(r, state(r), true)
    return r
  }
  return { c, open, state, enable, calls, starts, requests, hooks, projects, devices, agent }
}

test('workspace is a routed read only for eligible projects and never starts a session', async t => {
  for (const name of ['codex', 'cc', 'agy']) {
    const { c, open, calls, starts, state, agent } = await setup(t, name)
    for (const id of [GENERAL, 'cli', 'locked']) {
      open(id)
      c.back()
    }
    const full = agent.capabilities
    for (const cap of ['agent.route', 'session.worktree']) {
      c.groups[0].capabilities = full.filter(v => v !== cap)
      const r = open()
      assert.equal(state(r), undefined)
      c.back()
    }
    assert.deepEqual(calls('session.workspace.read'), [])
    c.groups[0].capabilities = full
    const r = open()
    c.emit()
    await flush()
    assert.deepEqual(calls('session.workspace.read'), [{
      op: 'request', type: 'session.workspace.read', agent: name, handle: 'A', body: { agent: name, project: 'p' },
    }])
    assert.equal(state(r).enabled, false)
    assert.equal(state(r).workspace?.current, 'main')
    assert.equal(c.store.getState().transcript?.worktree, state(r))
    assert.deepEqual(starts(), [])
  }
})

test('missing or untrusted offers hide the switch, without blocking a regular draft', async t => {
  const { c, open, state, hooks } = await setup(t)
  for (const reply of [
    refused('not_available'), workspace({ agent: 'cc' }), workspace({ project: 'other' }),
    workspace({ current: 'main\nother' }), workspace({ branches: [] }), workspace({ branches: [main, main] }),
    workspace({ branches: Array.from({ length: 129 }, (_, n) => ({ ...main, name: String(n) })) }),
    ...['main..x', 'a/.b', 'test.lock', 'a b', 'x//y', '-f', 'HEAD', '@', 'a\u202eb', '分'.repeat(171)]
      .map(name => workspace({ branches: [{ ...main, name }] })),
    ...['', 'ab01', 'A'.repeat(40), '0'.repeat(40), 'x'.repeat(64)]
      .map(revision => workspace({ branches: [{ ...main, revision }] })),
  ]) {
    hooks['session.workspace.read'] = () => reply
    const r = open()
    await flush()
    assert.equal(state(r), undefined)
    assert.equal(c.canPost(r), true)
    c.back()
  }
})

test('current remains read-only until opt-in, and explicit opt-out sends the original start body', async t => {
  const { c, open, state, starts } = await setup(t)
  const r = open()
  r.draft = 'normal'
  await flush()
  const offer = state(r)
  c.worktree.choose(r, offer, offer.workspace!.branches[1])
  assert.equal(state(r).selected, undefined)
  c.worktree.setEnabled(r, offer, true)
  assert.equal(state(r).selected?.base, 'main')
  c.worktree.setEnabled(r, state(r), false)
  await c.send(r)
  assert.deepEqual(starts(), [{ agent: 'codex', project: 'p', text: 'normal' }])
})

test('only a listed branch can pin a revision, alongside first-turn settings and uploaded attachments', async t => {
  const { c, enable, state, starts, calls, agent } = await setup(t)
  agent.capabilities.push('message.model', 'permission.start')
  const r = await enable()
  const draft = state(r)
  c.worktree.choose(r, draft, { ...next })
  assert.equal(state(r).selected?.base, 'main')
  c.worktree.choose(r, draft, draft.workspace!.branches[1])
  assert.deepEqual(state(r).selected, { base: next.name, revision: next.revision })
  c.worktree.setEnabled(r, draft, false)
  await c.choose(r, { model: 'm', effort: 'high' })
  assert.ok(c.permissions.selectStart(r, 'on-request'))
  r.attachments = [file]
  assert.equal(starts().length, 0)
  await c.send(r)
  assert.deepEqual(starts(), [{
    agent: 'codex', project: 'p', text: 'build', model: 'm', effort: 'high', permission: 'on-request',
    attachments: ['2'.repeat(32)], worktree: { base: next.name, revision: next.revision },
  }])
  assert.equal(calls('session.start')[0].agent, undefined)
  assert.equal(r.id, 'new')
  assert.equal(r.draft, '')
  assert.equal(state(r), undefined)
  r.draft = 'follow up'
  await c.send(r)
  assert.deepEqual(calls('message.send')[0].body, { session_id: 'new', text: 'follow up' })
  assert.equal(calls('session.workspace.read').length, 1)
})

test('no known current branch requires an explicit base, and a refresh invalidates old taps', async t => {
  const { c, enable, hooks, state, starts } = await setup(t)
  hooks['session.workspace.read'] = () => workspace({ current: undefined })
  const r = await enable()
  assert.equal(c.canPost(r), false)
  await c.send(r)
  c.worktree.choose(r, state(r), state(r).workspace!.branches[1])
  assert.equal(c.canPost(r), true)
  const old = state(r)
  const gate = Promise.withResolvers<any>()
  hooks['session.workspace.read'] = () => gate.promise
  const refresh = c.worktree.refresh(r)
  await c.send(r)
  gate.resolve(workspace({ branches: [{ ...next, revision: 'c'.repeat(40) }] }))
  await refresh
  c.worktree.setEnabled(r, old, false)
  c.worktree.choose(r, old, old.workspace!.branches[1])
  await c.send(r)
  assert.equal(state(r).enabled, true)
  assert.equal(state(r).selected, undefined)
  assert.equal(c.canPost(r), false)
  assert.deepEqual(starts(), [])
  assert.equal(r.draft, '  build  ')
})

test('a reply cannot cross a project change or replace a newer connection’s offer', async t => {
  const { c, open, hooks, state } = await setup(t)
  const gate = Promise.withResolvers<any>()
  hooks['session.workspace.read'] = () => gate.promise
  const old = open()
  delete hooks['session.workspace.read']
  const other = open('other')
  await flush()
  gate.resolve(workspace())
  await flush()
  assert.equal(state(old), undefined)
  assert.equal(state(other).workspace?.project, 'other')
  c.worktree.setEnabled(other, state(other), true)
  const stale = state(other)
  const later = Promise.withResolvers<any>()
  hooks['session.workspace.read'] = () => later.promise
  const refresh = c.worktree.refresh(other)
  delete hooks['session.workspace.read']
  await c.connect()
  await flush()
  later.resolve(workspace({ project: 'other', current: 'stale' }))
  await refresh
  c.worktree.setEnabled(other, stale, false)
  assert.equal(state(other).workspace?.current, 'main')
  assert.equal(state(other).enabled, true)
  assert.equal(state(other).selected, undefined)
  assert.equal(c.canPost(other), false)
})

test('capability revocation during upload cancels staging and keeps text and files without a shared start', async t => {
  const { c, enable, calls, starts, state, requests, hooks } = await setup(t)
  const r = await enable()
  r.attachments = [file]
  hooks['attachment.chunk'] = () => {
    c.groups[0].capabilities = c.groups[0].capabilities.filter(cap => cap !== 'session.worktree')
    c.emit()
    return submitted
  }
  await c.send(r)
  await c.send(r)
  assert.equal(calls('attachment.cancel').length, 1)
  assert.equal(requests.filter(x => x.op === 'dropUpload').length, 0)
  assert.equal(r.draft, '  build  ')
  assert.deepEqual(r.attachments, [file])
  assert.equal(state(r).enabled, true)
  assert.equal(state(r).selected, undefined)
  assert.equal(r.receiptKey, 'upload.failed')
  assert.deepEqual(starts(), [])
})

test('a refused worktree start clears the offer and waits for a new choice and send', async t => {
  const { c, enable, hooks, state, starts } = await setup(t)
  const r = await enable()
  hooks['session.start'] = () => refused('start_not_dispatched')
  hooks['session.workspace.read'] = () => workspace({ branches: [next] })
  await c.send(r)
  await flush()
  await c.send(r)
  assert.equal(starts().length, 1)
  assert.equal(state(r).enabled, true)
  assert.equal(state(r).selected, undefined)
  assert.equal(r.draft, '  build  ')
  assert.equal(r.receiptKey, 'receipt.startNotDispatched')
  assert.equal(c.canPost(r), false)
  c.worktree.choose(r, state(r), state(r).workspace!.branches[0])
  assert.equal(c.canPost(r), true)
  assert.equal(starts().length, 1)
  delete hooks['session.start']
  await c.send(r)
  assert.deepEqual(starts().map(b => b.worktree.base), ['main', 'release/next'])
})

test('an ambiguous receipt locks out retries across reconnects and retains the draft', async t => {
  const { c, enable, hooks, starts } = await setup(t, 'agy')
  const r = await enable()
  hooks['session.start'] = () => refused('creation_not_confirmed')
  await c.send(r)
  await c.connect()
  await c.send(r)
  assert.equal(starts().length, 1)
  assert.equal(r.draft, '  build  ')
  assert.equal(r.uncertain, true)
  assert.equal(c.canPost(r), false)
})

test('a disabled or ambiguous project cannot gain a worktree from a host-wide capability', async t => {
  const { c, open, calls, state } = await setup(t)
  const group = c.groups[0]
  group.projects = [...group.projects, { ...group.projects[0] }]
  const r = open()
  await flush()
  assert.equal(c.worktree.supported(r), false)
  assert.equal(state(r), undefined)
  assert.deepEqual(calls('session.workspace.read'), [])
})

test('a pending Claude first-turn readiness check cannot send after worktree support changes', async t => {
  const { c, enable, state, agent, hooks, projects, starts } = await setup(t, 'cc')
  agent.capabilities.push('session.prepare-start', 'message.start-options')
  const gate = Promise.withResolvers<any>()
  hooks['session.list'] = () => gate.promise
  const r = await enable()
  const draft = state(r)
  const send = c.send(r)
  assert.equal(r.outgoing, 'build')
  c.worktree.setEnabled(r, draft, false)
  assert.equal(state(r), draft)
  c.groups[0].capabilities = agent.capabilities.filter(cap => cap !== 'session.worktree')
  c.emit()
  gate.resolve({ type: 'session.snapshot', body: { agent: 'cc', projects: [projects[0]], sessions: [] } })
  await send
  assert.equal(r.outgoing, undefined)
  assert.equal(r.draft, '  build  ')
  assert.equal(state(r).enabled, true)
  assert.equal(c.canPost(r), false)
  assert.deepEqual(starts(), [])
  c.worktree.setEnabled(r, state(r), false)
  assert.equal(c.canPost(r), true)
  assert.deepEqual(starts(), [])
})

test('a lost workspace during refresh never turns an opted-in draft into a normal send', async t => {
  const { c, enable, hooks, starts, state } = await setup(t)
  const r = await enable()
  hooks['session.workspace.read'] = () => refused('not_available')
  await c.worktree.refresh(r)
  assert.equal(state(r).enabled, true)
  assert.equal(state(r).workspace, undefined)
  assert.equal(c.canPost(r), false)
  await c.send(r)
  assert.equal(r.draft, '  build  ')
  assert.deepEqual(starts(), [])
  delete hooks['session.workspace.read']
  await c.worktree.refresh(r)
  assert.equal(state(r).workspace?.current, 'main')
  assert.equal(c.canPost(r), false)
})

test('an explicit catalog refresh retries a missing first offer without disturbing the draft or a later selection', async t => {
  const { c, open, hooks, calls, state, starts } = await setup(t)
  hooks['session.workspace.read'] = () => refused('not_available')
  const r = open()
  c.store.getState().actions.setDraft(r, 'keep me')
  await flush()
  assert.equal(state(r), undefined)
  await c.refresh()
  assert.equal(state(r), undefined)
  assert.equal(r.noteKey, undefined)
  assert.equal(c.canPost(r), true)
  assert.equal(calls('session.workspace.read').length, 2)
  delete hooks['session.workspace.read']
  await c.refresh()
  assert.equal(state(r).workspace?.current, 'main')
  assert.equal(state(r).enabled, false)
  c.worktree.setEnabled(r, state(r), true)
  const selected = state(r)
  await c.refresh()
  assert.equal(state(r), selected)
  assert.equal(calls('session.workspace.read').length, 3)
  assert.equal(r.draft, 'keep me')
  assert.deepEqual(starts(), [])
})

test('background catalog polls and renders leave unsupported projects hidden without probing again', async t => {
  t.mock.timers.enable({ apis: ['Date', 'setInterval'], now: Date.now() })
  const { c, open, hooks, calls, state, agent } = await setup(t, 'cc')
  agent.capabilities.push('session.prepare-start')
  hooks['session.workspace.read'] = () => refused('not_available')
  const r = open()
  await flush()
  for (let i = 0; i < 3; i++) {
    t.mock.timers.tick(12000)
    c.emit()
    await flush()
    assert.equal(state(r), undefined)
  }
  assert.ok(calls('session.list').length > 1)
  assert.equal(calls('session.workspace.read').length, 1)
  agent.capabilities = agent.capabilities.filter(cap => cap !== 'session.worktree')
  await c.refresh()
  assert.equal(c.worktree.supported(r), false)
  assert.equal(calls('session.workspace.read').length, 1)
  assert.equal(r.noteKey, undefined)
})

test('an explicit refresh cannot retry a miss on a different draft or duplicate an in-flight probe', async t => {
  const { c, open, hooks, calls, state, agent } = await setup(t)
  hooks['session.workspace.read'] = () => refused('not_available')
  open()
  await flush()
  const gate = Promise.withResolvers<any>()
  hooks['device.hello'] = () => gate.promise
  const refresh = c.refresh()
  const other = open('other')
  await flush()
  gate.resolve({ type: 'device.snapshot', body: { agents: [agent] } })
  await refresh
  assert.equal(state(other), undefined)
  assert.deepEqual(calls('session.workspace.read').map(q => q.body.project), ['p', 'other'])
  const probe = Promise.withResolvers<any>()
  hooks['session.workspace.read'] = () => probe.promise
  const retry = c.refresh()
  await flush()
  assert.equal(state(other).loading, true)
  await c.refresh()
  probe.resolve(workspace({ project: 'other' }))
  await retry
  assert.equal(state(other).workspace?.project, 'other')
  assert.equal(calls('session.workspace.read').length, 3)
})
