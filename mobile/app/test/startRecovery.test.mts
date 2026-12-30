import assert from 'node:assert/strict'
import { test, type TestContext } from 'node:test'
import { Client, type Group, type Project } from '../src/data/client.ts'
import { desktopStartHint } from '../src/data/startRecovery.ts'

const flush = () => new Promise<void>(resolve => setImmediate(resolve))
const choice = { model: 'vendor/claude-sonnet-5-5', effort: 'high' }
const menu = [{ id: choice.model, name: 'Sonnet', efforts: ['medium', 'high'] }]
const pending = { can_create: false, can_prepare: true }
const blocked = { can_create: false, can_prepare: false }
const live = { can_create: true, can_prepare: false, start_models: menu }

test('first-session guidance depends on the whole Claude Desktop catalog, not an empty project', () => {
  const cc: Group = {
    name: 'cc', available: true, sessions: [], projects: [], models: [],
    capabilities: ['session.list', 'session.start', 'session.prepare-start'],
  }
  const empty = { id: 'empty', name: 'Empty', ...blocked }
  const other = { id: 'other', name: 'Other' }
  const row = { id: 'old', project: other.id, title: 'Old chat' }
  const hint = (patch: Partial<Group>) => desktopStartHint({ ...cc, ...patch }, true)
  assert.equal(hint({}), 'sessions.ccNeedsSession') // No discovered projects yet.
  assert.equal(hint({ projects: [empty] }), 'sessions.ccNeedsSession')
  assert.equal(hint({ projects: [empty, { ...other, ...pending }] }), undefined)
  assert.equal(hint({ projects: [empty, { ...other, ...live }] }), undefined)
  assert.equal(hint({ sessions: [row] }), 'sessions.ccStartUnavailable')
  for (const activity of ['running', 'pending'] as const)
    assert.equal(hint({ sessions: [{ ...row, activity }] }), undefined)
  for (const name of ['agy', 'codex']) assert.equal(hint({ name }), undefined)
  assert.equal(hint({ partial: true }), undefined)
  assert.equal(hint({ available: false }), undefined)
  assert.equal(hint({ capabilities: ['session.list'] }), undefined)
  assert.equal(desktopStartHint(cc, false), undefined)
})

test('CLI sessions cannot satisfy the Desktop prerequisite or trigger a CLI-only hint', () => {
  const cli = { id: 'shell', name: 'Shell', origin: 'cli' as const, ...live }
  const cc: Group = {
    name: 'cc', available: true, models: [],
    sessions: [{ project: cli.id, id: 'old', title: 'Shell', activity: 'running' }],
    projects: [cli], capabilities: ['session.list', 'session.origins', 'session.start'],
  }
  assert.equal(desktopStartHint(cc, true), undefined)
  cc.projects.push({ id: 'empty', name: 'Empty', ...blocked })
  assert.equal(desktopStartHint(cc, true), undefined)
  cc.capabilities.push('session.prepare-start')
  assert.equal(desktopStartHint(cc, true), 'sessions.ccNeedsSession')
  cc.projects.push({ id: 'cli-prefixed', name: 'Desktop project', ...live })
  assert.equal(desktopStartHint(cc, true), undefined)
})

