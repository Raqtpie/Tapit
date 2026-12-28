import assert from 'node:assert/strict'
import { test, type TestContext } from 'node:test'
import { setImmediate as flush } from 'node:timers/promises'
import { Client, type Json, type Model, type Room } from '../src/data/client.ts'
import { ccModes, menuModes, parsePermissions } from '../src/data/permissions.ts'

const read = 'permission.read'
const write = 'permission.set'
const frame = (type: string, body: Json) => ({ type, body })
function snapshot(session_id: string, patch: Json = {}) {
  return frame('permission.snapshot', {
    session_id,
    mode: 'on-request',
    sandbox: 'workspaceWrite',
    revision: 'r1',
    choices: ['on-request', 'approve-for-me', 'full-access'],
    ...patch,
  })
}

async function fixture(t: TestContext, name = 'codex', extra = [read, write], models: Model[] = []) {
  const devices = ['A', 'B'].map((device) => ({ device, name: device, pin: 'test', relay: '' }))
  const agent = {
    name,
    available: true,
    capabilities: [
      'session.list',
      'session.history',
      'session.read',
      'session.start',
      'message.send',
      'approval.decision',
      ...extra,
    ],
  }
  const state = {
    phase: 'completed',
    text: 'hello',
    policy: (name === 'cc' ? { mode: 'default', choices: ['plan'], sandbox: undefined } : {}) as Json,
  }
  const requests: { type: string; body: Json }[] = []
  const hooks: Record<string, ((body: Json) => Promise<Json>) | undefined> = {}
  const c = new Client({
    async call(x: any) {
      if (x.op === 'list') return { devices }
      if (x.op === 'open') return { handle: x.device, snapshot: { agents: [agent] } }
      if (x.op !== 'request') return {}
      const { type, body } = x
      requests.push({ type, body })
      if (hooks[type]) return hooks[type]!(body)
      const id = body.session_id
      switch (type) {
        case 'device.hello':
          return frame('device.snapshot', { agents: [agent] })
        case 'session.list':
          return frame('session.snapshot', {
            agent: name,
            models,
            projects: [{ id: 'p', name: 'Project', can_create: true }],
            sessions: ['alpha', 'beta'].map((id) => ({ id, project: 'p', title: id })),
          })
        case 'session.history':
          return frame('session.page', { session_id: id, entries: [] })
        case 'session.read':
          return frame('message.delta', {
            session_id: id,
            turn_id: 'turn',
            state: state.phase,
            step: 2,
            offset: state.text.length,
            reset: true,
            text: state.text,
            final: state.phase !== 'running',
          })
        case read:
          return snapshot(id, state.policy)
        default:
          return frame('session.result', { accepted: false, code: 'rejected_or_unknown' })
      }
    },
  })
  t.after(() => c.dispose())
  await c.start()
  const [r, other] = c.all
  const open = async (room = r) => {
    c.open(room)
    await flush()
  }
  const calls = (type: string) => requests.filter((x) => x.type === type).map((x) => x.body)
  return { c, r, other, agent, state, hooks, open, calls, policy: c.permissions }
}

test('CC can send the last gateway route in a full per-session picker without altering its ID', async t => {
  const route = 'bedrock/us.anthropic.claude-opus-5'
  const ids = [...Array.from({ length: 127 }, (_, i) => 'vendor/item-' + i), route]
  const models = ids.map(id => ({ id, name: id, efforts: [] }))
  const { c, r, hooks, open, calls } = await fixture(t, 'cc', ['message.model', 'model.read'])
  hooks['model.read'] = async () => frame('model.snapshot', {
    session_id: r.id, model: ids[0], models, revision: '', writable: false,
  })
  hooks['message.send'] = async () => frame('session.result', { accepted: true, code: 'submitted' })
  await open()
  assert.deepEqual(c.availableModels(r).map(x => x.id), ids)
  await c.choose(r, { model: route, effort: '' })
  r.draft = 'One turn'
  await c.send(r)
  assert.equal(calls('message.send').length, 1)
  assert.equal(calls('message.send')[0].model, route)
  assert.equal(calls('model.set').length, 0)
})

test('CC refreshes a previously model-only deployment, keeps its ID and sends the chosen tier', async t => {
  const route = 'workbuddy/claude-opus-5-5[1m]'
  const live = 'mythos-magpie-1234567890[1m]'
  let levels: string[] = []
  const { c, r, hooks, open, calls } = await fixture(t, 'cc', ['message.model', 'message.effort', 'model.read'])
  hooks['model.read'] = async () => frame('model.snapshot', {
    session_id: r.id, model: live, effort: 'high', revision: '', writable: false,
    models: [{id: live, name:'Other', efforts:['high']}, { id: route, name: 'Claude Opus 5.5 · WorkBuddy', efforts: levels }],
  })
  hooks['message.send'] = async () => frame('session.result', {accepted:true, code:'submitted'})
  await open()
  await c.choose(r, { model: route, effort: '' })
  levels = ['low','medium','high','xhigh','max']
  await c.modelSettings.read(r)
  assert.deepEqual(c.availableModels(r).find(m => m.id === route)?.efforts, levels)
  await c.choose(r, { model: route, effort: 'xhigh' })
  assert.equal(c.selectedModel(r)?.effort, 'xhigh')
  r.draft = 'hello'
  await c.send(r)
  assert.equal(calls('message.send').length, 1)
  assert.equal(calls('message.send')[0].model, route)
  assert.equal(calls('message.send')[0].effort, 'xhigh')
  assert.equal(calls('model.set').length, 0)
})

test('model history never becomes the active selection while the host reconnects', async t => {
  const { c, r, hooks, open } = await fixture(t, 'cc', ['message.model', 'model.read'])
  const current = { session_id: r.id, model: 'chosen', effort: 'high', revision: 'r1', writable: false }
  hooks['model.read'] = async () => frame('model.snapshot', current)
  await open()
  await c.modelSettings.read(r)
  r.history = [{ step: 1, role: 'assistant', model: 'routed', text: 'done' }]
  assert.equal(c.selectedModel(r)?.model, 'chosen')
  c.modelSettings.clear()
  assert.equal(c.selectedModel(r), undefined)
  assert.equal(r.history[0].model, 'routed')
  const row = c.thread(r)!
  row.model = 'from-session'
  assert.equal(c.selectedModel(r)?.model, 'from-session')
  r.pick = { model: 'override', effort: '' }
  assert.equal(c.selectedModel(r)?.model, 'override')
})

for (const agent of ['cc', 'agy']) {
  test(`${agent} keeps an unsent model choice in the same room until the client is recreated`, async t => {
    const models = ['desktop', 'phone'].map(id => ({ id, name: id, efforts: ['low', 'high'] }))
    const caps = ['message.model', 'message.effort', 'model.read']
    let desktop = { model: 'desktop', effort: 'low', revision: 'r1', writable: false }
    const start = async () => {
      const f = await fixture(t, agent, caps, models)
      f.hooks['model.read'] = async ({ session_id }) => frame('model.snapshot', { session_id, ...desktop })
      await f.open()
      return f
    }
    const { c, r, other, open, calls } = await start()
    const pick = { model: 'phone', effort: 'low' }
    await c.choose(r, pick)
    c.setForeground(false)
    desktop = { ...desktop, effort: 'high', revision: 'r2' }
    c.setForeground(true)
    await flush()
    assert.ok(c.online)
    assert.equal(c.modelSettings.snapshot(r)?.revision, 'r2')
    assert.equal(c.hostModel(r)?.effort, 'high')
    assert.deepEqual(c.selectedModel(r), pick)
    await open(other)
    assert.equal(other.pick, undefined)
    await open(r)
    assert.deepEqual(c.selectedModel(r), pick)
    assert.equal(calls('model.set').length, 0)
    assert.equal(calls('message.send').length, 0)
    c.dispose()

    const fresh = await start()
    assert.equal(fresh.r.key, r.key)
    assert.equal(fresh.r.pick, undefined)
    const current = fresh.c.selectedModel(fresh.r)
    assert.equal(current?.model, desktop.model)
    assert.equal(current?.effort, desktop.effort)
  })
}