async function rig(t: TestContext, name = 'cc', supported = true) {
  t.mock.timers.enable({ apis: ['Date', 'setInterval'], now: Date.now() })
  const devices = ['A', 'B'].map(device => ({ device, name: device, pin: '', relay: '' }))
  const agents = [{
    name, available: true,
    capabilities: ['session.list', 'session.start', 'session.history', 'session.read', 'session.origins',
      'message.send', 'message.model', 'message.effort', 'message.start-options',
      ...(supported ? ['session.prepare-start'] : [])],
  }]
  const projects: Project[] = [
    { name: 'Cold', id: 'cold', ...pending },
    { name: 'Hot', id: 'hot', ...live },
    { name: 'Forbidden', id: 'blocked', ...blocked },
    { name: 'Shell', id: 'other', ...pending, origin: 'cli' },
    { name: 'Another CLI', id: 'cli-other', ...pending, origin: 'cli' },
  ]
  const requests: any[] = []
  const hooks: { list?: (body: any, reply: any) => Promise<any>; start?: () => Promise<any> } = {}
  const c = new Client({
    async call(cmd: any) {
      if (cmd.op === 'list') return { devices }
      if (cmd.op === 'open') return { handle: cmd.device, snapshot: { agents } }
      if (cmd.op !== 'request') return {}
      requests.push(cmd)
      const { body, type } = cmd
      switch (type) {
        case 'device.hello': return { type: 'device.snapshot', body: { agents } }
        case 'session.list': {
          const reply = { type: 'session.snapshot', body: {
            agent: name, sessions: [],
            projects: projects.filter(p => !body.project || p.id === body.project).map(p => ({ ...p })),
          } }
          return hooks.list ? hooks.list(body, reply) : reply
        }
        case 'session.start': return hooks.start ? hooks.start() : { type: 'session.snapshot', body: {
          agent: name, sessions: [{ project: body.project, id: 'created', title: 'Created' }],
        } }
        case 'session.history': return { type: 'session.page', body: { session_id: body.session_id, entries: [] } }
        case 'session.read': return { type: 'message.delta', body: {
          session_id: body.session_id, turn_id: 'turn', step: 1, offset: 0,
          final: true, text: '', state: 'completed', reset: true,
        } }
        default: throw new Error('unexpected ' + type)
      }
    },
  })
  t.after(() => c.dispose())
  await c.start()
  const open = (id = 'cold') => {
    const g = c.groups[0]
    c.newRoom(g, c.projectById(g, id)!)
    return c.active!
  }
  const tick = async (ms = 2450) => { t.mock.timers.tick(ms); await flush() }
  const prep = () => requests.filter(m => m.body.intent === 'prepare-start')
  const sent = () => requests.filter(m => m.type === 'session.start').map(m => m.body)
  const change = (fields: Partial<Project>) => {
    projects[0] = { id: 'cold', name: 'Cold', ...blocked, ...fields }
  }
  return { c, open, tick, hooks, requests, prep, sent, change, actions: c.store.getState().actions }
}

test('refresh removes the setup hint without creating a chat, sending text or waking Desktop', async t => {
  const { c, hooks, prep, sent } = await rig(t)
  const hint = () => desktopStartHint(c.groups[0], c.online)
  hooks.list = async (_, reply) => ({ ...reply, body: { ...reply.body, projects: [] } })
  await c.refresh()
  assert.equal(hint(), 'sessions.ccNeedsSession')
  hooks.list = undefined
  await c.refresh()
  assert.equal(hint(), undefined)
  assert.equal(c.active, undefined)
  assert.deepEqual(prep(), [])
  assert.deepEqual(sent(), [])
})

test('one explicit CC draft visit prepares once and polls without a prompt until Desktop is ready', async t => {
  const { c, open, tick, prep, sent, requests, change, actions } = await rig(t)
  await c.refresh()
  await tick(14000)
  assert.equal(prep().length, 0)
  assert.ok(requests.filter(m => m.type === 'session.list').every(m => m.body.intent === 'start-options' && !m.body.project))
  const r = open()
  actions.setDraft(r, 'local text only')
  assert.equal(c.canEdit(r), true)
  assert.equal(c.capability(r, 'session.start'), false)
  assert.equal(c.canPost(r), false)
  await c.send(r)
  assert.equal(open(), r)
  c.open(r)
  await c.refreshModels(r)
  assert.deepEqual(prep().map(m => m.body), [{
    agent: 'cc', project: 'cold', offset: 0, intent: 'prepare-start',
  }])
  for (let i = 0; i < 18; ++i) await tick()
  const reads = requests.filter(m => m.type === 'session.list' && m.body.project)
  assert.ok(reads.length >= 12 && reads.length <= 21)
  for (const req of reads.slice(1)) assert.deepEqual(req.body, {
    agent: 'cc', project: 'cold', offset: 0, intent: 'start-options',
  })
  assert.equal(c.canPost(r), false)
  change(live)
  await tick()
  assert.equal(c.canPost(r), true)
  assert.equal(r.draft, 'local text only')
  assert.deepEqual(c.availableModels(r), menu)
  assert.equal(JSON.stringify(requests).includes('local text only'), false)
  assert.equal(prep().length, 1)
  assert.deepEqual(sent(), [])
  await c.choose(r, choice)
  await Promise.all([c.send(r), c.send(r)])
  assert.deepEqual(sent(), [{ agent: 'cc', project: 'cold', text: 'local text only', ...choice }])
  assert.equal(c.active?.id, 'created')
  await tick()
  assert.equal(prep().length, 1)
})