test('AGY keeps blank defaults, restored user input, routed reply and phone overrides separate', async t => {
  const models = [
    { id: 'neon', name: 'Gemini Neon', efforts: ['low','high','xhigh'] },
    { id: 'helium', name: 'Gemini Helium', efforts: ['medium'] },
  ]
  const {c, r, other, hooks, open, calls} = await fixture(t, 'agy',
    ['message.model','message.effort','model.read','message.start-default'],models)
  let defaultEffort = 'xhigh'
  hooks['session.list'] = async body => {
    assert.deepEqual(body,{agent:'agy',offset:0})
    return frame('session.snapshot', {
      agent:'agy', models, start_default:{model:'neon',effort:defaultEffort},
      projects:[{id:'p',name:'Project',can_create:true}],
      sessions:[r,other].map(({id,project,title})=>({id,project,title})),
    })
  }
  let unavailable = false
  hooks['model.read'] = async ({session_id}) => unavailable ? frame('session.result',{code:'not_available'}) :
    frame('model.snapshot',{session_id, model:session_id===r.id?'neon':'helium',
      effort:session_id===r.id?'low':'medium',revision:'',writable:false})
  hooks['message.send'] = async () => frame('session.result',{accepted:true,code:'submitted'})
  await open()
  r.history = [{step:1,role:'assistant',model:'other',text:'answer'}]
  assert.equal(c.selectedModel(r)?.effort,'low')
  const pick = {model:'neon',effort:'high'}
  await c.choose(r,pick)
  await open(other)
  assert.equal(c.selectedModel(other)?.model,'helium')
  assert.equal(c.selectedModel(other)?.effort,'medium')
  await open(r)
  assert.deepEqual(c.selectedModel(r),pick)
  assert.equal(c.hostModel(r)?.effort,'low')
  r.draft = 'one turn'
  await c.send(r)
  assert.deepEqual(calls('message.send'),[{session_id:r.id,text:'one turn',...pick}])
  assert.equal(calls('model.set').length,0)
  assert.equal(r.pick,undefined)
  const g = c.group('agy')!
  c.newRoom(g,g.projects[0])
  await flush()
  const blank = c.active!
  assert.equal(blank.id,'')
  assert.deepEqual(c.selectedModel(blank),{model:'neon',effort:'xhigh'})
  assert.equal(blank.pick,undefined)
  await c.choose(blank,pick)
  defaultEffort = 'missing'
  await c.refreshModels(blank)
  assert.equal(c.hostModel(blank),undefined)
  assert.deepEqual(c.selectedModel(blank),pick)
  defaultEffort = 'xhigh'
  await c.refreshModels(blank)
  assert.equal(c.hostModel(blank)?.effort,'xhigh')
  unavailable = true
  await open(r)
  assert.equal(c.selectedModel(r),undefined)
  assert.equal(calls('session.start').length,0)
  assert.ok(calls('model.read').every(x=>x.session_id===r.id||x.session_id===other.id))
})

test('AGY without a declared default does not manufacture a selection', async t => {
  const {c,r,calls,open} = await fixture(t,'agy',['message.model','message.effort'])
  await open()
  assert.equal(c.selectedModel(r),undefined)
  assert.deepEqual(calls('model.read'),[])
  assert.ok(calls('session.list').every(x=>!('include_start_default' in x)))
})

test('a read-only CC session reports its own effort and the next message can override it once', async t => {
  const models = [
    { id: 'hy4', name: 'hy4', efforts: [] },
    { id: 'sonnet', name: 'Sonnet', efforts: ['low', 'high'] },
  ]
  const { c, r, hooks, open, calls } = await fixture(t, 'cc',
    ['message.model', 'message.effort', 'model.read', 'model.set'], models)
  // Another session can advertise model.set while this session is read-only.
  const desktop = { session_id: r.id, model: 'hy4', effort: 'high', models, revision: '', writable: false }
  hooks['model.read'] = async () => frame('model.snapshot', desktop)
  hooks['message.send'] = async () => frame('session.result', { accepted: true, code: 'submitted' })
  await open()
  assert.equal(c.selectedModel(r)?.model, 'hy4')
  assert.equal(c.selectedModel(r)?.effort, 'high')

  const pick = { model: 'sonnet', effort: 'low' }
  await c.choose(r, pick)
  desktop.effort = 'medium'
  await c.modelSettings.read(r)
  assert.deepEqual(c.selectedModel(r), pick)
  assert.equal(c.modelSettings.snapshot(r)?.effort, 'medium')
  assert.equal(calls('message.send').length, 0)
  r.draft = 'One turn'
  await c.send(r)
  assert.deepEqual(calls('message.send'), [{ session_id: r.id, text: 'One turn', ...pick }])
  assert.equal(calls('model.set').length, 0)
  assert.equal(c.selectedModel(r)?.model, 'hy4')
  assert.equal(c.selectedModel(r)?.effort, 'medium')
})

test('even writable CC keeps both selections local across reconnect and sends exactly one override', async t => {
  const models = ['sonnet', 'opus'].map(id => ({ id, name: id, efforts: ['low','high'] }))
  const { c, r, hooks, calls, open } = await fixture(t, 'cc',
    ['message.model', 'message.effort', 'model.read', 'model.set', 'model.single-field'], models)
  const desktop = { session_id: r.id, model: 'opus', effort: 'high', models, revision: 'a', writable: true }
  hooks['model.read'] = async () => frame('model.snapshot', desktop)
  hooks['message.send'] = async () => frame('session.result', { accepted: true, code: 'submitted' })
  await open()
  assert.ok(c.modelSettings.snapshot(r)?.writable)
  await c.choose(r, { model: 'opus', effort: 'low' })
  assert.equal(c.selectedModel(r)?.effort, 'low')
  await c.choose(r)
  assert.equal(c.selectedModel(r)?.effort, 'high')
  const pick = { model: 'sonnet', effort: 'low' }
  await c.choose(r, pick)
  c.setForeground(false)
  desktop.revision = 'b'
  desktop.effort = 'low'
  c.setForeground(true)
  await flush()
  assert.deepEqual(c.selectedModel(r), pick)
  assert.equal(c.modelSettings.snapshot(r)?.revision, 'b')
  assert.equal(calls('message.send').length, 0)
  r.draft = 'Only once'
  await c.send(r)
  assert.equal(r.pick, undefined)
  assert.equal(c.selectedModel(r)?.model, 'opus')
  assert.equal(c.selectedModel(r)?.effort, 'low')
  await c.resync(r)
  r.draft = 'Inherit'
  await c.send(r)
  assert.deepEqual(calls('message.send'), [
    { session_id: r.id, text: 'Only once', ...pick },
    { session_id: r.id, text: 'Inherit' },
  ])
  assert.deepEqual(calls('model.set'), [])
})

test('Codex still changes the shared model and effort together on idle sessions', async t => {
  const models = ['gpt-a', 'gpt-b'].map(id => ({ id, name: id, efforts: ['low','high'] }))
  const { c, r, hooks, calls, open } = await fixture(t, 'codex',
    ['message.model', 'message.effort', 'model.read', 'model.set'], models)
  const host = { session_id: r.id, model: 'gpt-a', effort: 'high', models, revision: 'a', writable: true }
  hooks['model.read'] = async () => frame('model.snapshot', host)
  hooks['model.set'] = async body => frame('model.snapshot', { ...host, ...body, revision: 'b' })
  await open()
  const pick = { model: 'gpt-b', effort: 'low' }
  await c.choose(r, pick)
  assert.deepEqual(calls('model.set'), [{ session_id: r.id, revision: 'a', ...pick }])
  assert.equal(c.selectedModel(r)?.model, pick.model)
  assert.equal(c.selectedModel(r)?.effort, pick.effort)
  assert.equal(r.pick, undefined)
})

const speedCaps = ['message.model', 'message.effort', 'model.read', 'model.set', 'model.fast']
const speedModels = [
  { id: 'new-route', name: 'New', efforts: ['low', 'high'], fast: true },
  { id: 'gpt-example', name: 'Fast', efforts: ['low', 'high'] },
]
const speedPick = { model: 'new-route', effort: 'low' }

test('Codex Fast requires the negotiated control, a catalog tier and a live thread selection', async t => {
  for (const [agent, caps] of [['codex', speedCaps], ['codex', speedCaps.slice(0, -1)], ['cc', speedCaps]] as const) {
    const { c, r, hooks, open, calls } = await fixture(t, agent, caps, speedModels)
    const host = { session_id: r.id, ...speedPick, models: speedModels, revision: 'a', writable: true }
    hooks['model.read'] = async () => frame('model.snapshot', host)
    await open()
    assert.equal(c.canFast(r), false)
    hooks['model.read'] = async () => frame('model.snapshot', { ...host, fast: false })
    await c.modelSettings.read(r)
    assert.equal(c.canFast(r), agent === 'codex' && caps.includes('model.fast'))
    assert.equal(c.canFast(r, { model: 'gpt-example', effort: 'high' }), false)
    await c.choose(r, { model: 'gpt-example', effort: 'high', fast: true })
    assert.equal(calls('model.set').length, 0)
    assert.equal(r.pick, undefined)
    hooks['model.read'] = async () => frame('model.snapshot', { ...host, fast: 'priority' })
    await c.modelSettings.read(r)
    assert.equal(c.canFast(r), false)
  }
})

test('Codex speed alone uses revisioned model.set, accepts explicit false and observes Desktop changes', async t => {
  const { c, r, hooks, calls, open } = await fixture(t, 'codex', speedCaps, speedModels)
  let desktop = { session_id: r.id, ...speedPick, models: speedModels, revision: 'a', writable: true, fast: false }
  hooks['model.read'] = async () => frame('model.snapshot', desktop)
  hooks['model.set'] = async body => {
    desktop = { ...desktop, fast: Boolean(body.fast), revision: desktop.revision + 'b' }
    return frame('model.snapshot', desktop)
  }
  await open()
  assert.equal(c.fastEnabled(r), false)
  await c.chooseFast(r, true)
  assert.equal(c.fastEnabled(r), true)
  await c.chooseFast(r, true)
  await c.chooseFast(r, false)
  assert.equal(c.fastEnabled(r), false)
  assert.deepEqual(calls('model.set'), [
    { session_id: r.id, revision: 'a', ...speedPick, fast: true },
    { session_id: r.id, revision: 'ab', ...speedPick, fast: false },
  ])
  const stale = c.selectedModel(r)
  desktop = { ...desktop, fast: true, revision: 'external' }
  await c.modelSettings.read(r)
  assert.equal(c.fastEnabled(r), true)
  await c.chooseFast(r, false, stale)
  assert.equal(calls('model.set').length, 2)
  hooks['model.set'] = async () => frame('session.result', { code: 'model_unconfirmed' })
  await c.chooseFast(r, false)
  assert.equal(c.fastEnabled(r), true)
  assert.equal(r.noteKey, 'note.modelUnconfirmed')
  assert.equal(r.pick, undefined)
  assert.equal(calls('model.set').length, 3)
  assert.equal(calls('message.send').length, 0)
})

test('Codex Fast on a draft survives effort changes and is bound to the first send', async t => {
  const { c, hooks, calls } = await fixture(t, 'codex', speedCaps, speedModels)
  const group = c.group('codex')!
  c.newRoom(group, group.projects[0])
  const r = c.active!
  assert.equal(c.canFast(r), false)
  assert.ok(c.canFast(r, speedPick))
  await c.chooseFast(r, true, speedPick)
  await c.choose(r, { ...speedPick, effort: 'high' })
  assert.ok(c.fastEnabled(r))
  assert.deepEqual(r.pick, { ...speedPick, effort: 'high', fast: true })
  hooks['session.start'] = async () => frame('session.snapshot', {
    agent: 'codex', sessions: [{ id: 'new', title: 'Demo', project: 'p' }],
  })
  r.draft = 'first'
  await c.send(r)
  assert.deepEqual(calls('session.start'), [
    { agent: 'codex', project: 'p', text: 'first', model: 'new-route', effort: 'high', fast: true },
  ])
  assert.equal(calls('model.set').length, 0)
  assert.equal(r.pick, undefined)
})

test('a queued Codex speed override applies only to that send and pauses if the feature disappears', async t => {
  const { c, r, hooks, state, calls, open } = await fixture(t, 'codex', speedCaps, speedModels)
  state.phase = 'running'
  hooks['model.read'] = async () => frame('model.snapshot', {
    session_id: r.id, ...speedPick, models: speedModels, writable: false, revision: 'a', fast: true,
  })
  hooks['message.send'] = async () => frame('session.result', { accepted: true, code: 'submitted' })
  await open()
  await c.chooseFast(r, false)
  r.draft = 'next'
  c.enqueue(r)
  assert.deepEqual(r.queue, [{ text: 'next', pick: { ...speedPick, fast: false } }])
  assert.ok(c.fastEnabled(r))
  const g = c.group('codex')!
  g.capabilities = g.capabilities.filter(k => k !== 'model.fast')
  r.phase = 'completed'
  await c.advance(r)
  assert.ok(r.paused)
  assert.equal(calls('message.send').length, 0)
  g.capabilities.push('model.fast')
  await c.advance(r)
  assert.deepEqual(calls('message.send'), [{ session_id: r.id, text: 'next', ...speedPick, fast: false }])
  assert.equal(calls('model.set').length, 0)
  assert.equal(r.queue.length, 0)
  assert.ok(c.fastEnabled(r))
})

test('explicit settings API still validates stale revisions and pending Desktop changes', async t => {
  const {c, r, hooks, calls, open} = await fixture(t, 'cc', ['message.model','model.read','model.set','model.single-field'])
  const rows = ['sonnet','haiku'].map(id=>({id,name:id,efforts:['low','high']}))
  let state = { session_id:r.id, model:'sonnet', effort:'high', models:rows, revision:'a', writable:true }
  hooks['model.read'] = async()=>frame('model.snapshot',state)
  hooks['model.set'] = async b=>{
    if (b.model !== state.model) return frame('session.result',{accepted:false,code:'desktop_confirmation'})
    state = {...state, effort:String(b.effort),revision:'b'}
    return frame('model.snapshot',state)
  }
  await open()
  await c.modelSettings.read(r)
  const old = c.modelSettings.snapshot(r)!
  assert.equal(old.model, 'sonnet')
  assert.equal(await c.modelSettings.set(r,old,{model:'sonnet',effort:'low'}),true)
  assert.equal(c.modelSettings.snapshot(r)?.effort,'low')
  assert.equal(await c.modelSettings.set(r,old,{model:'sonnet',effort:'high'}),false)
  assert.equal(await c.modelSettings.set(r,c.modelSettings.snapshot(r)!,{model:'haiku',effort:'high'}),false)
  assert.equal(r.noteKey,'note.modelDesktop')
  assert.equal(r.pick,undefined)
  assert.equal(c.modelSettings.snapshot(r)?.model,'sonnet')
  assert.deepEqual(calls('model.set'),[
    {session_id:r.id,revision:'a',model:'sonnet',effort:'low'},
    {session_id:r.id,revision:'b',model:'haiku',effort:''},
  ])
  state = {...state,model:'haiku',revision:'c'}
  await c.modelSettings.read(r)
  assert.equal(c.modelSettings.snapshot(r)?.model,'haiku')
  assert.equal(r.noteKey,undefined)
})

test('approval support, a blank draft and an unsupported agent do not imply a policy', async (t) => {
  for (const [name, caps] of [
    ['cc', []],
    ['codex', [write]],
    ['agy', []],
    ['other', [read, write]],
  ] as const) {
    const { c, r, policy, open, calls } = await fixture(t, name, [...caps])
    await open()
    assert.equal(c.capability(r, 'approval.decision'), true)
    await policy.read(r)
    assert.equal(policy.snapshot(r), undefined)
    assert.equal(calls(read).length, 0)
  }
  const { c, policy, calls } = await fixture(t)
  c.newRoom(c.groups[0], c.groups[0].projects[0])
  await policy.read(c.active!)
  assert.equal(policy.readable(c.active!), false)
  assert.deepEqual(calls(read), [])
  assert.deepEqual(calls('session.start'), [])
})

test('policies stay within one agent and session, safe custom Codex labels are display only', async (t) => {
  const { r, open, state, policy, calls } = await fixture(t)
  const parse = (patch: Json) => parsePermissions(r, snapshot(r.id, patch))
  for (const patch of [
    { mode: 'default' },
    { mode: 'future' },
    { session_id: 'beta' },
    { revision: ' ' },
    { revision: 'x'.repeat(161) },
    { choices: null },
    { sandbox: 'unrecognized' },
  ]) {
    assert.equal(parse(patch), undefined)
  }
  assert.equal(parse({ revision: 'x'.repeat(160) })?.revision.length, 160)
  assert.equal(parse({ profile: 'audit' })?.profile, undefined)
  for (const profile of ['.private', '../audit', 'a;b', 'custom\nprofile', '-foo', 'x'.repeat(65)])
    assert.equal(parse({ mode: 'custom', profile })?.profile, undefined)
  state.policy = { mode: 'custom', profile: 'audit-2_0', sandbox: 'readOnly', choices: [] }
  await open()
  const current = policy.snapshot(r)!
  assert.equal(current.profile, 'audit-2_0')
  assert.equal(current.sandbox, 'readOnly')
  assert.deepEqual(menuModes(current), ['custom'])
  assert.equal(policy.writable(r), false)
  assert.equal(await policy.set(r, current, 'on-request'), false)
  assert.deepEqual(calls(write), [])
  assert.deepEqual(
    menuModes(parse({ choices: ['plan', 'full-access', 'full-access', 'custom', 'x'] })!),
    ['on-request', 'full-access'],
  )
})

test('CC mirrors real host choices, read-only hosts and empty lists cannot switch', async (t) => {
  const { r, policy, calls, open, state } = await fixture(t, 'cc', [read])
  await open()
  assert.deepEqual(menuModes(policy.snapshot(r)!), ['default', 'plan'])
  assert.equal(await policy.set(r, policy.snapshot(r)!, 'plan'), false)
  for (const mode of ccModes) {
    state.policy = { mode, choices: [], sandbox: undefined }
    await policy.read(r)
    assert.equal(policy.snapshot(r)?.mode, mode)
    assert.equal(policy.snapshot(r)?.sandbox, undefined)
    assert.equal(policy.writable(r), false)
  }
  state.policy = { mode: 'on-request', choices: [] }
  await policy.read(r)
  assert.equal(policy.snapshot(r), undefined)
  assert.deepEqual(calls(write), [])
  const writable = await fixture(t, 'cc')
  writable.state.policy.choices = []
  await writable.open()
  assert.equal(writable.policy.writable(writable.r), false)
})

const planExit = 'permission.plan-exit'
const plan = (plan_exit: string, revision: string) => ({
  mode: 'plan', choices: [], sandbox: undefined, plan_exit, revision,
})
const exitBody = (session_id: string, plan_exit: string, revision: string) => ({
  session_id, mode: 'plan', plan_exit, revision,
})
async function exitFixture(t: TestContext) {
  const f = await fixture(t, 'cc', [read, write, planExit])
  f.state.policy = plan('request', 'p1')
  f.hooks[write] = async ({ session_id }) => snapshot(session_id, f.state.policy)
  await f.open()
  return f
}