test('old services, other agents, ready targets, CLI origins and untrusted UI rows never prepare', async t => {
  for (const [name, supported] of [['cc', false], ['agy', true], ['codex', true]] as const) {
    await t.test(name, async ctx => {
      const f = await rig(ctx, name, supported)
      assert.equal(f.open(), undefined)
      assert.ok(f.c.canPost(f.open('hot')))
      await f.tick(13000)
      assert.equal(f.prep().length, 0)
      assert.ok(f.requests.every(m => !('include_start_recovery' in m.body)))
    })
  }
})

test('invalid or stale draft entry points never wake the desktop', async t => {
  const { c, open, prep, change } = await rig(t)
  for (const id of ['blocked', 'other', 'cli-other']) assert.equal(open(id), undefined)
  const g = c.groups[0], p = g.projects[0]
  c.newRoom(g, { ...p })
  assert.equal(c.active, undefined)
  change(blocked)
  await c.refresh()
  c.newRoom(g, p)
  assert.equal(c.active, undefined)
  assert.ok(c.canPost(open('hot')))
  assert.equal(prep().length, 0)
})

test('a dormant draft stays editable while rejected, then can send by default without an offered model', async t => {
  const { c, open, actions, prep, sent, change } = await rig(t)
  const r = open()
  actions.setDraft(r, 'draft')
  change(blocked)
  await c.refresh()
  assert.equal(c.active, r)
  assert.equal(c.canEdit(r), true)
  assert.equal(c.canPost(r), false)
  assert.equal(c.canCreate(c.groups[0], c.project(r)!), false)
  actions.setDraft(r, 'ready later')
  await c.send(r)
  change({ can_create: true })
  await c.refreshModels(r)
  assert.equal(c.canPost(r), true)
  assert.equal(r.draft, 'ready later')
  assert.deepEqual(sent(), [])
  await c.send(r)
  assert.deepEqual(sent(), [{ agent:'cc', project:'cold', text:'ready later' }])
  assert.equal(prep().length, 1)
})

test('a stale choice cannot silently downgrade to Desktop defaults after reconnect or menu changes', async t => {
  const { c, open, actions, change, sent, prep } = await rig(t)
  change(live)
  const r = open()
  await flush()
  await c.choose(r, choice)
  actions.setDraft(r, 'do not downgrade')
  change(pending)
  c.setForeground(false)
  assert.equal(c.canPost(r), false)
  c.setForeground(true)
  await flush()
  assert.equal(c.active, r)
  assert.deepEqual(r.pick, choice)
  assert.equal(c.canEdit(r), true)
  change({ can_create:true })
  await c.refreshModels(r)
  assert.equal(c.canPost(r), false)
  assert.equal(r.noteKey, 'note.modelsUpdated')
  await c.send(r)
  assert.equal(sent().length, 0)
  assert.deepEqual(r.pick, choice)
  change(live)
  await c.refreshModels(r)
  assert.equal(c.canPost(r), true)
  assert.equal(r.noteKey, undefined)
  assert.equal(r.draft, 'do not downgrade')
  assert.equal(prep().length, 1)
  assert.deepEqual(sent(), [])
})