test('CC Plan exit requires a negotiated per-session offer, never an ordinary mode change', async t => {
  const { r, state, policy, calls, agent, c } = await exitFixture(t)
  assert.deepEqual(calls(read), [{ session_id: r.id }])
  assert.equal(policy.offersPlanExit(r), true)
  const first = policy.snapshot(r)!
  r.phase = 'running'
  assert.equal(await policy.requestPlanExit(r, first), false)
  r.phase = 'completed'
  state.policy = { ...plan('waiting', 'p2'), choices: ['default'] }
  await policy.read(r)
  assert.equal(policy.offersPlanExit(r), false)
  assert.equal(await policy.requestPlanExit(r, first), false)
  assert.equal(await policy.set(r, policy.snapshot(r)!, 'default'), false)
  state.policy = plan('confirm', 'p3')
  await policy.read(r)
  assert.equal(policy.planExitConfirmation(r), undefined)
  state.policy = plan('request', 'p4')
  await policy.read(r)
  agent.capabilities = agent.capabilities.filter(x => x !== planExit)
  await c.refresh()
  await policy.read(r)
  assert.deepEqual(calls(read).at(-1), { session_id: r.id })
  assert.equal(await policy.requestPlanExit(r, policy.snapshot(r)!), false)
  assert.deepEqual(calls(write), [])
  for (const bad of [
    { plan_exit: 'other' }, { mode: 'default' }, { sandbox: 'workspaceWrite' }, { session_id: 'other' },
  ]) assert.equal(parsePermissions(r, snapshot(r.id, { ...state.policy, ...bad })), undefined)
})

test('a phone requests Plan exit once, polls, confirms a fresh revision once and displays actual Desktop mode', async t => {
  t.mock.timers.enable({ apis: ['Date', 'setInterval'], now: Date.now() })
  const { c, r, policy, state, calls, hooks } = await exitFixture(t)
  r.draft = 'keep this unsent'
  const first = policy.snapshot(r)!
  state.policy = plan('waiting', 'p2')
  const attempt = policy.requestPlanExit(r, first)
  assert.equal(await policy.requestPlanExit(r, first), false)
  assert.equal(await attempt, true)
  assert.equal(policy.changing(r), true)
  assert.equal(c.canPost(r), false)
  assert.equal(policy.planExitConfirmation(r), undefined)
  t.mock.timers.tick(700)
  await flush()
  assert.equal(calls(read).length, 2)
  state.policy = plan('confirm', 'p3')
  state.phase = 'running'
  t.mock.timers.tick(700)
  await flush()
  const prompt = policy.snapshot(r)!
  assert.equal(prompt.revision, 'p3')
  assert.equal(policy.planExitConfirmation(r), prompt)
  const decide = (choice: 'confirm' | 'cancel') => policy.answerPlanExit(r, prompt, choice)
  await policy.read(r)
  assert.equal(policy.planExitConfirmation(r), prompt)
  assert.deepEqual(calls(write), [exitBody(r.id, 'request', 'p1')])
  hooks[write] = async () => snapshot(r.id, plan('waiting', 'p4'))
  state.policy = { mode: 'auto', revision: 'p5', sandbox: undefined, choices: ['plan'] }
  const yes = decide('confirm')
  assert.equal(c.store.getState().transcript?.planExit, undefined)
  assert.equal(await decide('cancel'), false)
  assert.equal(await yes, true)
  assert.equal(policy.snapshot(r)?.mode, 'auto')
  assert.equal(policy.changing(r), false)
  assert.deepEqual(calls(write), [exitBody(r.id, 'request', 'p1'), exitBody(r.id, 'confirm', 'p3')])
  assert.deepEqual(calls('approval.decision'), [])
  assert.deepEqual(calls('message.send'), [])
  assert.equal(r.draft, 'keep this unsent')
})

test('the exit dialog is a stable view of one request and closes on the first Desktop readback without a phone decision', async t => {
  t.mock.timers.enable({ apis: ['Date', 'setInterval'], now: Date.now() })
  const { c, r, state, policy, calls } = await exitFixture(t)
  const events: (string | undefined)[] = []
  const visible = () => c.store.getState().transcript?.planExit
  t.after(c.store.subscribe(s => s.transcript?.planExit, prompt => events.push(prompt?.revision)))
  state.policy = plan('waiting', 'p2')
  await policy.requestPlanExit(r, policy.snapshot(r)!)
  state.policy = plan('confirm', 'p3')
  const tick = async () => { t.mock.timers.tick(700); await flush() }
  await tick()
  const prompt = visible()!
  assert.equal(prompt.revision, 'p3')
  const remounted: (string | undefined)[] = []
  t.after(c.store.subscribe(s => s.transcript?.planExit, p => remounted.push(p?.revision), { fireImmediately: true }))
  for (let i = 0; i < 4; i++) {
    await tick()
    assert.equal(visible(), prompt)
  }
  assert.deepEqual(events, ['p3'])
  state.policy = { mode: 'auto', choices: ['plan'], revision: 'p4', sandbox: undefined }
  await tick()
  assert.equal(visible(), undefined)
  assert.equal(policy.snapshot(r)?.mode, 'auto')
  assert.deepEqual(events, ['p3', undefined])
  assert.deepEqual(remounted, events)
  assert.equal(await policy.answerPlanExit(r, prompt, 'confirm'), false)
  assert.equal(await policy.answerPlanExit(r, prompt, 'cancel'), false)
  assert.deepEqual(calls(write), [exitBody(r.id, 'request', 'p1')])
})

test('the exit dialog disappears on disconnect, expiry, Desktop handoff or a different request without cancelling', async t => {
  for (const reason of ['offline', 'expired', 'desktop', 'another']) {
    const { c, r, state, policy, calls, hooks } = await exitFixture(t)
    state.policy = plan('confirm', 'p2')
    await policy.requestPlanExit(r, policy.snapshot(r)!)
    const prompt = c.store.getState().transcript?.planExit!
    assert.equal(prompt.revision, 'p2')
    if (reason === 'offline') hooks[read] = async () => { throw Error('offline') }
    if (reason === 'expired') hooks[read] = async () => frame('session.result', { code: 'not_available' })
    if (reason === 'desktop') state.policy = plan('desktop', 'p3')
    if (reason === 'another') state.policy = plan('confirm', 'p3')
    await policy.read(r)
    assert.equal(c.store.getState().transcript?.planExit, undefined, reason)
    delete hooks[read]
    state.policy = plan('confirm', 'p2')
    if (!c.online) await c.connect()
    await policy.read(r)
    assert.equal(c.store.getState().transcript?.planExit, undefined, reason)
    assert.equal(await policy.answerPlanExit(r, prompt, 'cancel'), false, reason)
    assert.deepEqual(calls(write), [exitBody(r.id, 'request', 'p1')])
  }
})

test('an immediate exit prompt is checked again before offering cancel, which keeps Plan and reads its new revision', async t => {
  const { r, policy, state, calls } = await exitFixture(t)
  state.policy = plan('confirm', 'p2')
  await policy.requestPlanExit(r, policy.snapshot(r)!)
  assert.equal(calls(read).length, 2)
  const prompt = policy.planExitConfirmation(r)!
  const decide = (choice: 'confirm' | 'cancel') => policy.answerPlanExit(r, prompt, choice)
  state.policy = plan('request', 'p3')
  assert.equal(await decide('cancel'), true)
  assert.equal(await decide('confirm'), false)
  assert.equal(calls(read).length, 3)
  assert.equal(policy.snapshot(r)?.mode, 'plan')
  assert.equal(policy.snapshot(r)?.revision, 'p3')
  assert.equal(policy.offersPlanExit(r), true)
  assert.deepEqual(calls(write), [exitBody(r.id, 'request', 'p1'), exitBody(r.id, 'cancel', 'p2')])
})

test('CC leaves real plans, unavailable plans, stale revisions and ambiguous request replies to Desktop', async t => {
  for (const stage of ['desktop', 'unchanged', 'rejected', 'replaced', 'lost', 'other']) {
    const { r, policy, state, calls, hooks } = await exitFixture(t)
    state.policy = plan('confirm', 'p3')
    hooks[write] = async () => stage === 'rejected' ? frame('session.result', { code: 'rejected_or_unknown' }) :
      snapshot(stage === 'other' ? 'other' : r.id, stage === 'replaced' ? plan('confirm', 'p2') :
        stage === 'desktop' ? plan('desktop', 'p2') : plan('waiting', 'p2'))
    await policy.requestPlanExit(r, policy.snapshot(r)!)
    if (stage === 'lost') {
      hooks[read] = async () => frame('session.result', { code: 'not_available' })
      await policy.read(r)
      delete hooks[read]
    }
    if (stage === 'unchanged') state.policy = plan('confirm', 'p2')
    await policy.read(r)
    assert.equal(policy.planExitConfirmation(r), undefined, stage)
    assert.equal(policy.changing(r), false, stage)
    assert.equal(policy.snapshot(r)?.mode, 'plan')
    assert.deepEqual(calls(write), [exitBody(r.id, 'request', 'p1')])
  }
})

test('Plan exit cannot be confirmed from an earlier foreground visit, different chat, device or stale prompt', async t => {
  for (const reason of ['background', 'chat', 'device', 'changed', 'approval']) {
    const { c, r, other, open, policy, state, calls, hooks } = await exitFixture(t)
    state.policy = plan('confirm', 'p2')
    await policy.requestPlanExit(r, policy.snapshot(r)!)
    const prompt = policy.planExitConfirmation(r)!
    const decide = (choice: 'confirm' | 'cancel') => policy.answerPlanExit(r, prompt, choice)
    assert.equal(c.store.getState().transcript?.planExit, prompt, reason)
    if (reason === 'background') {
      c.setForeground(false)
      assert.equal(c.store.getState().transcript?.planExit, undefined)
      c.setForeground(true)
      await flush()
    } else if (reason === 'chat') {
      await open(other)
      await open(r)
    } else if (reason === 'device') {
      await c.select(c.desktops[1])
      await open(c.all[0])
    } else if (reason === 'changed') {
      const next = Promise.withResolvers<Json>()
      hooks[read] = () => next.promise
      const refreshing = policy.read(r)
      const late = decide('confirm')
      next.resolve(snapshot(r.id, plan('confirm', 'p3')))
      await refreshing
      assert.equal(await late, false)
    } else {
      Object.assign(r, { pending: {} })
      await policy.read(r)
    }
    assert.equal(await decide('confirm'), false, reason)
    assert.equal(await decide('cancel'), false, reason)
    const room = c.active!
    assert.equal(c.store.getState().transcript?.planExit, undefined, reason)
    assert.equal(policy.planExitConfirmation(room), undefined, reason)
    assert.deepEqual(calls(write), [exitBody(r.id, 'request', 'p1')])
  }
})

test('a rejected Plan exit decision is read back without replaying it or offering the old prompt again', async t => {
  const { r, policy, state, calls, hooks } = await exitFixture(t)
  state.policy = plan('confirm', 'p2')
  await policy.requestPlanExit(r, policy.snapshot(r)!)
  const prompt = policy.planExitConfirmation(r)!
  const decide = (choice: 'confirm' | 'cancel') => policy.answerPlanExit(r, prompt, choice)
  hooks[write] = async () => frame('session.result', { code: 'rejected_or_unknown' })
  assert.equal(await decide('confirm'), false)
  await policy.read(r)
  assert.equal(policy.planExitConfirmation(r), undefined)
  assert.equal(policy.snapshot(r)?.mode, 'plan')
  assert.equal(policy.notice(r), 'rechecked')
  assert.deepEqual(calls(write), [exitBody(r.id, 'request', 'p1'), exitBody(r.id, 'confirm', 'p2')])
})

test('a confirmation acknowledged as waiting never implies an exit, and the next poll reads the Desktop choice', async t => {
  t.mock.timers.enable({ apis: ['Date', 'setInterval'], now: Date.now() })
  const { c, r, policy, state, calls } = await exitFixture(t)
  state.policy = plan('waiting', 'p2')
  await policy.requestPlanExit(r, policy.snapshot(r)!)
  state.policy = plan('confirm', 'p3')
  await policy.read(r)
  const prompt = policy.planExitConfirmation(r)!
  const decide = (choice: 'confirm' | 'cancel') => policy.answerPlanExit(r, prompt, choice)
  state.policy = plan('waiting', 'p4')
  assert.equal(await decide('confirm'), false)
  r.draft = 'do not send while waiting'
  assert.equal(policy.snapshot(r)?.mode, 'plan')
  assert.equal(c.canPost(r), false)
  state.policy = { mode: 'acceptEdits', revision: 'p5', sandbox: undefined, choices: ['plan'] }
  t.mock.timers.tick(700)
  await flush()
  assert.equal(policy.snapshot(r)?.mode, 'acceptEdits')
  assert.equal(c.canPost(r), true)
  assert.equal(calls(write).length, 2)
  assert.deepEqual(calls('message.send'), [])
})

test('leaving while awaiting the exit request or losing permission.set invalidates the pending confirmation', async t => {
  const { r, policy, c, agent, state, calls, hooks, open } = await exitFixture(t)
  const late = Promise.withResolvers<Json>()
  hooks[write] = () => late.promise
  const attempt = policy.requestPlanExit(r, policy.snapshot(r)!)
  c.back()
  state.policy = plan('confirm', 'p2')
  await open(r)
  late.resolve(snapshot(r.id, state.policy))
  assert.equal(await attempt, false)
  assert.equal(policy.planExitConfirmation(r), undefined)
  state.policy = plan('request', 'p3')
  await policy.read(r)
  state.policy = plan('confirm', 'p4')
  hooks[write] = async () => snapshot(r.id, state.policy)
  await policy.requestPlanExit(r, policy.snapshot(r)!)
  const prompt = policy.planExitConfirmation(r)!
  const decide = (choice: 'confirm' | 'cancel') => policy.answerPlanExit(r, prompt, choice)
  agent.capabilities = agent.capabilities.filter(x => x !== write)
  await c.refresh()
  assert.equal(await decide('confirm'), false)
  agent.capabilities.push(write)
  await c.refresh()
  assert.equal(await decide('confirm'), false)
  assert.equal(policy.planExitConfirmation(r), undefined)
  assert.deepEqual(calls(write), [exitBody(r.id, 'request', 'p1'), exitBody(r.id, 'request', 'p3')])
})

test('plan exit is a negotiated capability, normal switches send only the requested mode', async t => {
  const legacy = await fixture(t, 'cc', [read, write])
  await legacy.open()
  assert.deepEqual(legacy.calls(read), [{ session_id: legacy.r.id }])
  const cli = await fixture(t, 'cc', [read, write, planExit, 'session.origins'])
  cli.c.project(cli.r)!.origin = 'cli'
  await cli.open()
  assert.deepEqual(cli.calls(read), [{ session_id: cli.r.id }])
  const { r, open, policy, calls, hooks } = await fixture(t, 'cc', [read, write, planExit])
  hooks[write] = async () => snapshot(r.id, plan('request', 'p1'))
  await open()
  assert.equal(await policy.set(r, policy.snapshot(r)!, 'plan'), true)
  assert.equal(policy.offersPlanExit(r), true)
  assert.deepEqual(calls(write), [{ session_id: r.id, mode: 'plan', revision: 'r1' }])
})

test('writes require a confirmed idle state, a current revision and a different offered mode', async (t) => {
  const { r, open, policy, state, calls } = await fixture(t)
  await open()
  const value = policy.snapshot(r)!
  assert.equal(policy.canSet(r, value, 'approve-for-me'), true)
  assert.equal(policy.canSet(r, value, 'on-request'), false)
  assert.equal(policy.canSet(r, value, 'plan'), false)
  const original = { ...r }
  for (const patch of [
    { loaded: false },
    { phase: 'unknown' },
    { phase: 'pending' },
    { phase: 'waiting' },
    { phase: 'running' },
    { pending: {} },
    { queue: [{ text: 'old' }] },
    { action: 'message.send' },
    { outgoing: 'old' },
    { uncertain: true },
  ]) {
    Object.assign(r, patch)
    assert.equal(await policy.set(r, value, 'approve-for-me'), false)
    for (const key of Object.keys(patch)) Object.assign(r, { [key]: original[key as keyof Room] })
  }
  state.policy.revision = 'r2'
  await policy.read(r)
  assert.equal(await policy.set(r, value, 'approve-for-me'), false)
  assert.deepEqual(calls(write), [])
})

test('taps submit once, guard the draft and use the confirmed policy, never posting a message', async (t) => {
  const { r, c, policy, open, calls, hooks } = await fixture(t)
  await open()
  assert.deepEqual(calls(read), [{ session_id: r.id }])
  const wait = Promise.withResolvers<Json>()
  hooks[write] = () => wait.promise
  r.draft = 'local only'
  r.pick = { model: 'm', effort: 'medium' }
  const shown = policy.snapshot(r)!
  const attempt = policy.set(r, shown, 'approve-for-me')
  assert.equal(policy.changing(r), true)
  assert.equal(policy.snapshot(r), shown)
  assert.equal(c.canPost(r), false)
  await c.send(r)
  assert.equal(await policy.set(r, shown, 'approve-for-me'), false)
  await policy.read(r)
  assert.equal(calls(read).length, 1)
  assert.deepEqual(calls(write), [{ session_id: r.id, revision: 'r1', mode: 'approve-for-me' }])
  wait.resolve(snapshot(r.id, { mode: 'approve-for-me', revision: 'r2', sandbox: 'readOnly' }))
  assert.equal(await attempt, true)
  assert.equal(policy.snapshot(r)?.mode, 'approve-for-me')
  assert.equal(policy.snapshot(r)?.sandbox, 'readOnly')
  assert.equal(policy.snapshot(r)?.revision, 'r2')
  assert.equal(policy.changing(r), false)
  assert.equal(r.draft, 'local only')
  assert.deepEqual(r.pick, { model: 'm', effort: 'medium' })
  assert.deepEqual(calls('message.send'), [])
  assert.deepEqual(calls('approval.decision'), [])
})

test('rejections and unknown results trigger exactly one read, never replaying the write', async (t) => {
  for (const response of [
    async () => frame('session.result', { accepted: false, code: 'rejected_or_unknown' }),
    async () => snapshot('beta'),
  ]) {
    const { r, c, policy, state, open, calls, hooks } = await fixture(t, 'cc')
    await open()
    hooks[write] = response
    state.policy = { mode: 'plan', revision: 'r2', choices: [], sandbox: undefined }
    assert.equal(await policy.set(r, policy.snapshot(r)!, 'plan'), false)
    assert.equal(policy.snapshot(r)?.mode, 'plan')
    assert.equal(policy.notice(r), 'rechecked')
    assert.equal(c.online, true)
    assert.equal(calls(read).length, 2)
    assert.equal(calls(write).length, 1)
    assert.equal(r.uncertain, undefined)
  }
})
test('a different readback wins and a failed reread invalidates the stale value', async (t) => {
  const { r, policy, open, calls, hooks } = await fixture(t)
  await open()
  hooks[write] = async () => snapshot(r.id, { revision: 'r2', mode: 'approve-for-me' })
  assert.equal(await policy.set(r, policy.snapshot(r)!, 'full-access'), false)
  assert.equal(policy.notice(r), 'different')
  assert.equal(policy.snapshot(r)?.mode, 'approve-for-me')
  assert.equal(calls(read).length, 1)
  delete hooks[write]
  hooks[read] = async () => frame('session.result', { accepted: false, code: 'not_available' })
  assert.equal(await policy.set(r, policy.snapshot(r)!, 'on-request'), false)
  assert.equal(policy.snapshot(r), undefined)
  assert.equal(policy.notice(r), 'unavailable')
  assert.equal(calls(read).length, 2)
  assert.equal(calls(write).length, 2)
})