test('lost prepare acknowledgement never resends even after an automatic reconnect', async t => {
  const { c, open, hooks, change, tick, sent, prep } = await rig(t)
  hooks.list = async (body, page) => {
    if (body.intent === 'prepare-start') throw new Error('offline')
    return page
  }
  const r = open()
  r.draft = 'disconnect test'
  await flush()
  assert.equal(c.online, false)
  await tick()
  assert.equal(c.online, true)
  assert.equal(c.active, r)
  change(live)
  await tick()
  assert.equal(c.canPost(r), true)
  assert.equal(r.draft, 'disconnect test')
  assert.equal(prep().length, 1)
  assert.equal(sent().length, 0)
})

test('late readiness cannot promote another draft, project, visit, device, or a revoked target', async t => {
  for (const next of ['back', 'project', 'device', 'reconnect', 'revoked']) await t.test(next, async ctx => {
    const { c, hooks, change, open, sent } = await rig(ctx)
    const wait = Promise.withResolvers<void>()
    hooks.list = async (body, reply) => {
      if (body.intent === 'prepare-start') {
        hooks.list = undefined
        await wait.promise
        Object.assign(reply.body.projects[0], live)
      }
      return reply
    }
    const old = open()
    old.draft = 'previous visit'
    if (next === 'device') await c.select(c.desktops[1])
    if (next === 'back') c.back()
    if (next === 'project') open('hot')
    if (next === 'reconnect') await c.connect()
    if (next === 'revoked') { change(blocked); await c.refresh() }
    const current = open()
    wait.resolve()
    await flush()
    assert.equal(c.canPost(current), false)
    assert.equal(current.draft, ['reconnect', 'revoked'].includes(next) ? 'previous visit' : '')
    assert.equal(sent().length, 0)
  })
})

for (const first of ['global','project']) test('concurrent catalog and prepare keep both the project and unrelated updates, first ' + first, async t => {
  const { c, hooks, open, change, prep } = await rig(t)
  const global = Promise.withResolvers<void>(), project = Promise.withResolvers<void>()
  hooks.list = async (body, page) => {
    if (body.project) await project.promise
    else {
      page.body.projects.push({ id:'other-new', name:'Another project', ...live })
      await global.promise
    }
    return page
  }
  const refresh = c.refresh()
  await flush()
  change(live)
  const r = open()
  r.draft = 'kept'
  if (first === 'global') {
    global.resolve()
    await refresh
    assert.ok(c.projectById(c.groups[0], 'other-new'))
    assert.equal(c.canPost(r), false)
  } else {
    project.resolve()
    await flush()
    assert.equal(c.canPost(r), true)
  }
  project.resolve()
  global.resolve()
  await refresh
  await flush()
  assert.equal(c.canPost(r), true)
  assert.equal(r.draft,'kept')
  assert.ok(c.projectById(c.groups[0], 'other-new'))
  assert.equal(prep().length, 1)
})

test('a later global revocation wins over an older in-flight readiness read', async t => {
  const { c, hooks, open, change, tick, sent } = await rig(t)
  const r = open()
  await flush()
  const delayed = Promise.withResolvers<void>()
  hooks.list = async (body,page) => {
    if (body.project) await delayed.promise
    return page
  }
  change(live)
  await tick()
  change(blocked)
  await c.refresh()
  delayed.resolve()
  await flush()
  assert.equal(c.canPost(r),false)
  assert.equal(c.project(r)?.can_create,false)
  assert.equal(sent().length,0)
})