test('the foreground poll coalesces reads without pausing the session stream, then revalidates taps', async (t) => {
  t.mock.timers.enable({ apis: ['Date', 'setInterval'], now: Date.now() })
  const { r, policy, state, hooks, open, calls } = await fixture(t)
  await open()
  const first = policy.snapshot(r)!
  const wait = Promise.withResolvers<Json>()
  hooks[read] = () => wait.promise
  const tick = async (ms: number) => {
    t.mock.timers.tick(ms)
    await flush()
  }
  await tick(1750)
  assert.equal(calls(read).length, 1)
  await tick(350)
  assert.equal(calls(read).length, 2)
  const refresh = policy.read(r)
  const tap = policy.set(r, first, 'full-access')
  state.phase = 'running'
  state.text = 'partial'
  await tick(1400)
  assert.equal(r.live, 'partial')
  state.text = 'still streaming'
  await tick(700)
  assert.equal(r.live, 'still streaming')
  assert.equal(calls(read).length, 2)
  wait.resolve(snapshot(r.id, { revision: 'r2', mode: 'approve-for-me' }))
  await refresh
  assert.equal(await tap, false)
  assert.equal(calls(write).length, 0)
  assert.equal(policy.snapshot(r)?.revision, 'r2')
})

test('leaving a room, revisiting it or switching devices rejects late responses, even for the same id', async (t) => {
  const { c, policy, hooks, open, r, other, state, calls } = await fixture(t)
  await open()
  const late = Promise.withResolvers<Json>()
  hooks[read] = () => late.promise
  const old = policy.read(r)
  c.back()
  assert.equal(policy.snapshot(r), undefined)
  delete hooks[read]
  state.policy.revision = 'r3'
  await open(other)
  assert.equal(policy.snapshot(other)?.session_id, other.id)
  await open()
  late.resolve(snapshot(r.id, { revision: 'stale' }))
  await old
  assert.equal(policy.snapshot(r)?.revision, 'r3')
  const pending = Promise.withResolvers<Json>()
  hooks[write] = () => pending.promise
  const attempt = policy.set(r, policy.snapshot(r)!, 'approve-for-me')
  await c.select(c.desktops[1])
  const replacement = c.all[0]
  assert.equal(replacement.id, r.id)
  assert.notEqual(replacement.key, r.key)
  state.policy.revision = 'device-b'
  await open(replacement)
  pending.resolve(frame('session.result', { accepted: false }))
  assert.equal(await attempt, false)
  assert.equal(policy.snapshot(replacement)?.revision, 'device-b')
  assert.equal(policy.snapshot(r), undefined)
  assert.equal(calls(read).length, 5)
})
test('foreground restore resynchronizes but loss of capability or transport clears policy', async (t) => {
  const { c, r, policy, open, agent, state, hooks, calls } = await fixture(t)
  await open()
  c.setForeground(false)
  assert.equal(policy.snapshot(r), undefined)
  state.policy.revision = 'r2'
  c.setForeground(true)
  await flush()
  assert.equal(policy.snapshot(r)?.revision, 'r2')
  agent.capabilities = agent.capabilities.filter((x) => x !== read)
  await c.refresh()
  assert.equal(policy.snapshot(r), undefined)
  assert.equal(calls(read).length, 2)
  agent.capabilities.push(read)
  await c.refresh()
  await flush()
  assert.equal(policy.snapshot(r)?.revision, 'r2')
  hooks[write] = async () => {
    throw Error('offline')
  }
  assert.equal(await policy.set(r, policy.snapshot(r)!, 'approve-for-me'), false)
  assert.equal(c.online, false)
  assert.equal(policy.snapshot(r), undefined)
  await c.connect()
  await flush()
  assert.equal(policy.snapshot(r)?.revision, 'r2')
  assert.equal(calls(write).length, 1)
})

test('AGY offers all three presets when delegated and never invents a missing choice', async (t) => {
  const { r, state, hooks, open, policy, calls } = await fixture(t, 'agy')
  const preset = { sandbox: undefined, mode: 'turbo', choices: ['review', 'auto', 'turbo'] }
  state.policy = preset
  await open()
  const initial = policy.snapshot(r)!
  assert.equal(initial.mode, 'turbo')
  assert.deepEqual(initial.choices, ['review', 'auto', 'turbo'])
  assert.equal(await policy.set(r, initial, 'turbo'), false)
  hooks[write] = async () => snapshot(r.id, { ...preset, mode: 'review', revision: 'r2' })
  assert.equal(await policy.set(r, initial, 'review'), true)
  hooks[write] = async () => snapshot(r.id, { ...preset, revision: 'r3' })
  assert.equal(await policy.set(r, policy.snapshot(r)!, 'turbo'), true)
  assert.equal(await policy.set(r, initial, 'auto'), false)
  state.policy = { sandbox: undefined, mode: 'review', revision: 'r4', choices: ['review', 'auto'] }
  await policy.read(r)
  assert.equal(await policy.set(r, policy.snapshot(r)!, 'turbo'), false)
  assert.deepEqual(calls(write), [
    { session_id: r.id, mode: 'review', revision: 'r1' },
    { session_id: r.id, mode: 'turbo', revision: 'r2' },
  ])
  state.policy = { sandbox: undefined, mode: 'auto', revision: 'r3', choices: [] }
  await policy.read(r)
  assert.equal(policy.snapshot(r)?.mode, 'auto')
  assert.equal(policy.writable(r), false)
  for (const mode of ['plan', 'on-request', 'other']) {
    assert.equal(parsePermissions(r, snapshot(r.id, { ...preset, mode })), undefined)
  }
  assert.equal(parsePermissions(r, snapshot(r.id, { mode: 'review' })), undefined)
})

test('a lost native handle during a permission change reconnects before reading and never repeats a write', async (t) => {
  const { c, r, state, hooks, open, policy, calls } = await fixture(t, 'agy')
  state.policy = { sandbox: undefined, mode: 'review', choices: ['review', 'auto'] }
  await open()
  hooks[write] = async () => { throw new Error('invalid_frame') }
  assert.equal(await policy.set(r, policy.snapshot(r)!, 'auto'), false)
  assert.equal(c.online, false)
  assert.equal(policy.snapshot(r), undefined)
  assert.equal(calls(read).length, 1)
  state.policy = { sandbox: undefined, mode: 'auto', revision: 'r2', choices: [] }
  await c.connect()
  await flush()
  assert.equal(c.online, true)
  assert.equal(policy.snapshot(r)?.mode, 'auto')
  assert.equal(calls(write).length, 1)
})

test('AGY requests origin only with negotiated support, choosing the default restores inheritance', async (t) => {
  const { r, state, hooks, open, policy, calls } = await fixture(t, 'agy', [read, write, 'permission.origin'])
  state.policy = { sandbox: undefined, mode: 'review', choices: ['review', 'auto', 'turbo'],
    origin: 'conversation', default_mode: 'turbo' }
  await open()
  assert.deepEqual(calls(read), [{ session_id: r.id }])
  hooks[write] = async () => snapshot(r.id, { ...state.policy, revision: 'r2', origin: 'global', mode: 'turbo' })
  assert.equal(await policy.set(r, policy.snapshot(r)!, 'turbo'), true)
  assert.deepEqual(calls(write), [{ session_id: r.id, mode: 'turbo', revision: 'r1',
    reset_to_default: true }])
  assert.equal(policy.snapshot(r)?.origin, 'global')
  assert.equal(parsePermissions(r, snapshot(r.id, { ...state.policy, origin: 'project' })), undefined)
  assert.equal(parsePermissions(r, snapshot(r.id, { ...state.policy, default_mode: 'plan' })), undefined)
})

test('staging Codex while busy leaves the live turn untouched, then uses a fresh idle revision before sending',async t=>{
 const {c,open,r,calls,state,policy,hooks}=await fixture(t)
 state.phase='running'
 state.policy={mode:'full-access',choices:[]}
 await open()
 const value=policy.snapshot(r)!
 assert.equal(policy.writable(r),false)
 assert.deepEqual(policy.menu(r,value),['on-request','approve-for-me','full-access'])
 assert.equal(await policy.choose(r,value,'on-request'),true)
 assert.equal(policy.snapshot(r)?.mode,'full-access')
 assert.equal(calls(write).length,0)
 state.phase=r.phase='completed'
 state.policy={mode:'full-access',revision:'idle'}
 const order:string[]=[]
 hooks[write]=async body=>{order.push('mode');return snapshot(r.id,{mode:body.mode,revision:'changed'})}
 hooks['message.send']=async()=>{order.push('send');return frame('session.result',{accepted:true,code:'submitted'})}
 r.draft='next'
 await c.send(r)
 assert.deepEqual(calls(write),[{session_id:r.id,mode:'on-request',revision:'idle'}])
 assert.deepEqual(order,['mode','send'])
 assert.equal(r.nextPermission,undefined)
})

test('CC applies the next choice to the first queued message without changing an active request',async t=>{
 const {c,open,r,calls,state,policy,hooks}=await fixture(t,'cc')
 state.phase='running'
 state.policy={mode:'auto',sandbox:undefined,choices:[]}
 await open()
 assert.equal(await policy.choose(r,policy.snapshot(r)!,'acceptEdits'),true)
 r.draft='next'
 c.enqueue(r)
 assert.equal(calls(write).length,0)
 state.phase=r.phase='completed'
 state.policy={mode:'auto',sandbox:undefined,choices:['default','acceptEdits'],revision:'idle'}
 hooks[write]=async body=>snapshot(r.id,{...state.policy,mode:body.mode,revision:'new'})
 hooks['message.send']=async()=>frame('session.result',{accepted:true,code:'submitted'})
 await c.advance(r)
 assert.equal(calls(write).length,1)
 assert.equal(calls('message.send')[0]?.text,'next')
 assert.equal(r.queue.length,0)
})

test('permission errors, stale offers and desktop changes preserve the message and never repeat a write',async t=>{
 for(const what of ['unknown','other-mode','unavailable','new-turn','switch','loss']){
  const {c,open,other,r,calls,state,policy,hooks}=await fixture(t)
  state.phase='running'
  state.policy={mode:'on-request',choices:[]}
  await open()
  assert.equal(await policy.choose(r,policy.snapshot(r)!,'full-access'),true)
  state.phase=r.phase='completed'
  state.policy=what==='other-mode'?{mode:'approve-for-me'}:what==='unavailable'?{choices:[]}: {}
  if(what==='new-turn')r.turn='another'
  if(what==='switch')hooks[read]=async()=>{delete hooks[read];c.open(other);return snapshot(r.id)}
  if(what==='loss')hooks[read]=async()=>frame('error',{})
  r.draft='keep'
  await c.send(r)
  await c.send(r)
  assert.equal(calls('message.send').length,0,what)
  assert.equal(r.draft,'keep')
  assert.equal(calls(write).length,what==='unknown'?1:0,what)
 }
})

for (const [agent, mode, elevated] of [
  ['codex', 'on-request', 'full-access'],
  ['cc', 'default', 'bypassPermissions'],
  ['agy', 'review', 'turbo'],
] as const) {

  test(`${agent} offers local presets during incomplete sync without changing the current mode`, async t => {
    const { r, state, open, policy, calls } = await fixture(t, agent)
    state.policy = { mode, sandbox: undefined, choices: [] }
    await open()
    for (const patch of [
      { phase: 'running', loaded: false }, { phase: 'waiting' }, { phase: 'pending' },
      { phase: 'unknown', uncertain: true }, { phase: 'completed', loaded: false },
      { phase: 'completed' }, { phase: 'cancelled' }, { phase: 'failed' },
    ]) {
      Object.assign(r, { loaded: true, uncertain: false }, patch)
      const value = policy.snapshot(r)!
      assert.equal(policy.canStage(r, value), true, JSON.stringify(patch))
      assert.equal(policy.canSet(r, value, elevated), false)
      assert.equal(policy.menu(r, value).includes(elevated), true)
      assert.equal(await policy.choose(r, value, elevated), true)
      assert.equal(policy.snapshot(r)?.mode, mode)
      assert.equal(r.nextPermission?.mode, elevated)
      assert.equal(policy.needsReview(r), false)
      assert.equal(await policy.choose(r, value, mode), true)
      assert.equal(r.nextPermission, undefined)
    }
    assert.deepEqual(calls(write), [])
    assert.deepEqual(calls('approval.decision'), [])
    assert.deepEqual(calls('message.send'), [])
  })

  test(`${agent} binds a waiting preset to exactly the first new turn`, async t => {
    const { c, r, state, open, policy, calls, hooks } = await fixture(t, agent)
    state.policy = { mode, sandbox: undefined, choices: agent === 'agy' ? [] : [mode] }
    await open()
    hooks['message.send'] = async () => frame('session.result', { accepted: true, code: 'submitted' })
    r.draft = 'first'
    await c.send(r)
    assert.equal(r.phase, 'waiting')
    assert.equal(await policy.choose(r, policy.snapshot(r)!, elevated), true)
    assert.equal(r.nextPermission?.turn, '')
    await c.read(r)
    assert.equal(r.nextPermission?.turn, '')
    hooks['session.history'] = async () => frame('session.page', {
      session_id: r.id, entries: [{ step: 1, role: 'user', text: 'first' }],
    })
    let turn = 'first-new-turn'
    hooks['session.read'] = async () => frame('message.delta', {
      session_id: r.id, turn_id: turn, state: 'completed', final: true,
      step: 2, offset: 0, reset: true, text: '',
    })
    await c.read(r)
    assert.equal(r.nextPermission?.turn, turn)
    assert.equal(calls(write).length, 0)
    state.policy = { mode, sandbox: undefined, revision: 'idle', choices: [elevated] }
    hooks[write] = async () => snapshot(r.id, { ...state.policy, mode: elevated, revision: 'applied' })
    if (agent === 'cc') {
      turn = 'other-desktop-turn'
      await c.read(r)
      assert.equal(policy.needsReview(r), true)
      r.draft = 'second'
      await c.send(r)
      assert.deepEqual(calls(write), [])
      assert.equal(calls('message.send').length, 1)
      assert.equal(r.draft, 'second')
      assert.equal(await policy.choose(r, policy.snapshot(r)!, elevated), true)
    }
    r.draft = 'second'
    await c.send(r)
    assert.deepEqual(calls(write), [{ session_id: r.id, mode: elevated, revision: 'idle' }])
    assert.deepEqual(calls('message.send').map(x => x.text), ['first', 'second'])
    assert.equal(policy.snapshot(r)?.mode, elevated)
    assert.equal(r.nextPermission, undefined)
  })
}

test('a preset during missing history and missing turn waits for both to recover', async t => {
  const { c, r, open, policy, calls, state, hooks } = await fixture(t)
  hooks['session.history'] = hooks['session.read'] = async () => frame('error', {})
  state.policy = { choices: [] }
  await open()
  assert.equal(r.loaded, false)
  assert.equal(r.turn, '')
  assert.equal(await policy.choose(r, policy.snapshot(r)!, 'approve-for-me'), true)
  r.draft = 'later'
  await c.send(r)
  delete hooks['session.history']
  delete hooks['session.read']
  state.policy = { revision: 'ready' }
  await c.resync(r)
  await flush()
  assert.deepEqual(calls(write), [])
  assert.deepEqual(calls('message.send'), [])
  assert.equal(r.nextPermission?.turn, 'turn')
  hooks[write] = async () => snapshot(r.id, { mode: 'approve-for-me', revision: 'applied' })
  hooks['message.send'] = async () => frame('session.result', { accepted: true, code: 'submitted' })
  await c.send(r)
  assert.deepEqual(calls(write), [{ session_id: r.id, mode: 'approve-for-me', revision: 'ready' }])
  assert.equal(calls('message.send')[0]?.text, 'later')
})

test('a pending approval stays independent, even when the same preset is already active at send', async t => {
  const { c, r, open, policy, calls, state, hooks } = await fixture(t)
  state.policy = { choices: [] }
  const card = {
    session_id: r.id, turn_id: 'turn', instance_id: 'i', call_id: 'c', approval_id: 'a',
    expires_at_ms: Date.now() + 60000,
    details: { operation: 'command', target_kind: 'project', target: 'Demo', content: 'echo example', negative: 'decline' },
  }
  hooks['session.read'] = async () => frame('approval.request', card)
  await open()
  assert.equal(r.pending, card)
  assert.equal(await policy.choose(r, policy.snapshot(r)!, 'full-access'), true)
  r.draft = 'later'
  await c.send(r)
  assert.equal(r.pending, card)
  assert.equal(calls(write).length, 0)
  assert.equal(calls('approval.decision').length, 0)
  assert.equal(calls('message.send').length, 0)
  delete hooks['session.read']
  await c.read(r)
  state.policy = { mode: 'full-access', revision: 'desktop' }
  hooks['message.send'] = async () => frame('session.result', { accepted: true, code: 'submitted' })
  await c.send(r)
  assert.equal(calls(read).length, 2)
  assert.equal(calls(write).length, 0)
  assert.equal(calls('message.send')[0]?.text, 'later')
  assert.equal(r.nextPermission, undefined)
})

test('staging never grants custom, Plan exit, CLI or read-only hosts extra choices', async t => {
  for (const [agent, mode, caps] of [
    ['codex', 'custom', [read, write]], ['codex', 'on-request', [read]],
    ['cc', 'plan', [read, write, planExit]], ['cc', 'dontAsk', [read, write]],
    ['cc', 'default', [read, write, 'session.origins']], ['agy', 'review', [read]],
  ] as const) {
    const { c, r, state, open, policy, calls } = await fixture(t, agent, [...caps])
    state.policy = { mode, sandbox: undefined, choices: [] }
    if (mode === 'default') c.project(r)!.origin = 'cli'
    state.phase = 'running'
    await open()
    const value = policy.snapshot(r)!
    assert.equal(policy.canStage(r, value), false)
    assert.deepEqual(policy.menu(r, value), [mode])
    const target = agent === 'cc' ? 'bypassPermissions' : agent === 'agy' ? 'turbo' : 'full-access'
    assert.equal(await policy.choose(r, value, target), false)
    assert.equal(r.nextPermission, undefined)
    assert.deepEqual(calls(write), [])
  }
})