test('a blocked draft stays editable and the drawer can switch to another available project', async t => {
  const { c, hooks, open, tick, actions, prep, sent } = await rig(t)
  const r = open()
  actions.setDraft(r, 'typing during startup')
  await flush()
  hooks.list = async (body, reply) => {
    for (const project of reply.body.projects) {
      if (project.id === 'cold') Object.assign(project, blocked)
      if (project.id === 'blocked') Object.assign(project, pending)
    }
    return reply
  }
  await tick()
  assert.equal(c.canPost(r), false)
  assert.equal(c.canEdit(r), true)
  await tick(11550)
  assert.equal(c.active, r)
  assert.equal(r.draft, 'typing during startup')
  assert.equal(prep().length, 1)
  const other = open('blocked')
  assert.equal(other.project, 'blocked')
  assert.equal(other.draft, '')
  assert.equal(r.draft, '')
  assert.deepEqual(prep().map(x => x.body.project), ['cold','blocked'])
  assert.deepEqual(sent(), [])
})

test('malformed, ambiguous and off-project snapshots cannot unlock the first send', async t => {
  const { c, hooks, open, prep, change, sent } = await rig(t)
  const r = open()
  r.draft = 'retained'
  await flush()
  change(live)
  const row = { id: 'cold', name: 'Cold', ...live }
  for (const projects of [[], [row, row], [{ ...row, id: 'elsewhere' }],
    [{ ...row, origin: 'cli' }], [{ ...row, can_create: 'true' }]]) {
    hooks.list = async (_, page) => {
      page.body.projects = projects
      return page
    }
    await c.refreshModels(r)
    assert.equal(c.canPost(r), false)
  }
  hooks.list = async () => ({ type: 'session.result', body: { accepted: false, code: 'unavailable' } })
  await c.refresh()
  assert.equal(c.active, r)
  assert.equal(c.canPost(r), false)
  assert.equal(r.draft, 'retained')
  hooks.list = undefined
  await c.refresh()
  assert.equal(c.canPost(r), true)
  assert.equal(prep().length, 1)
  assert.deepEqual(sent(), [])
})

test('coalesced foreground reads cannot deliver a stale draft payload or prepare again', async t => {
  const { c, hooks, requests, tick, open, sent, prep } = await rig(t)
  const wait = Promise.withResolvers<void>()
  hooks.list = async (body, page) => {
    if (body.intent === 'prepare-start') await wait.promise
    return page
  }
  const r = open()
  r.draft = 'not a preparation payload'
  const inflight = c.refreshModels(r)
  await tick(9800)
  assert.equal(requests.filter(m => m.body.project).length, 1)
  wait.resolve()
  await inflight
  await tick(12000)
  assert.equal(prep().length, 1)
  assert.deepEqual(sent(), [])
  assert.ok(!JSON.stringify(requests).includes(r.draft))
})

const notDispatched = { type: 'session.result', body: { accepted: false, code: 'start_not_dispatched' } }
const checkHot = { agent: 'cc', project: 'hot', offset: 0, intent: 'start-options' }

test('a ready draft immediately checks just its project, coalescing a fast send without clearing the model', async t => {
  const { c, hooks, open, sent, requests, actions, prep } = await rig(t)
  const gate = Promise.withResolvers<void>()
  hooks.list = async (_, page) => { await gate.promise; return page }
  const r = open('hot')
  actions.setDraft(r, 'first')
  await c.choose(r, { ...choice, effort: 'medium' })
  await c.choose(r, choice)
  const taps = [c.send(r), c.send(r)]
  assert.deepEqual(requests.slice(1).map(q => q.body), [checkHot])
  assert.equal(r.pick, choice)
  assert.deepEqual(sent(), [])
  gate.resolve()
  await Promise.all(taps)
  assert.deepEqual(sent(), [{ agent: 'cc', project: 'hot', text: 'first', ...choice }])
  assert.equal(c.active?.id, 'created')
  assert.deepEqual(prep(), [])
})