const agyBusy = {
  mode: 'review', sandbox: undefined, revision: 'busy', choices: [],
  origin: 'conversation', default_mode: 'auto',
}
const agyIdle = { ...agyBusy, revision: 'idle', choices: ['review', 'auto', 'turbo'] }
const agyCaps = [read, write, 'permission.origin', 'message.steer']
const submitted = async () => frame('session.result', { accepted: true, code: 'submitted' })

test('AGY steering leaves staged permissions alone, then a new message restores actual inheritance', async t => {
  for (const origin of ['project', 'global']) {
    const { c, r, calls, state, policy, hooks, open } = await fixture(t, 'agy', agyCaps)
    state.phase = 'running'
    state.policy = agyBusy
    await open()
    assert.equal(await policy.choose(r, policy.snapshot(r)!, 'auto'), true)
    const staged = r.nextPermission
    hooks['message.steer'] = submitted
    r.draft = 'guide this turn'
    assert.equal(await c.steer(r), true)
    assert.deepEqual(calls('message.steer'), [{ session_id: r.id, turn_id: 'turn', text: 'guide this turn' }])
    assert.equal(r.nextPermission, staged)
    assert.equal(policy.snapshot(r)?.mode, 'review')
    state.phase = 'completed'
    state.policy = agyIdle
    await c.read(r)
    assert.deepEqual(calls(write), [])
    assert.deepEqual(calls('message.send'), [])
    const offer = Promise.withResolvers<Json>()
    hooks[write] = () => offer.promise
    hooks['message.send'] = submitted
    r.draft = 'next turn'
    const sending = c.send(r)
    await flush()
    assert.deepEqual(calls(write), [{ session_id: r.id, mode: 'auto', revision: 'idle', reset_to_default: true }])
    assert.deepEqual(calls('message.send'), [])
    offer.resolve(snapshot(r.id, { ...agyIdle, revision: 'applied', origin, mode: 'auto' }))
    await sending
    assert.equal(policy.snapshot(r)?.origin, origin)
    assert.equal(r.nextPermission, undefined)
    assert.deepEqual(calls('message.send'), [{ session_id: r.id, text: 'next turn' }])
    assert.deepEqual(calls('approval.decision'), [])
  }
})

test('AGY remembers a two-mode grant while busy and only sends a queued override once', async t => {
  const { c, r, state, open, policy, calls, hooks } = await fixture(t, 'agy', agyCaps)
  const limited = { ...agyIdle, origin: 'project', default_mode: 'review', choices: ['review', 'auto'] }
  state.policy = limited
  await open()
  state.phase = 'running'
  await c.read(r)
  state.policy = { ...limited, choices: [], revision: 'busy' }
  await policy.read(r)
  const value = policy.snapshot(r)!
  assert.deepEqual(policy.menu(r, value), ['review', 'auto'])
  assert.equal(await policy.choose(r, value, 'turbo'), false)
  assert.equal(await policy.choose(r, value, 'auto'), true)
  r.draft = 'queued'
  c.enqueue(r)
  assert.deepEqual(calls(write), [])
  state.phase = 'completed'
  state.policy = limited
  hooks[write] = async () => snapshot(r.id, { ...limited, mode: 'auto', origin: 'conversation', revision: 'new' })
  hooks['message.send'] = submitted
  await c.read(r)
  assert.deepEqual(calls(write), [{ session_id: r.id, mode: 'auto', revision: 'idle' }])
  assert.deepEqual(calls('message.send'), [{ session_id: r.id, text: 'queued' }])
  assert.equal(r.queue.length, 0)
  assert.equal(policy.snapshot(r)?.origin, 'conversation')
})

test('AGY never answers an expired approval or applies the preset while the host is still busy', async t => {
  const { c, r, open, policy, calls, state, hooks } = await fixture(t, 'agy', agyCaps)
  state.policy = agyBusy
  const card = {
    session_id: r.id, turn_id: 'turn', instance_id: 'engine', call_id: 'tool', approval_id: 'old',
    expires_at_ms: Date.now() - 1000,
    details: { operation: 'command', target_kind: 'project', target: 'Demo', content: 'echo test', negative: 'decline' },
  }
  hooks['session.read'] = async () => frame('approval.request', card)
  await open()
  assert.equal(await policy.choose(r, policy.snapshot(r)!, 'turbo'), true)
  r.draft = 'hold'
  await c.send(r)
  assert.equal(r.pending, card)
  delete hooks['session.read']
  await c.read(r)
  await c.send(r)
  state.policy = agyIdle
  await policy.read(r)
  await c.send(r)
  assert.equal(policy.needsReview(r), true)
  assert.equal(r.draft, 'hold')
  assert.deepEqual(calls('message.send'), [])
  assert.deepEqual(calls('approval.decision'), [])
  assert.deepEqual(calls(write), [])
})

test('AGY holds the draft across loss of the host, an expired offer or changed preset semantics', async t => {
  for (const scenario of ['disconnect', 'host', 'turn', 'origin', 'new-default', 'revoked',
    'lost-read', 'stale-write', 'wrong-source', 'same-revision', 'lost-write']) {
    const { c, r, state, calls, policy, hooks, open, agent } = await fixture(t, 'agy', agyCaps)
    state.phase = 'running'
    state.policy = agyBusy
    await open()
    assert.equal(await policy.choose(r, policy.snapshot(r)!, 'auto'), true)
    state.phase = 'completed'
    state.policy = { ...agyIdle }
    await c.read(r)
    r.draft = 'keep'
    if (scenario === 'disconnect') {
      c.setForeground(false)
      c.setForeground(true)
      await flush()
    }
    if (scenario === 'host') state.policy.mode = 'turbo'
    if (scenario === 'turn') r.turn = 'later'
    if (scenario === 'origin') state.policy.origin = state.policy.default_mode = undefined
    if (scenario === 'new-default') state.policy.default_mode = 'turbo'
    if (scenario === 'revoked') state.policy.choices = ['review', 'turbo']
    if (scenario === 'lost-read') {
      hooks[read] = async () => frame('session.result', { accepted: false, code: 'not_available' })
      await policy.read(r)
      delete hooks[read]
      await policy.read(r)
    }
    if (scenario === 'lost-write') {
      agent.capabilities = agent.capabilities.filter(key => key !== write)
      await c.refresh()
    }
    hooks[write] = async () => scenario === 'stale-write'
      ? frame('session.result', { accepted: false, code: 'rejected_or_unknown' })
      : snapshot(r.id, { ...agyIdle, mode: 'auto', origin: scenario === 'wrong-source' ? 'conversation' : 'global',
          revision: scenario === 'same-revision' ? 'idle' : 'applied' })
    await c.send(r)
    await c.send(r)
    assert.equal(calls(write).length, ['stale-write', 'wrong-source', 'same-revision'].includes(scenario) ? 1 : 0, scenario)
    assert.equal(policy.needsReview(r), true, scenario)
    assert.equal(r.draft, 'keep', scenario)
    assert.deepEqual(calls('message.send'), [], scenario)
    assert.deepEqual(calls('approval.decision'), [], scenario)
  }
})

test('a missing offer, a new visit or ambiguous Desktop confirmation requires explicit reselection', async t => {
  for (const scenario of ['unoffered', 'revisit', 'desktop']) {
    const { c, r, open, policy, calls, state, hooks } = await fixture(t, 'cc')
    state.policy = { mode: 'default', sandbox: undefined, choices: [] }
    await open()
    assert.equal(await policy.choose(r, policy.snapshot(r)!, 'bypassPermissions'), true)
    if (scenario === 'revisit') {
      c.back()
      await open()
    }
    state.policy.choices = scenario === 'unoffered' ? ['plan'] : ['bypassPermissions']
    hooks[write] = async () => frame('session.result', { accepted: false, code: 'desktop_confirmation' })
    r.draft = 'keep'
    await c.send(r)
    assert.equal(policy.needsReview(r), true)
    if (scenario === 'desktop') assert.equal(policy.notice(r), 'desktop')
    state.policy.choices = ['bypassPermissions']
    await policy.read(r)
    await c.send(r)
    assert.equal(calls(write).length, scenario === 'desktop' ? 1 : 0)
    assert.equal(calls('message.send').length, 0)
    assert.equal(r.draft, 'keep')
    assert.equal(await policy.choose(r, policy.snapshot(r)!, 'default'), true)
    assert.equal(r.nextPermission, undefined)
  }
})

test('a long native model picker stays usable even without effort options', async () => {
  const { parseModel } = await import('../src/data/modelSettings.ts')
  const room = { id: 'many' } as Room
  const models = Array.from({ length: 180 }, (_, i) => ({ id: 'id-' + i, name: 'Choice ' + i, efforts: [] }))
  const body = { session_id: room.id, model: 'id-179', writable: true, revision: 'v1', models }
  const selected = parseModel(room, frame('model.snapshot', body))
  assert.equal(selected?.models?.length, 180)
  assert.deepEqual(selected?.models?.at(-1), models[179])
  assert.equal(parseModel(room, frame('model.snapshot', { ...body, models: [...models, models[0]] })), undefined)
})