for (const change of ['busy', 'new-menu', 'missing', 'edit', 'background']) {
  test('a fast create tap cannot outlive its first offer check after ' + change, async t => {
    const { c, hooks, open, sent, actions, prep } = await rig(t)
    const gate = Promise.withResolvers<void>()
    hooks.list = async (body, page) => {
      if (body.project === 'hot') {
        await gate.promise
        if (change === 'busy') Object.assign(page.body.projects[0], blocked)
        if (change === 'new-menu') page.body.projects[0].start_models = []
        if (change === 'missing') page.body.projects = []
      }
      return page
    }
    const r = open('hot')
    actions.setDraft(r, 'first')
    await c.choose(r, choice)
    const tap = c.send(r)
    if (change === 'edit') actions.setDraft(r, 'revised')
    if (change === 'background') {
      c.setForeground(false)
      c.setForeground(true)
      await flush()
    }
    gate.resolve()
    await tap
    assert.equal(c.active, r)
    assert.equal(r.draft, change === 'edit' ? 'revised' : 'first')
    assert.equal(r.pick, choice)
    assert.ok(!r.uncertain && !r.action)
    if (change === 'new-menu') assert.equal(r.noteKey, 'note.modelsUpdated')
    if (['busy', 'new-menu', 'missing'].includes(change)) assert.equal(c.canPost(r), false)
    assert.deepEqual(sent(), [])
    assert.deepEqual(prep(), [])
  })
}

test('only an explicit undispatched start keeps a retryable draft and checks a new offer before the next tap', async t => {
  const { c, hooks, open, sent, requests, actions, tick, prep } = await rig(t)
  const r = open('hot')
  await flush()
  await c.choose(r, choice)
  actions.setDraft(r, '  original  ')
  const gate = Promise.withResolvers<void>()
  hooks.start = async () => notDispatched
  hooks.list = async (_, page) => { await gate.promise; return page }
  const tap = c.send(r)
  await flush()
  assert.equal(r.receiptKey, 'receipt.startNotDispatched')
  assert.equal(r.uncertain, false)
  assert.equal(r.action, '')
  assert.equal(c.canEdit(r), true)
  assert.equal(c.canPost(r), false)
  assert.equal(r.draft, '  original  ')
  assert.equal(r.pick, choice)
  assert.deepEqual(requests.at(-1).body, checkHot)
  await c.send(r)
  gate.resolve()
  await tap
  assert.equal(c.canPost(r), true)
  await tick(14000)
  await c.connect()
  assert.equal(sent().length, 1)
  assert.equal(r.draft, '  original  ')
  assert.equal(r.pick, choice)
  hooks.start = undefined
  await Promise.all([c.send(r), c.send(r)])
  assert.deepEqual(sent(), Array(2).fill({ agent: 'cc', project: 'hot', text: 'original', ...choice }))
  assert.equal(c.active?.id, 'created')
  assert.equal(c.active?.receiptKey, undefined)
  assert.deepEqual(prep(), [])
})

test('a rejected start never replaces an unavailable first model with a desktop default', async t => {
  const { c, hooks, open, sent, actions } = await rig(t)
  const r = open('hot')
  await flush()
  await c.choose(r, choice)
  actions.setDraft(r, 'first')
  hooks.start = async () => notDispatched
  hooks.list = async (_, page) => { page.body.projects[0].start_models = []; return page }
  await c.send(r)
  assert.equal(r.noteKey, 'note.modelsUpdated')
  assert.equal(r.pick, choice)
  assert.equal(c.canPost(r), false)
  await c.send(r)
  assert.equal(sent().length, 1)
  hooks.list = undefined
  await c.refreshModels(r)
  assert.equal(r.noteKey, undefined)
  assert.equal(c.canPost(r), true)
  assert.equal(r.draft, 'first')
  assert.equal(sent().length, 1)
})

test('a cold entry is prepared once and an undispatched default start can recover only through reads', async t => {
  const { c, hooks, open, change, sent, actions, tick, prep } = await rig(t)
  const r = open()
  actions.setDraft(r, 'keep default')
  await flush()
  change({ can_create: true })
  await tick()
  assert.ok(c.canPost(r))
  hooks.start = async () => {
    change(pending)
    return notDispatched
  }
  await c.send(r)
  assert.equal(c.canPost(r), false)
  assert.equal(r.uncertain, false)
  assert.equal(r.draft, 'keep default')
  change(live)
  await tick()
  assert.equal(c.canPost(r), true)
  assert.equal(r.pick, undefined)
  assert.equal(prep().length, 1)
  assert.deepEqual(sent(), [{ agent: 'cc', project: 'cold', text: 'keep default' }])
})

test('losing the post-refusal readiness check cannot turn a confirmed refusal into a second submission', async t => {
  const { c, open, hooks, sent, actions, tick } = await rig(t)
  const r = open('hot')
  await flush()
  actions.setDraft(r, 'retained')
  await c.choose(r, choice)
  hooks.start = async () => notDispatched
  hooks.list = async () => { throw Error('offline') }
  await c.send(r)
  assert.equal(c.online, false)
  assert.equal(r.uncertain, false)
  hooks.list = undefined
  await tick()
  assert.ok(c.online && c.canPost(r))
  assert.equal(r.draft, 'retained')
  assert.equal(r.pick, choice)
  assert.equal(sent().length, 1)
})

for (const reason of ['unconfirmed', 'accepted', 'missing-flag', 'disconnect', 'background', 'another-agent']) {
  test('no manual replay of a first message after ' + reason, async t => {
    const { c, hooks, open, sent, actions, tick } = await rig(t, reason === 'another-agent' ? 'codex' : 'cc')
    const gate = Promise.withResolvers<void>()
    const r = open('hot')
    await flush()
    actions.setDraft(r, 'once')
    hooks.start = async () => {
      if (reason === 'disconnect') throw Error('offline')
      if (reason === 'background') await gate.promise
      if (reason === 'missing-flag') return { type: 'session.result', body: { code: 'start_not_dispatched' } }
      if (reason === 'accepted') return { type: 'session.result', body: { ...notDispatched.body, accepted: true } }
      if (reason === 'unconfirmed' || reason === 'another-agent') return { type: 'session.result', body: { accepted: false, code: 'creation_not_confirmed' } }
      return notDispatched
    }
    const tap = c.send(r)
    await flush()
    if (reason === 'background') {
      c.setForeground(false)
      c.setForeground(true)
      await flush()
      gate.resolve()
    }
    await tap
    await tick(14000)
    await c.connect()
    await c.send(r)
    assert.ok(r.uncertain)
    assert.equal(c.canPost(r), false)
    assert.equal(r.draft, 'once')
    assert.equal(sent().length, 1)
  })
}

test('an offline Claude draft keeps its text and only an explicit retry may prepare Desktop again', async t => {
  const { c, open, tick, hooks, prep, sent, change, actions } = await rig(t)
  hooks.list = async (body, reply) => body.intent === 'prepare-start'
    ? { type: 'session.result', body: { accepted: false, code: 'desktop_offline' } } : reply
  const r = open()
  actions.setDraft(r, 'my local draft')
  await flush()
  assert.equal(r.noteKey, 'note.ccDesktopOffline')
  assert.equal(c.canPost(r), false)
  await tick(4400)
  await c.refreshModels(r)
  assert.equal(r.noteKey, 'note.ccDesktopOffline')
  assert.equal(prep().length, 1)
  c.setForeground(false)
  c.setForeground(true)
  await flush()
  assert.equal(prep().length, 1)
  hooks.list = undefined
  await Promise.all([c.resync(r), c.resync(r)])
  assert.equal(prep().length, 2)
  assert.equal(r.noteKey, undefined)
  assert.equal(c.canPost(r), false)
  change(live)
  await tick()
  assert.equal(c.canPost(r), true)
  assert.equal(r.draft, 'my local draft')
  assert.deepEqual(sent(), [])
})
