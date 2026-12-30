import { test } from 'node:test'
import { projectRows, priority } from '../src/data/projects.ts'
import { showJump, TranscriptPosition } from '../src/ui/chatScroll.ts'
import { dragAxis, drawerDrag, drawerWidth, MessageHold } from '../src/ui/chatInteraction.ts'
import assert from 'node:assert/strict'
import { Client, details, isLiveApproval, pairingSuffix, type Entry } from '../src/data/client.ts'
import { effortPreset } from '../src/data/modelSettings.ts'

test('the effort slider opens on Medium for an unset tier without creating a selection', () => {
  const levels = ['low', 'medium', 'high', 'xhigh', 'max']
  assert.equal(effortPreset(levels, ''), 'medium')
  assert.equal(effortPreset(levels), 'medium')
  assert.equal(effortPreset(levels, 'xhigh'), 'xhigh')
  assert.equal(effortPreset(['low', 'high']), 'low')
  assert.equal(effortPreset([]), '')
})

const hosts = ['A', 'B'].map((device) => ({ device, name: device, pin: 'abc', relay: '127.0.0.1:8080' }))
const capabilities = [
  'session.list',
  'session.start',
  'session.history',
  'session.stop',
  'session.continue',
  'session.read',
  'message.send',
  'message.model',
  'message.effort',
  'approval.decision',
  'approval.details',
]
function rig(name = 'codex', extra = ['session.activity', 'session.stop.all'], project = 'work') {
  const agents = [{ name, available: true, capabilities: [...capabilities, ...extra] }]
  const requests: any[] = []
  const hooks: {
    history?: (before: number, limit: number) => Promise<{ entries: Entry[]; more: boolean }>
    historyUnavailable?: boolean
    stateUnavailable?: boolean
    list?: 'unavailable' | 'empty' | 'moved'
    lostReply?: 'session.continue' | 'approval.decision'
    sendResult?: { accepted?: boolean; code: string }
    continueResult?: () => { accepted?: boolean; code: string }
    delta?: Record<string, unknown> | ((cursor: { turn_id: string; offset: number }) => Record<string, unknown>)
  } = {}
  const output = { phase: 'completed', text: '初次回复', turn: 't1', rejection: '', expired: false }
  let id = 'current'
  const approval = {
    session_id: id,
    turn_id: 't1',
    instance_id: 'instance',
    call_id: 'call',
    approval_id: 'approval',
    details: { operation: 'command', negative: 'cancel', target_kind: 'project', target: 'lab', content: 'example' },
    expires_at_ms: Date.now() + 60000,
  }
  const c = new Client({
    async call(x: any) {
      if (x.op === 'list') return { devices: hosts }
      if (x.op === 'open') return { handle: x.device, snapshot: { agents } }
      if (x.op === 'close' || x.op === 'haptic') return {}
      requests.push(x)
      const { type, body } = x
      if (type === hooks.lostReply) throw new Error('offline')
      const frame = (type: string, body: any) => ({ type, body })
      switch (type) {
        case 'device.hello':
          return frame('device.snapshot', { agents })
        case 'session.list':
          if (hooks.list === 'unavailable') return frame('session.result', { accepted: false, code: 'not_available' })
          return frame('session.snapshot', {
            agent: name,
            projects: [
              { name: 'Work', id: 'work', can_create: true },
              { name: 'Empty', id: 'empty', can_create: true,
                ...(extra.includes('session.origins') && {
                  origin: 'cli',
                  ...(body.project === 'empty' && body.intent === 'start-options' && {start_models:
                    Array.from({length:46},(_,i)=>({id:`demo/route-${i}[1m]`,name:`Route ${i}`,efforts:[]}))}),
                }),
              },
              { name: 'Locked', id: 'locked', can_create: false },
            ],
            models: [{ id: 'm', name: 'Model', efforts: ['low', 'high'] }],
            summary: extra.includes('session.activity')
              ? { as_of_ms: 1, pending: 1, running: 0, unknown: 0, incomplete: false }
              : undefined,
            sessions: hooks.list === 'empty' ? [] :
              [{ id: 'current', project: hooks.list === 'moved' ? 'locked' : project, title: 'Original', activity: 'pending' }],
          })
        case 'session.start':
          id = 'created'
          return frame('session.snapshot', {
            sessions: [{ id, project: body.project, title: 'Confirmed' }],
            agent: name,
          })
        case 'session.history':
          if (hooks.historyUnavailable) return frame('session.result', { accepted: false, code: 'not_available' })
          if (hooks.history)
            return frame('session.page', {
              session_id: id,
              ...(await hooks.history(body.before, body.limit)),
            })
          return frame('session.page', {
            session_id: id,
            entries: [{ step: 1, text: '你好', role: 'user' }],
          })
        case 'session.read':
          if (hooks.stateUnavailable) return frame('session.result', { accepted: false, code: 'not_available' })
          if (output.phase === 'pending') return frame('approval.request', { ...approval })
          if (output.phase === 'offline') throw Error('offline')
          return frame('message.delta', {
            session_id: id,
            turn_id: output.turn,
            state: output.phase,
            step: 2,
            reset: body.offset === 0,
            text: output.text,
            offset: Array.from(output.text).length + body.offset,
            final: output.phase !== 'running',
            ...(output.expired && { approval_expired: true }),
            ...(typeof hooks.delta === 'function' ? hooks.delta(body) : hooks.delta),
          })
        case 'message.send':
          if (hooks.sendResult) return frame('session.result', hooks.sendResult)
          if (output.phase === 'uncertain') throw new Error('offline')
          break
        case 'session.continue':
          if (hooks.continueResult) return frame('session.result', hooks.continueResult())
      }
      if (output.rejection) return frame('session.result', { accepted: false, code: output.rejection })
      return frame('session.result', { accepted: true, code: 'submitted' })
    },
  })
  return { c, requests, output, approval, hooks, agents }
}
test('an approval can be the first event of a new Desktop turn, including its prompt', async t => {
  for (const agent of ['codex', 'cc', 'agy'] as const) {
    const { c, approval, output, requests, hooks } = rig(agent)
    t.after(() => c.dispose())
    await c.start()
    const r = c.all[0]
    c.active = r
    await c.sync(r)
    const from = requests.length
    hooks.history = async () => ({ entries: [
      { step: 1, role: 'user', text: 'first' },
      { step: 2, role: 'assistant', text: 'done' },
      { step: 3, role: 'user', text: 'new request from the desktop' },
    ] })
    output.phase = 'pending'
    approval.turn_id = 't2'
    await c.read(r)
    assert.equal(r.pending?.turn_id, 't2', agent)
    assert.equal(r.history.at(-1)?.text, 'new request from the desktop', agent)
    await c.read(r)
    const calls = requests.slice(from)
    assert.equal(calls.filter(q => q.type === 'session.history').length, 1, agent)
    assert.ok(!calls.some(q => q.body?.wake || q.type === 'approval.decision'), agent)
  }
})
test('an old approval cannot interrupt a send waiting for the new turn', async t => {
  const {c, approval, output, requests} = rig('cc')
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  await c.sync(r)
  r.draft = 'fresh'
  output.phase = 'pending'
  await c.send(r)
  assert.equal(r.phase, 'waiting')
  assert.equal(r.pending, undefined)
  approval.turn_id = 'idle'
  await c.read(r)
  assert.equal(r.phase, 'waiting')
  assert.equal(r.pending, undefined)
  approval.turn_id = 't2'
  await c.read(r)
  assert.equal(r.phase, 'pending')
  assert.equal(r.pending?.turn_id, 't2')
  assert.equal(c.canDecide(r, r.pending!), true)
  assert.equal(requests.filter(x => x.type === 'approval.decision').length, 0)
})

test('idle cleanup releases an old decision and transcript but retains the latest replay guard', async t => {
  t.mock.timers.enable({ apis: ['Date','setInterval'], now:Date.now() })
  const { c,approval,output } = rig('cc')
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  output.phase = 'pending'
  await c.sync(r)
  const old = r.pending!
  await c.decide(r,old,'once')
  approval.turn_id = 't2'
  await c.read(r)
  const latest = r.pending!
  output.phase = 'completed'
  output.turn = 't2'
  await c.decide(r,latest,'once')
  assert.equal(c.approvalBlocked(r,old), true)
  assert.equal(c.approvalBlocked(r,latest), true)
  assert.ok(r.history.length)
  c.back()
  t.mock.timers.tick(11 * 60_000)
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(c.all[0],r)
  assert.equal(c.approvalBlocked(r,old), false)
  assert.equal(c.approvalBlocked(r,latest), true)
  assert.equal(r.loaded,false)
  assert.deepEqual(r.history,[])
})

test('clearing a CLI first-turn override still works if model discovery goes away', async t => {
  const { c,requests } = rig('cc',['session.origins','message.start-options'])
  t.after(() => c.dispose())
  await c.start()
  c.newRoom(c.groups[0],c.groups[0].projects[1])
  await new Promise(resolve => setImmediate(resolve))
  const r = c.active!
  await c.choose(r,{model:'demo/route-1[1m]',effort:''})
  assert.ok(r.pick)
  r.draft = 'untouched'
  c.project(r)!.start_models = undefined
  const count = requests.length
  await c.choose(r,undefined)
  assert.equal(r.pick,undefined)
  assert.equal(r.draft,'untouched')
  assert.equal(requests.length,count)
})

test('an unavailable Link or list freezes only the open room until a fresh authorized read', async (t) => {
  t.mock.timers.enable({ apis: ['Date', 'setInterval'], now: Date.now() })
  for (const gap of ['link', 'list', 'reconnect']) {
    const { c, requests, output, approval, hooks, agents } = rig(gap === 'list' ? 'cc' : 'agy')
    t.after(() => c.dispose())
    await c.start()
    const r = c.all[0]
    c.active = r
    output.phase = 'pending'
    await c.sync(r)
    const previous = r.pending!
    r.draft = 'keep me'
    r.queue = [{ text: 'never send' }]
    if (gap === 'list') hooks.list = 'unavailable'
    else agents[0].available = false
    if (gap === 'reconnect') await c.connect()
    else await c.refresh()
    assert.equal(c.active, r)
    assert.equal(c.thread(r), undefined)
    assert.equal(r.pending, undefined)
    assert.equal(r.phase, 'unknown')
    assert.equal(r.turn, '')
    assert.equal(r.paused, true)
    assert.equal(c.canPost(r), false)
    assert.equal(c.canDecide(r, previous), false)
    assert.equal(c.notice, '')
    const n = requests.length
    await c.decide(r, previous, 'deny')
    await c.resume(r, 't1')
    await c.stop(r)
    await c.read(r)
    assert.equal(requests.length, n)
    agents[0].available = true
    hooks.list = undefined
    approval.instance_id = 'new-link'
    if (gap === 'link') await c.resync(r)
    else {
      // Let the actual foreground timer run a heartbeat.
      t.mock.timers.tick(11550)
      await new Promise(resolve => setImmediate(resolve))
    }
    assert.equal(c.active, r)
    assert.equal(r.note, '')
    assert.equal(r.draft, 'keep me')
    assert.equal(r.pending?.instance_id, 'new-link')
    assert.equal(c.canDecide(r, previous), false)
    assert.ok(c.canDecide(r, r.pending!))
    assert.ok(!requests.some(q => ['message.send','session.continue','approval.decision'].includes(q.type)))
  }
})
test('an explicit disconnect, a complete removal, project change or leaving cannot auto-reopen a chat', async t => {
  for (const next of ['disconnect','empty','moved','back'] as const) {
    const { c, agents, hooks } = rig('agy')
    t.after(() => c.dispose())
    await c.start()
    c.active = c.all[0]
    agents[0].available = false
    await c.refresh()
    assert.ok(c.active)
    agents[0].available = true
    if (next === 'back') c.back()
    else if (next === 'disconnect') agents.length = 0
    else hooks.list = next
    await c.refresh()
    assert.equal(c.active, undefined)
    hooks.list = undefined
    await c.refresh()
    assert.equal(c.active, undefined)
  }
})
test('summary uses the negotiated activity projection and never wakes a session', async (t) => {
  for (const extra of [[], ['session.activity']]) {
    const { c, requests } = rig('cc', extra)
    t.after(() => c.dispose())
    await c.start()
    assert.deepEqual(
      requests.map((r) => r.type),
      ['session.list'],
    )
    assert.deepEqual(requests[0].body,{agent:'cc',offset:0})
    assert.equal(c.all[0].pending, undefined)
    assert.equal(c.all[0].phase, extra.length ? 'pending' : 'unknown')
    assert.equal(c.actionsKnown, !!extra.length)
    assert.equal(c.unreadKnown, false)
  }
})
test('empty project only creates when the first message is sent, CC inherits Desktop', async (t) => {
  const { c, requests } = rig('cc')
  t.after(() => c.dispose())
  await c.start()
  const g = c.groups[0]
  c.newRoom(g, g.projects[2])
  assert.equal(c.active, undefined)
  c.newRoom(g, g.projects[1])
  const r = c.active!
  assert.equal(c.all.length, 1)
  c.choose(r, { model: 'm', effort: 'high' })
  assert.equal(r.pick, undefined)
  r.draft = '你好'
  await c.send(r)
  assert.deepEqual(requests.find((x) => x.type === 'session.start').body, {
    agent: 'cc',
    project: 'empty',
    text: '你好',
  })
  assert.equal(c.active?.id, 'created')
  assert.equal(c.all.length, 2)
})
test('reconnect and explicit sync resume only an open CLI origin, never a Desktop session or background list', async t => {
  for (const [project, negotiated] of [['empty', true], ['empty', false], ['work', true]] as const) {
    const { c, requests } = rig('cc', negotiated ? ['session.origins'] : [], project)
    t.after(() => c.dispose())
    await c.start()
    await c.connect()
    assert.ok(!requests.some(req => req.body.wake))
    const r = c.all[0]
    c.active = r
    requests.splice(0)
    await c.connect()
    await c.resync(r)
    await c.sync(r)
    const history = requests.filter(req => req.type === 'session.history')
    const wake = negotiated && project === 'empty' ? true : undefined
    assert.equal(c.isClaudeDesktop(r), !wake)
    assert.deepEqual(history.map(req => req.body.wake), [wake, wake, undefined])
    assert.ok(!requests.some(req => ['session.start', 'message.send', 'session.continue', 'approval.decision'].includes(req.type)))
    c.back()
    requests.splice(0)
    await c.connect()
    assert.ok(!requests.some(req => req.body.wake))
  }
})

test('CLI drafts fetch only the selected origin, never create a Desktop fallback', async t => {
  const { c, requests } = rig('cc', ['session.origins', 'message.start-options'])
  t.after(() => c.dispose())
  await c.start()
  const g = c.groups[0]
  assert.equal(g.projects[1].origin, 'cli')
  assert.ok(requests.filter(x => x.type === 'session.list').every(x => !x.body.project))
  c.newRoom(g, g.projects[1])
  const r = c.active!
  await new Promise<void>(resolve => setImmediate(resolve))
  assert.equal(c.isCLI(r), true)
  assert.equal(c.availableModels(r).length, 46)
  assert.equal(requests.filter(x => x.type === 'session.list' && x.body.intent === 'start-options' && x.body.project === 'empty').length, 1)
  assert.equal(requests.some(x => x.type === 'session.start'), false)
  const choice = {model:'demo/route-45[1m]', effort:''}
  await c.choose(r,choice)
  r.draft='First'
  await c.send(r)
  assert.deepEqual(requests.filter(x => x.type==='session.start').map(x=>x.body), [
    {agent:'cc',project:'empty',text:'First',model:choice.model}
  ])
})

test('CC drafts use the actual project offer and preserve text after that offer disappears', async (t) => {
  const {c, requests} = rig('cc',['message.start-options'])
  t.after(() => c.dispose())
  await c.start()
  const g = c.groups[0], p = g.projects[1]
  const pick = { model: 'claude-exact', effort: 'low' }
  p.start_models = [{ id: pick.model, name: 'Claude', efforts: ['low'] }]
  c.newRoom(g,p)
  const r = c.active!
  await c.choose(r, {...pick, effort:'max'})
  assert.equal(r.pick, undefined)
  await c.choose(r,pick)
  assert.deepEqual(r.pick,pick)
  r.draft = 'first'
  p.start_models = []
  await c.send(r)
  assert.equal(r.noteKey,'note.modelsUpdated')
  assert.equal(requests.some(x => x.type==='session.start'),false)
  c.clearUnavailablePick(r)
  assert.equal(r.pick,undefined)
  assert.equal(r.draft,'first')
  p.start_models = [{ id: pick.model, name:'Claude', efforts:['low'] }]
  await c.choose(r,pick)
  await c.send(r)
  assert.deepEqual(requests.filter(x=>x.type==='session.start').map(x=>x.body),
    [{agent:'cc', project:p.id, text:'first', ...pick}])
})

test('a gateway ID is opaque and no unreported level is added on first send or follow-up', async t => {
  for (const id of ['magpie-cursor/grok4.7','deepseek-v4.1-flash-ioa','hy4']) {
    const { c,requests }=rig('cc',['message.start-options'])
    t.after(()=>c.dispose())
    await c.start()
    const g=c.groups[0], p=g.projects[1]
    const entry={id,name:id,efforts:[]}
    p.start_models = [entry]
    c.newRoom(g,p)
    const draft=c.active!
    await c.choose(draft,{model:id,effort:'medium'})
    assert.equal(draft.pick,undefined)
    await c.choose(draft,{model:id,effort:''})
    draft.draft = 'first'
    await c.send(draft)
    assert.deepEqual(requests.find(x=>x.type==='session.start')?.body,
      {agent:'cc',project:p.id,text:'first',model:id})
    const live=c.active!
    await c.sync(live)
    c.groups[0].models=[entry]
    await c.choose(live,{model:id,effort:''})
    live.draft = 'next'
    await c.send(live)
    assert.deepEqual(requests.find(x=>x.type==='message.send')?.body,
      {session_id:live.id,text:'next',model:id})
  }
})

test('a directory offer applies only to an AGY native creation and never includes a client path', async t => {
  for (const [agent, enabled] of [['agy', true], ['agy', false], ['codex', true]] as const) {
    const { c, requests, approval, output } = rig(agent, ['approval.details', 'approval.host-lifetime', ...(enabled ? ['approval.scopes'] : [])])
    t.after(() => c.dispose())
    await c.start()
    output.phase = 'pending'
    const card = { operation: 'create', target_kind: 'file', target: '/tmp/中文/new.txt', content: '新', negative: 'decline', session_directory: '/tmp/中文', directory_access:'write' }
    Object.assign(approval, {host_managed: true, expires_at_ms: 0, details: card})
    const r = c.all[0]
    c.active = r
    await c.sync(r)
    const q = r.pending!
    const supported = enabled && agent === 'agy'
    assert.equal(requests.find(x => x.type === 'session.read').agent, agent)
    assert.equal(c.canOfferDirectory(r,q),supported)
    assert.equal(details(q)?.sessionDirectory, '/tmp/中文')
    assert.equal(details({ ...q,details:{ ...card,target:'/tmp/中文/代码.ts' } })?.path, '/tmp/中文/代码.ts')
    for (const invalid of [{ allow_session: true }, { directory_access:'read' }, { target: 'a/b.txt' },
      ...['/', 'rel', '/tmp', '/tmp/../a', '/tmp/.ssh', '/tmp/a/', '/tmp//a', '/a/b\\c', '/tmp/a\n'].map(session_directory=>({session_directory}))]) {
      assert.equal(details({ ...q, details: { ...card, ...invalid } }), null)
    }
    assert.equal(details({ ...q, host_managed: false, expires_at_ms: Date.now() + 6000 }), null)
    await c.decide(r, q, 'session')
    await c.decide(r, q, 'directory_session')
    await c.decide(r, q, 'directory_session')
    const decisions=requests.filter(x => x.type === 'approval.decision')
    assert.deepEqual(decisions.map(x => x.body.choice), supported ? ['directory_session'] : [])
    assert.ok(!JSON.stringify(decisions).includes('/tmp/'))
  }
})

test('one-time explicit command file writes require a typed Codex card and negotiated capability', async t => {
  for (const [agent, enabled] of [['codex', true], ['codex', false], ['cc', true]] as const) {
    const { c, requests, approval, output } = rig(agent, ['approval.details', 'approval.session-choice', ...(enabled ? ['approval.command-file'] : [])])
    t.after(() => c.dispose())
    await c.start()
    output.phase = 'pending'
    const card = { operation: 'command_file_write', target_kind: 'file', target: 'example.txt', content: 'echo data > example.txt', negative: 'cancel' }
    Object.assign(approval, {details: card})
    const r = c.all[0]
    c.active = r
    await c.sync(r)
    const q = r.pending!
    const supported = enabled && agent === 'codex'
    assert.equal(requests.find(x => x.type === 'session.read').agent, agent)
    assert.equal(c.canDecide(r, q), supported)
    assert.equal(details(q)?.operation, 'command_file_write')
    assert.equal(details({ ...q,details:{ ...card,target:'src.go' } })?.path, 'src.go')
    for (const invalid of [{ allow_session: true }, { target_kind: 'project' }, { target: 'a/b.txt' },
      { target: '../src.go' }, { target: '.hidden' }, { target: 'test.md\n' }, { network_protocol: 'http' }, { changes: [] }, { content: '' },
      { content: '命'.repeat(1700) }]) {
      assert.equal(details({ ...q, details: { ...card, ...invalid } }), null)
    }
    await c.decide(r, q, 'session')
    await c.decide(r, q, 'once')
    assert.deepEqual(requests.filter(x => x.type === 'approval.decision').map(x => x.body.choice), supported ? ['once'] : [])
  }
})

test('a host-owned approval survives a long wait, but a new host reference must be reviewed again', async t => {
  const {c,requests,approval,output} = rig('codex',['approval.details','approval.host-lifetime','approval.session-choice','approval.network'])
  t.after(()=>c.dispose())
  await c.start()
  output.phase='pending'
  Object.assign(approval,{host_managed:true,expires_at_ms:0,details:{
    operation:'network',network_protocol:'https',target_kind:'host',target:'example.invalid',content:'',negative:'cancel', allow_session:true,
  }})
  const r = c.all[0]
  c.active = r
  await c.sync(r)
  const q = r.pending!
  assert.equal(c.canDecide(r,q),true)
  assert.equal(isLiveApproval(q, Date.now()+86400000*7),true)
  assert.equal(isLiveApproval({...q,host_managed:false}),false)
  assert.equal(isLiveApproval({...q,expires_at_ms:100}),false)
  assert.equal(details(q)?.path,'https · example.invalid')
  for (const target of ['*','user@host','a/b','remote:80','a\nb','..']) {
    assert.equal(details({...q,details:{...q.details!,target}}),null)
  }
  const read=requests.find(x=>x.type==='session.read').body
  assert.deepEqual(read,{session_id:r.id,turn_id:'',step:-1,offset:0})
  approval.instance_id='new'
  await c.sync(r)
  await c.decide(r,q,'once')
  assert.equal(requests.some(x=>x.type==='approval.decision'),false)
  const fresh=r.pending!
  await c.decide(r,fresh,'session')
  await c.decide(r,fresh,'session')
  assert.deepEqual(requests.filter(x=>x.type==='approval.decision').map(x=>x.body.choice),['session'])
})

test('whole changesets reject ambiguous paths, duplicates and unexpected network fields', () => {
  const a={session_id:'s',turn_id:'t',call_id:'c',instance_id:'i',approval_id:'q',expires_at_ms:0,host_managed:true}
  const one={kind:'update' as const,path:'code/a.go',diff:'@@ -1 +1 @@\n-a\n+b'}
  const d={operation:'patch',target_kind:'changes',target:'',content:'',negative:'decline',changes:[one]}
  assert.deepEqual(details({...a,details:d})?.changes,[one])
  assert.equal(details({...a,details:{...d,network_protocol:'http'}}),null)
  for (const path of ['code/A.go','.hidden','a/../file','a//b','/root','a\tb']) {
    assert.equal(details({...a,details:{...d,changes:[one,{...one,path}]}}),null)
  }
})

test('model, effort and drafts stay on their own desktop; disconnect does not deliver', async (t) => {
  const { c, requests } = rig()
  t.after(() => c.dispose())
  await c.start()
  const a = c.all[0]
  c.active = a
  await c.sync(a)
  a.draft = '草稿'
  c.choose(a, { model: 'm', effort: 'high' })
  await c.select(hosts[1])
  const b = c.all[0]
  assert.notEqual(a.key, b.key)
  assert.equal(b.draft, '')
  assert.equal(b.pick, undefined)
  await c.send(a)
  assert.equal(
    requests.some((x) => x.type === 'message.send'),
    false,
  )
  await c.select(hosts[0])
  c.active = a
  await c.sync(a)
  assert.equal(a.draft, '草稿')
  await c.send(a)
  assert.deepEqual(requests.find((x) => x.type === 'message.send').body, {
    session_id: a.id,
    text: '草稿',
    model: 'm',
    effort: 'high',
  })
  assert.equal(a.pick, undefined)
})
test('stale and expired approvals cannot be replayed and a single decision uses the five-part ref', async (t) => {
  const { c, requests, output, approval } = rig()
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  output.phase = 'pending'
  await c.sync(r)
  const old = r.pending!
  assert.equal(details(old)?.negative, 'cancel')
  approval.instance_id = 'after-restart'
  await c.sync(r)
  await c.decide(r, old, 'once')
  const updated = r.pending!
  await Promise.all([c.decide(r, updated, 'deny'), c.decide(r, updated, 'once')])
  await c.decide(r, r.pending!, 'once')
  const decisions = requests.filter((x) => x.type === 'approval.decision')
  assert.equal(decisions.length, 1)
  assert.deepEqual(decisions[0].body, {
    session_id: 'current',
    turn_id: 't1',
    instance_id: 'after-restart',
    call_id: 'call',
    approval_id: 'approval',
    choice: 'deny',
  })
  approval.approval_id = 'next'
  approval.expires_at_ms = 1
  await c.sync(r)
  assert.equal(c.canDecide(r, r.pending!), false)
})
test('stop-all is scoped to an eligible Codex turn and UTF-8 cursors are not JS indices', async (t) => {
  for (const name of ['cc', 'agy', 'codex']) {
    const { c, requests, output } = rig(name, name === 'codex' ? ['session.stop.all'] : [])
    t.after(() => c.dispose())
    await c.start()
    const r = c.all[0]
    c.active = r
    output.phase = 'running'
    output.text = '💡中'
    await c.sync(r)
    output.text = '文'
    await c.read(r)
    assert.equal(r.live, '💡中文')
    assert.equal(requests.at(-1).body.offset, 2)
    await c.stop(r, true)
    const stop = requests.find((x) => x.type === 'session.stop')
    if (name === 'codex') assert.deepEqual(stop.body, { all: true, session_id: 'current', turn_id: 't1' })
    else assert.equal(stop, undefined)
  }
})
test('uncertain send is not replayed when reconnecting', async (t) => {
  const { c, output, requests } = rig()
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  await c.sync(r)
  r.draft = '不会重发'
  output.phase = 'uncertain'
  await c.send(r)
  assert.equal(c.status, 'offline')
  assert.equal(r.draft, '不会重发')
  assert.ok(r.uncertain)
  output.phase = 'completed'
  await c.connect()
  assert.equal(requests.filter((x) => x.type === 'message.send').length, 1)
  assert.equal(c.status, 'online')
})
test('paused queue never replays unconfirmed data, explicit queued text uses its own model', async (t) => {
  const { c, requests, output } = rig()
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  output.phase = 'running'
  await c.sync(r)
  r.draft = 'later'
  c.choose(r, { model: 'm', effort: 'high' })
  c.enqueue(r)
  assert.equal(r.queue.length, 1)
  c.setForeground(false)
  assert.equal(r.paused, true)
  output.phase = 'completed'
  c.setForeground(true)
  await new Promise((resolve) => setTimeout(resolve, 10))
  assert.equal(requests.filter((q) => q.type === 'message.send').length, 0)
  await c.advance(r)
  assert.deepEqual(
    requests.filter((q) => q.type === 'message.send').map((q) => q.body),
    [{ session_id: 'current', text: 'later', model: 'm', effort: 'high' }],
  )
})
test('CC history contention after T1 leaves the queue paused through recovery and a separate T2', async t => {
  t.mock.timers.enable({ apis: ['setInterval', 'Date'], now: Date.now() })
  const a = rig('cc')
  const { c, output, hooks, requests } = rig('cc')
  t.after(() => { a.c.dispose(); c.dispose() })
  await a.c.start()
  await c.start()
  const r = c.all[0]
  c.active = r
  output.phase = 'running'
  output.text = ''
  await c.sync(r)
  const previous = r.history
  const gate = Promise.withResolvers<void>()
  a.hooks.history = async () => {
    hooks.historyUnavailable = true
    await gate.promise
    hooks.historyUnavailable = false
    return { entries: [], more: false }
  }
  a.c.active = a.c.all[0]
  const concurrent = a.c.history(a.c.active)
  r.draft = 'after T1'
  r.pick = { model: 'm', effort: 'high' }
  c.enqueue(r)
  r.draft = 'preserved'
  const original = r.queue[0]
  const start = requests.length
  Object.assign(output, { phase: 'completed', text: 'DONE' })
  await c.read(r)
  assert.equal(r.phase, 'completed')
  assert.equal(r.live, 'DONE')
  assert.equal(r.history, previous)
  assert.equal(r.noteKey, 'note.ccSyncPending')
  assert.equal(r.loaded, false)
  assert.equal(r.paused, true)
  assert.equal(c.store.getState().queue?.paused, true)
  assert.deepEqual(requests.slice(start).map(q => q.type), ['session.read','session.history'])
  t.mock.timers.tick(2450)
  await new Promise(setImmediate)
  assert.equal(r.noteKey, 'note.ccSyncPending')
  gate.resolve()
  await concurrent
  t.mock.timers.tick(2450)
  await new Promise(setImmediate)
  assert.ok(r.loaded && !r.note)
  assert.ok(requests.filter(q => q.type === 'session.history').every(q => !q.body.wake))
  Object.assign(output, { turn: 't2', phase: 'running', text: '' })
  await c.read(r)
  Object.assign(output, { phase: 'completed', text: 'handled on desktop' })
  await c.read(r)
  assert.equal(r.turn, 't2')
  assert.equal(r.draft, 'preserved')
  assert.ok(r.paused && r.queue.length === 1 && r.queue[0] === original)
  const sends = () => requests.filter(q => q.type === 'message.send').map(q => q.body)
  assert.deepEqual(sends(), [])
  await c.advance(r)
  assert.deepEqual(sends(), [{ session_id: 'current', text: 'after T1', model: 'm', effort: 'high' }])
})

test('a healthy CC history refresh after T1 still advances its queue once', async t => {
  const { c, output, requests } = rig('cc')
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  output.phase = 'running'
  await c.sync(r)
  r.draft = 'queued'
  c.enqueue(r)
  output.phase = 'completed'
  await c.read(r)
  assert.deepEqual(requests.filter(q => q.type === 'message.send').map(q => q.body),
    [{ session_id: 'current', text: 'queued' }])
  assert.ok(!r.note && !r.paused && !r.queue.length)
})

test('CC retries retain a single hint and only explicitly reopen the original chat', async t => {
  const { c, requests, hooks } = rig('cc')
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  hooks.historyUnavailable = hooks.stateUnavailable = true
  await c.sync(r, true)
  assert.equal(r.noteKey, 'note.ccHistoryPending')
  await c.read(r)
  assert.equal(r.noteKey, 'note.ccHistoryPending')
  hooks.historyUnavailable = hooks.stateUnavailable = false
  await c.resync(r)
  assert.equal(requests.filter(q => q.type === 'session.history' && q.body.wake).length, 2)
  assert.ok(r.loaded && !r.noteKey)
  assert.ok(!requests.some(q => q.type === 'message.send'))
})

test('CC cold history and explicit desktop wake keep the original instructions', async t => {
  for (const wake of [true, false]) {
    const { c, requests, hooks } = rig('cc')
    t.after(() => c.dispose())
    await c.start()
    const r = c.all[0]
    c.active = r
    if (wake) await c.sync(r)
    hooks.historyUnavailable = true
    await c.sync(r, wake)
    assert.equal(r.noteKey, 'note.ccHistoryPending')
    assert.equal(requests.filter(q => q.type === 'session.history' && q.body.wake).length, wake ? 1 : 0)
  }
})

test('activity summaries are opt-in hints, no commands follow them, duplicate rows cannot inflate totals', async (t) => {
  const typeList: string[] = []
  const c = new Client({
    async call(cmd: any) {
      if (cmd.op === 'list') return { devices: hosts }
      if (cmd.op === 'open')
        return {
          handle: 'active',
          snapshot: {
            agents: [
              { available: true, name: 'codex', capabilities: ['session.activity', 'session.list'] },
            ],
          },
        }
      if (cmd.op === 'request') {
        typeList.push(cmd.type)
        const first = cmd.body.offset === 0
        return {
          type: 'session.snapshot',
          body: {
            agent: 'codex',
            summary: { as_of_ms: 100, incomplete: true, pending: 1, running: 0, unknown: first ? 0 : 1 },
            more: first,
            sessions: [
              { title: 'T', id: 'A', project: 'test', activity: 'pending' },
              ...(first ? [] : [{ title: 'Z', id: 'B', project: 'test', activity: 'unknown' }]),
            ],
          },
        }
      }
      return {}
    },
  })
  t.after(() => c.dispose())
  await c.start()
  assert.deepEqual(typeList, ['session.list', 'session.list'])
  assert.equal(c.all.length, 2)
  assert.equal(c.all[0].pending, undefined)
  assert.equal(c.actionsKnown, false)
})

test('turn_busy keeps an unsent draft and follows the winning turn without wake, queue or replay', async (t) => {
  t.mock.timers.enable({ apis: ['setInterval', 'Date'], now: Date.now() })
  const { c, requests, output } = rig('cc')
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  await c.sync(r)
  r.draft = '  B 的草稿  '
  c.choose(r, { model: 'm', effort: 'high' })
  Object.assign(output, { rejection: 'turn_busy', phase: 'running', turn: 'other', text: 'A 的回复' })
  const first = requests.length
  await c.send(r)
  assert.deepEqual(
    requests.slice(first).map((q) => q.type),
    ['message.send', 'session.history', 'session.read'],
  )
  assert.equal(requests[first + 1].body.wake, undefined)
  assert.deepEqual(requests[first + 2].body, { session_id: r.id, turn_id: '', step: -1, offset: 0 })
  assert.equal(r.turn, 'other')
  assert.equal(r.phase, 'running')
  assert.equal(r.live, 'A 的回复')
  assert.equal(r.draft, '  B 的草稿  ')
  assert.deepEqual(r.pick, { model: 'm', effort: 'high' })
  assert.ok(!r.outgoing && !r.uncertain && !r.note)
  assert.match(r.receipt!, /消息未发送/)
  assert.equal(c.canEnqueue(r), false)
  c.enqueue(r)
  await c.send(r)
  assert.deepEqual(r.queue, [])
  output.phase = 'completed'
  output.text = '已完成'
  // No tap on the sync button. Drive only the production polling interval.
  t.mock.timers.tick(350)
  await new Promise(setImmediate)
  assert.equal(r.phase, 'completed')
  assert.equal(r.live, 'A 的回复已完成')
  assert.equal(c.canPost(r), true)
  assert.equal(requests.filter((q) => q.type === 'message.send').length, 1)
  output.rejection = ''
  output.turn = 'manual'
  await c.send(r)
  assert.equal(requests.filter((q) => q.type === 'message.send').length, 2)
  assert.equal(r.draft, '')
  assert.ok(!r.heldDraft)
})
test('approval_unavailable hides a repeated stale request and only a fresh approval can be acted on', async (t) => {
  t.mock.timers.enable({ apis: ['setInterval', 'Date'], now: Date.now() })
  const { c, requests, output, approval } = rig()
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  output.phase = 'pending'
  await c.sync(r)
  const old = r.pending!
  output.rejection = 'approval_unavailable'
  const first = requests.length
  await c.decide(r, old, 'once')
  assert.deepEqual(
    requests.slice(first).map((q) => q.type),
    ['approval.decision', 'session.history', 'session.read'],
  )
  assert.ok(!r.uncertain && !r.note && !r.pending)
  assert.match(r.receipt!, /本次决定未提交/)
  assert.equal(c.canDecide(r, old), false)
  await c.decide(r, old, 'deny')
  await c.read(r)
  assert.equal(r.pending, undefined)
  approval.call_id = 'new-call'
  t.mock.timers.tick(1400)
  await new Promise(setImmediate)
  assert.ok(r.pending && c.canDecide(r, r.pending))
  assert.ok(!r.receipt)
  assert.equal(requests.filter((q) => q.type === 'approval.decision').length, 1)
  output.phase = 'running'
  output.turn = 't2'
  await c.decide(r, r.pending!, 'deny')
  assert.equal(r.turn, 't2')
  assert.equal(r.phase, 'running')
  assert.equal(r.pending, undefined)
  assert.equal(requests.filter((q) => q.type === 'approval.decision').length, 2)
  // Another desktop may reuse the same reference strings.
  output.phase = 'pending'
  approval.call_id = old.call_id
  await c.select(hosts[1])
  const another = c.all[0]
  c.active = another
  await c.sync(another)
  assert.ok(another.pending && c.canDecide(another, another.pending))
})
test('a busy send can transition directly to a pending request without replaying the draft', async (t) => {
  const { c, requests, output, approval } = rig()
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  await c.sync(r)
  r.draft = 'B'
  output.rejection = 'turn_busy'
  output.phase = 'pending'
  approval.turn_id = 'other'
  await c.send(r)
  assert.equal(r.turn, 'other')
  assert.equal(r.phase, 'pending')
  assert.equal(c.canDecide(r, r.pending!), true)
  assert.ok(!r.uncertain && r.heldDraft)
  assert.equal(r.draft, 'B')
  await c.send(r)
  assert.equal(requests.filter((q) => q.type === 'message.send').length, 1)
})
test('busy while advancing preserves the pre-existing queue paused and leaves another draft alone', async (t) => {
  const { c, requests, output } = rig()
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  output.phase = 'running'
  await c.sync(r)
  r.draft = 'queued'
  c.enqueue(r)
  r.draft = 'typing'
  output.phase = 'completed'
  await c.sync(r)
  Object.assign(output, { rejection: 'turn_busy', phase: 'running', turn: 'other' })
  await c.advance(r)
  assert.equal(r.phase, 'running')
  assert.equal(r.queue.length, 1)
  assert.equal(r.queue[0].text, 'queued')
  assert.equal(r.draft, 'typing')
  assert.ok(r.paused && !r.uncertain && !r.heldDraft)
  output.phase = 'completed'
  await c.read(r)
  assert.equal(requests.filter((q) => q.type === 'message.send').length, 1)
  assert.equal(r.queue.length, 1)
})
test('a dropped CC message retains the draft and options without waiting or reopening Continue', async t => {
  const { c, requests, output } = rig('cc', ['approval.expiry'])
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  output.phase = 'cancelled'
  await c.sync(r)
  assert.equal(c.offersContinuation(r), true)
  r.draft = '  preserved  '
  r.pick = { model: 'm', effort: 'high' }
  r.previousTurn = 'older'
  r.requestedAt = 1000
  output.rejection = 'prompt_not_submitted'
  await Promise.all([c.send(r), c.send(r)])
  assert.equal(r.receipt, '发送失败，消息未发出。')
  assert.equal(r.phase, 'cancelled')
  assert.equal(r.draft, '  preserved  ')
  assert.deepEqual(r.pick, { model: 'm', effort: 'high' })
  assert.ok(r.heldDraft && !r.action && !r.note && !r.uncertain && !r.outgoing)
  assert.ok(!r.requestedAt && !r.previousTurn)
  assert.equal(c.offersContinuation(r), false)
  await c.connect()
  assert.equal(r.receiptKey, 'receipt.promptNotSubmitted')
  await c.resume(r)
  Object.assign(output, { phase: 'running', turn: 't2' })
  await c.read(r)
  assert.equal(r.receipt, '')
  assert.equal(c.canEnqueue(r), false)
  output.phase = 'cancelled'
  await c.read(r)
  assert.equal(c.offersContinuation(r), true)
  assert.equal(c.canPost(r), true)
  assert.deepEqual(requests.filter(q => ['message.send','session.continue'].includes(q.type))
    .map(q => q.body), [{ session_id: 'current', text: 'preserved', model: 'm', effort: 'high' }])
})

test('a dropped CC queue head and its original model are kept ahead of the paused remainder', async t => {
  const { c, requests, output } = rig('cc')
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  output.phase = 'running'
  await c.sync(r)
  r.draft = 'first'
  r.pick = { model: 'm', effort: 'high' }
  c.enqueue(r)
  r.draft = 'second'
  c.enqueue(r)
  const before = r.queue.slice()
  r.draft = 'other input'
  r.pick = { model: 'm', effort: 'low' }
  Object.assign(output, { phase: 'completed', rejection: 'prompt_not_submitted' })
  await c.read(r)
  assert.equal(r.receiptKey, 'receipt.promptNotSubmitted')
  assert.ok(r.paused && !r.uncertain && !r.heldDraft && !r.action)
  assert.equal(r.phase, 'completed')
  assert.deepEqual(r.queue, before)
  assert.equal(r.draft, 'other input')
  assert.deepEqual(r.pick, { model: 'm', effort: 'low' })
  assert.deepEqual(c.store.getState().queue?.items, before)
  await c.connect()
  Object.assign(output, { phase: 'running', turn: 't2' })
  await c.read(r)
  output.phase = 'completed'
  await c.read(r)
  assert.equal(r.receipt, '')
  assert.ok(r.paused)
  assert.deepEqual(r.queue, before)
  assert.deepEqual(requests.filter(q => q.type === 'message.send').map(q => q.body),
    [{ session_id: 'current', text: 'first', model: 'm', effort: 'high' }])
})

test('a dropped CC continuation consumes the current offer and preserves the draft on resync', async t => {
  for (const expired of [false, true]) {
    const { c, requests, output } = rig('cc', ['approval.expiry'])
    t.after(() => c.dispose())
    await c.start()
    const r = c.all[0]
    c.active = r
    Object.assign(output, { phase: expired ? 'completed' : 'cancelled', expired, rejection: 'prompt_not_submitted' })
    await c.sync(r)
    r.draft = 'later'
    r.pick = { model: 'm', effort: 'high' }
    await c.resume(r)
    assert.equal(r.receiptKey, 'receipt.promptNotSubmitted')
    assert.ok(!r.uncertain && !r.note && !r.action && !r.outgoing)
    assert.equal(r.phase, output.phase)
    assert.equal(c.offersContinuation(r), false)
    await c.resync(r)
    await c.connect()
    assert.equal(c.offersContinuation(r), false)
    assert.equal(c.approvalExpired(r), false)
    assert.equal(r.receiptKey, 'receipt.promptNotSubmitted')
    await c.resume(r)
    assert.equal(r.draft, 'later')
    assert.deepEqual(r.pick, { model: 'm', effort: 'high' })
    assert.deepEqual(requests.filter(q => ['message.send','session.continue'].includes(q.type))
      .map(q => q.type), ['session.continue'])
  }
})

test('two CC clients race to continue and the losing client automatically reads the new card without wake', async t => {
  const phones = [rig('cc'), rig('cc')]
  let admitted = false
  const continueResult = () => {
    if (admitted) return { accepted: false, code: 'continuation_unavailable' }
    admitted = true
    for (const { output, approval } of phones) {
      output.phase = 'pending'
      Object.assign(approval, { turn_id: 't2', approval_id: 'fresh' })
    }
    return { accepted: true, code: 'submitted' }
  }
  for (const { c, output, requests, hooks } of phones) {
    t.after(() => c.dispose())
    await c.start()
    const r = c.all[0]
    c.active = r
    output.phase = 'running'
    await c.sync(r)
    r.draft = 'queue'
    c.enqueue(r)
    r.draft = 'draft'
    r.pick = { model: 'm', effort: 'high' }
    output.phase = 'cancelled'
    await c.read(r)
    assert.ok(c.offersContinuation(r))
    hooks.continueResult = continueResult
    requests.length = 0
  }
  await Promise.all(phones.map(({ c }) => c.resume(c.active!, 't1')))
  const loser = phones[1]
  assert.deepEqual(loser.requests.map(q => q.type), ['session.continue', 'session.history', 'session.read'])
  assert.equal(loser.requests[1].body.wake, undefined)
  assert.equal(loser.requests[2].body.turn_id, '')
  for (const { c, requests } of phones) {
    const r = c.active!
    assert.ok(!r.uncertain && !r.action && !r.note && !r.receipt)
    assert.equal(r.pending?.approval_id, 'fresh')
    assert.ok(c.canDecide(r, r.pending!))
    assert.equal(r.draft, 'draft')
    assert.deepEqual(r.pick, { model: 'm', effort: 'high' })
    assert.ok(r.paused && r.queue[0].text === 'queue')
    await c.resume(r, 't1')
    assert.deepEqual(requests.filter(q => ['session.continue','message.send','approval.decision'].includes(q.type))
      .map(q => q.type), ['session.continue'])
  }
})

test('CC clients converge on the same reply when only one saw the new turn through its approval', async t => {
  const replies = ['DONE BS115', 'DONE WS116', 'DONE CC117']
  const phones = [rig('cc'), rig('cc')]
  for (const { c, output, hooks } of phones) {
    t.after(() => c.dispose())
    hooks.history = async () => ({
      entries: replies.slice(0, Number(output.turn.slice(1))).flatMap((text, i): Entry[] => [
        { step: i * 2, role: 'user', text: 'prompt' },
        { step: i * 2 + 1, role: 'assistant', text, sent_at_ms: 1700000000000 + i },
      ]), more: false,
    })
    // A contiguous CC stream does not need a special revision. The desktop
    // trusts the supplied offset when the turn ID already matches.
    hooks.delta = cursor => {
      const i = Number(output.turn.slice(1)) - 1
      const chars = Array.from(replies[i])
      const reset = cursor.turn_id !== output.turn || cursor.offset > chars.length
      return { reset, step: i * 2 + 1, offset: chars.length, text: chars.slice(reset ? 0 : cursor.offset).join('') }
    }
    await c.start()
    c.active = c.all[0]
    await c.sync(c.active)
    assert.equal(c.active.live, replies[0])
    output.turn = 't2'
  }
  const first = phones[0]
  first.output.phase = 'pending'
  first.approval.turn_id = 't2'
  const r = first.c.active!
  await first.c.read(r)
  assert.equal(r.pending?.turn_id, 't2')
  assert.deepEqual([r.step, r.offset, r.live], [-1, 0, ''])
  first.output.phase = 'completed'
  for (const { c, output, requests } of phones) {
    const room = c.active!
    const start = requests.length
    await c.read(room)
    if (c === first.c) {
      const { turn_id, offset, step } = requests[start].body
      assert.deepEqual([turn_id, offset, step], ['t2', 0, -1])
    }
    assert.deepEqual(room.history.filter(e => e.role === 'assistant').map(e => e.text), replies.slice(0, 2))
    assert.equal(room.live, replies[1])
    assert.equal(room.live, room.history.at(-1)?.text)
    output.turn = 't3'
    await c.read(room)
    assert.equal(room.live, replies[2])
    assert.ok(requests.every(q => q.type === 'session.list' || q.type === 'session.history' || q.type === 'session.read'))
  }
})

test('an approval inside the same CC turn retains its partial text and Unicode cursor', async t => {
  const { c, output, requests } = rig('cc')
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  Object.assign(output, { phase: 'running', text: '原文💡' })
  await c.sync(r)
  output.phase = 'pending'
  await c.read(r)
  assert.deepEqual([r.step, r.offset, r.live], [2, 3, '原文💡'])
  Object.assign(output, { phase: 'running', text: '后续' })
  const start = requests.length
  await c.read(r)
  assert.equal(requests[start].body.offset, 3)
  assert.equal(r.live, '原文💡后续')
})

test('a stale CC continuation stays closed if a passive read still returns the previous terminal turn', async t => {
  for (const expired of [true, false]) {
    const { c, output, requests } = rig('cc', ['approval.expiry'])
    t.after(() => c.dispose())
    await c.start()
    const r = c.all[0]
    c.active = r
    Object.assign(output, { phase: expired ? 'completed' : 'cancelled', expired, rejection: 'continuation_unavailable' })
    await c.sync(r)
    await c.resume(r)
    assert.ok(!r.uncertain && !r.note && !r.receipt && !c.offersContinuation(r))
    await c.connect()
    await c.resume(r)
    assert.equal(requests.filter(q => q.type === 'session.continue').length, 1)
    assert.ok(requests.filter(q => q.type === 'session.history').every(q => !q.body.wake))
  }
})

test('continuation_unavailable only reconciles explicit negative CC continue responses', async t => {
  const code = 'continuation_unavailable'
  for (const scenario of ['codex','agy','send','missing','conflicting','unknown','lost'] as const) {
    const { c, output, requests, hooks } = rig(['codex','agy'].includes(scenario) ? scenario : 'cc')
    t.after(() => c.dispose())
    await c.start()
    const r = c.all[0]
    c.active = r
    output.phase = 'cancelled'
    await c.sync(r)
    output.rejection = scenario === 'unknown' ? 'rejected_or_unknown' : code
    if (scenario === 'missing') hooks.continueResult = () => ({ code })
    if (scenario === 'conflicting') hooks.continueResult = () => ({ accepted: true, code })
    if (scenario === 'lost') hooks.lostReply = 'session.continue'
    requests.length = 0
    if (scenario === 'send') {
      r.draft = 'manual'
      await c.send(r)
    } else await c.resume(r)
    assert.ok(r.uncertain && !r.receipt)
    assert.equal(requests.length, 1)
  }
})

test('prompt_not_submitted needs a negative CC prompt reply and cannot unlock an unrelated operation', async t => {
  for (const scenario of ['codex','agy','approval','missing','conflicting'] as const) {
    const { c, output, hooks } = rig(['codex','agy'].includes(scenario) ? scenario : 'cc')
    t.after(() => c.dispose())
    await c.start()
    const r = c.all[0]
    c.active = r
    if (scenario === 'approval') output.phase = 'pending'
    await c.sync(r)
    output.rejection = 'prompt_not_submitted'
    if (scenario === 'missing') hooks.sendResult = { code: output.rejection }
    if (scenario === 'conflicting') hooks.sendResult = { accepted: true, code: output.rejection }
    if (scenario === 'approval') await c.decide(r, r.pending!, 'deny')
    else {
      r.draft = 'manual'
      await c.send(r)
    }
    assert.equal(r.uncertain, true)
    assert.equal(r.noteKey, 'note.resultUnconfirmed')
    assert.equal(r.receipt, '')
  }
})

test('unconfirmed and mismatched rejections require manual reconciliation without replay', async (t) => {
  t.mock.timers.enable({ apis: ['setInterval', 'Date'], now: Date.now() })
  for (const rejection of ['rejected_or_unknown', 'approval_unavailable', 'other']) {
    const { c, requests, output } = rig()
    t.after(() => c.dispose())
    await c.start()
    const r = c.all[0]
    c.active = r
    await c.sync(r)
    const first = requests.length
    r.draft = 'held'
    output.rejection = rejection
    await c.send(r)
    await c.send(r)
    t.mock.timers.tick(2450)
    await new Promise(setImmediate)
    assert.ok(r.uncertain && !r.receipt)
    assert.equal(c.canPost(r), false)
    assert.equal(r.draft, 'held')
    assert.deepEqual(
      requests.slice(first).map((q) => q.type),
      ['message.send'],
    )
    await c.sync(r)
    assert.equal(c.canPost(r), true)
    assert.equal(requests.filter((q) => q.type === 'message.send').length, 1)
  }
})

const ids = (n: number) => Array.from({ length: n }, (_, i) => String(i + 1))
async function historyRig(name = 'codex') {
  const { c, output, hooks } = rig(name)
  const pages = {
    count: 40,
    cap: 20,
    before: [] as number[],
    gate: undefined as Promise<void> | undefined,
  }
  const base = 1 << 30
  let latest = 0,
    left = 0
  // Codex freezes a backwards walk on before=0. Later pages must use its current cursor.
  hooks.history = async (before, limit) => {
    pages.before.push(before)
    if (!before) latest = left = pages.count
    else if (before !== (name === 'codex' ? base - latest + left : left + 1))
      throw Error('invalid cursor')
    const entries: Entry[] = []
    while (left && entries.length < Math.min(pages.cap, limit)) {
      const step = name === 'codex' ? base - latest + left - 1 : left
      entries.unshift({ step, role: left % 2 ? 'user' : 'assistant', text: String(left--) })
    }
    const more = left > 0
    if (pages.gate) await pages.gate
    return { entries, more }
  }
  await c.start()
  const r = c.all[0]
  c.active = r
  await c.sync(r)
  const older = () => c.history(r, r.history[0].step)
  const texts = () => r.history.map((e) => e.text)
  return { c, r, output, pages, older, texts }
}
test('Codex refresh drops the previous walk, exposes more, and re-pages every message without a gap', async (t) => {
  const { c, r, output, pages, older, texts } = await historyRig()
  t.after(() => c.dispose())
  for (const n of [40, 64]) {
    pages.count = n
    await c.history(r)
    await older()
    assert.deepEqual(texts(), ids(n).slice(-40))
    assert.equal(r.older, n > 40)
    const oldCursor = r.history[0].step
    const requests = pages.before.length
    pages.count += 2
    output.turn = 'other' + n
    await c.read(r)
    assert.deepEqual(texts(), ids(n + 2).slice(-20))
    assert.equal(r.older, true)
    await c.history(r, oldCursor)
    assert.deepEqual(pages.before.slice(requests), [0])
    for (let i = 0; i < 4 && r.older; i++) await older()
    assert.equal(c.online, true)
    assert.equal(r.note, '')
    assert.equal(r.older, false)
    assert.deepEqual(texts(), ids(n + 2))
  }
})
test('unchanged heads also reset the walk, including pages shortened by the response size limit', async (t) => {
  const { c, r, pages, older, texts } = await historyRig()
  t.after(() => c.dispose())
  pages.count = 64
  await c.history(r)
  await older()
  await c.history(r)
  await older()
  assert.deepEqual(texts(), ids(64).slice(-40))
  pages.cap = 7
  await c.history(r)
  assert.deepEqual(texts(), ids(64).slice(-7))
  for (let i = 0; i < 10 && r.older; i++) await older()
  assert.deepEqual(texts(), ids(64))
  assert.equal(r.older, false)
})
test('a late Codex page cannot pollute a new head or clear a newer request at the same cursor', async (t) => {
  const { c, r, output, pages, older, texts } = await historyRig()
  t.after(() => c.dispose())
  const old = Promise.withResolvers<void>()
  pages.gate = old.promise
  const pending = older()
  await older()
  assert.equal(pages.before.length, 2)
  pages.gate = undefined
  pages.count = 42
  output.turn = 'two'
  await c.read(r)
  const fresh = Promise.withResolvers<void>()
  pages.gate = fresh.promise
  const newer = older()
  assert.equal(pages.before[1], pages.before[3])
  old.resolve()
  await pending
  assert.deepEqual(texts(), ids(42).slice(-20))
  assert.ok(r.historyRequest)
  assert.equal(r.older, true)
  fresh.resolve()
  await newer
  assert.deepEqual(texts(), ids(42).slice(-40))
  assert.equal(r.historyRequest, undefined)
  await older()
  assert.deepEqual(texts(), ids(42))
})
test('overlapping head refreshes discard late data, reject pagination while loading and allow approvals', async (t) => {
  const { c, r, output, pages, older, texts } = await historyRig()
  t.after(() => c.dispose())
  const gate = Promise.withResolvers<void>()
  pages.gate = gate.promise
  const old = c.history(r)
  await older()
  assert.deepEqual(pages.before, [0, 0])
  output.phase = 'pending'
  await c.read(r)
  assert.ok(c.canDecide(r, r.pending!))
  pages.gate = undefined
  pages.count = 42
  await c.history(r)
  gate.resolve()
  await old
  assert.deepEqual(texts(), ids(42).slice(-20))
  assert.equal(c.canDecide(r, r.pending!), true)
  assert.deepEqual(pages.before, [0, 0, 0])
})
test('agents with stable row numbers retain the pages they already loaded', async (t) => {
  for (const agent of ['agy', 'cc']) {
    const { c, pages, older, texts } = await historyRig(agent)
    t.after(() => c.dispose())
    await older()
    pages.count = 42
    await c.history(c.active!)
    assert.deepEqual(texts(), ids(42))
  }
})
test('device comparison displays only the final eight characters of a valid pairing ID', () => {
  assert.equal(pairingSuffix('01900a00-1234-7abc-8aaa-111155667788'), '55667788')
  assert.equal(pairingSuffix('01900a00-1234-7abc-8aaa-1111aa00beef'), 'aa00beef')
  for (const invalid of ['', 'short', '12345678', 'not-a-device-12345678', 'a'.repeat(64)])
    assert.equal(pairingSuffix(invalid), '—')
})

test('the recovery card is the only stop confirmation, including when the final delta comes later', async (t) => {
  for (const scenario of ['already stopped', 'delayed', 'related tasks']) {
    const { c, output } = rig()
    t.after(() => c.dispose())
    await c.start()
    const r = c.all[0]
    c.active = r
    output.phase = 'running'
    await c.sync(r)
    if (scenario !== 'delayed') output.phase = 'cancelled'
    await c.stop(r, scenario === 'related tasks')
    if (scenario === 'delayed') {
      assert.match(r.receipt!, /等待确认/)
      output.phase = 'cancelled'
      await c.read(r)
    }
    assert.equal(r.phase, 'cancelled')
    if (scenario === 'related tasks') assert.match(r.receipt!, /关联进程/)
    else assert.equal(r.receipt, '')
  }
})
test('jump button respects the design threshold and leaves room for tall recovery cards', () => {
  assert.equal(showJump(110, 0), false)
  assert.equal(showJump(111, 0), true)
  for (const height of [96, 124, 160, 210]) {
    for (let gap = 0; gap <= height + 11; gap++) assert.equal(showJump(gap, height), false)
    assert.equal(showJump(Math.max(111, height + 12), height), true)
  }
})

test('a hold opens once at 470ms and cancels on scroll, motion, release, or multi-touch', (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const hold = new MessageHold()
  let opens = 0
  const start = () => hold.start(10, 20, () => opens++)
  start()
  hold.move(18, 20, 1)
  t.mock.timers.tick(469)
  assert.equal(opens, 0)
  t.mock.timers.tick(1)
  assert.equal(opens, 1)
  for (const cancel of [() => hold.move(17, 25, 1), () => hold.move(10, 20, 2), hold.cancel]) {
    start()
    t.mock.timers.tick(200)
    cancel()
    t.mock.timers.tick(800)
    assert.equal(opens, 1)
  }
})
test('editing a bubble only fills a local draft, preserves typed input and never sends or queues', async (t) => {
  const { c, requests, output } = rig()
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  output.phase = 'running'
  await c.sync(r)
  const original = JSON.stringify(r.history)
  const first = requests.length
  assert.equal(c.fillDraft(r, '   '), false)
  assert.equal(c.fillDraft(r, '旧消息的副本'), true)
  assert.equal(r.draft, '旧消息的副本')
  assert.equal(c.fillDraft(r, '编辑内容'), true)
  assert.equal(r.draft, '旧消息的副本\n编辑内容')
  assert.equal(JSON.stringify(r.history), original)
  c.enqueue(r)
  await c.send(r)
  assert.deepEqual(r.queue, [])
  assert.equal(requests.length, first)
  c.back()
  assert.equal(c.fillDraft(r, 'stale'), false)
})
test('drawer gestures track distance in both directions, ignore vertical drags and never swap sides on close', () => {
  assert.equal(dragAxis(6, 5), 'waiting')
  assert.equal(dragAxis(17, 24), 'vertical')
  assert.equal(dragAxis(-11, 3), 'horizontal')
  for (const side of ['left', 'right'] as const) {
    const dir = side === 'left' ? 1 : -1
    const width = drawerWidth(360, side)
    assert.equal(width, side === 'left' ? 304 : 294)
    assert.equal(drawerWidth(320, side), 288)
    assert.deepEqual(drawerDrag(side, false, (dir * width) / 2, 360), { progress: 0.5, open: true })
    assert.equal(drawerDrag(side, false, dir * 62, 360).open, false)
    assert.equal(drawerDrag(side, false, dir * 63, 360).open, true)
    assert.equal(drawerDrag(side, true, -dir * 54, 360).open, true)
    assert.equal(drawerDrag(side, true, -dir * 55, 360).open, false)
    assert.deepEqual(drawerDrag(side, true, -dir * 800, 360), { progress: 0, open: false })
    assert.deepEqual(drawerDrag(side, true, dir * 100, 360), { progress: 1, open: true })
    assert.deepEqual(drawerDrag(side, false, -dir * 500, 360), { progress: 0, open: false })
  }
})
test('only user interaction detaches from the latest message, layout changes and stale momentum do not', () => {
  const pos = new TranscriptPosition()
  pos.distance = 920
  assert.equal(pos.following, true)
  assert.equal(pos.jump, false)
  pos.beginDrag()
  pos.settle(260)
  assert.equal(pos.following, false)
  assert.equal(pos.jump, true)
  pos.actionHeight = 290
  assert.equal(pos.jump, false)
  pos.beginMomentum()
  pos.settle(450)
  assert.equal(pos.jump, true)
  pos.older()
  pos.distance = 800
  assert.equal(pos.following, false)
  pos.latest()
  pos.settle(854)
  assert.equal(pos.following, true)
  assert.equal(pos.jump, false)
  pos.beginDrag()
  pos.settle(31)
  assert.equal(pos.following, true)
  pos.beginMomentum()
  pos.settle(442)
  assert.equal(pos.following, false)
})
test('an obsolete approval receipt cannot appear under a new call, a new turn or after reconnect', async (t) => {
  for (const next of ['new-call', 'new-turn', 'new-instance', 'running']) {
    const { c, output, approval, requests } = rig()
    t.after(() => c.dispose())
    await c.start()
    const r = c.all[0]
    c.active = r
    output.phase = 'pending'
    await c.sync(r)
    const old = r.pending!
    output.rejection = 'approval_unavailable'
    await c.decide(r, old, 'once')
    assert.match(r.receipt!, /不可用/)
    if (next === 'new-call') approval.call_id = 'second'
    if (next === 'new-turn') approval.turn_id = 't2'
    if (next === 'new-instance') approval.instance_id = 'restarted'
    if (next === 'running') Object.assign(output, { phase: 'running', turn: 't2' })
    await c.read(r)
    assert.ok(!r.receipt)
    await c.connect()
    assert.ok(!r.receipt)
    if (next !== 'running') assert.ok(r.pending && c.canDecide(r, r.pending))
    assert.equal(c.canDecide(r, old), false)
    assert.equal(requests.filter((x) => x.type === 'approval.decision').length, 1)
  }
})

test('session.timing is projected by the host for both newest and older history', async (t) => {
  for (const timed of [true, false]) {
    const { c, requests, hooks } = rig('cc', timed ? ['session.timing'] : [])
    t.after(() => c.dispose())
    const timing = timed ? { sent_at_ms: 1798200000000, duration_ms: 1700 } : {}
    hooks.history = async (before) => ({
      entries: [{ step: before ? 1 : 2, role: 'assistant', text: before ? 'old' : 'new', ...timing }],
      more: before === 0,
    })
    await c.start()
    const r = c.all[0]
    c.active = r
    await c.sync(r, true)
    await c.history(r, r.history[0].step)
    const history = requests.filter((x) => x.type === 'session.history')
    assert.deepEqual(
      history.map((q) => q.body.before),
      [0, 2],
    )
    assert.equal(history[0].body.wake, true)
    assert.ok(!('wake' in history[1].body))
    for (const q of history) {
      assert.equal(q.agent, r.agent)
      assert.ok(!('include_timing' in q.body))
    }
    assert.equal(r.history.length, 2)
    for (const e of r.history) {
      assert.equal(e.sent_at_ms, timed ? 1798200000000 : undefined)
      assert.equal(e.duration_ms, timed ? 1700 : undefined)
    }
  }
})

test('session and drawer project toggles stay local, independent by device, agent and surface', async (t) => {
  const { c, requests } = rig()
  t.after(() => c.dispose())
  await c.start()
  const sent = requests.length
  assert.equal(c.expanded('agent', 'codex'), true)
  assert.equal(c.expanded('sessions', 'codex', 'work'), false)
  assert.equal(c.expanded('drawer', 'codex', 'work'), true)
  c.toggleGroup('sessions', 'codex', 'work')
  c.toggleGroup('agent', 'codex')
  assert.equal(c.expanded('sessions', 'codex', 'work'), true)
  assert.equal(c.expanded('drawer', 'codex', 'work'), true)
  assert.equal(c.expanded('sessions', 'cc', 'work'), false)
  assert.equal(c.expanded('agent', 'codex'), false)
  c.toggleGroup('drawer', 'codex', 'work')
  assert.equal(c.expanded('drawer', 'codex', 'work'), false)
  assert.equal(c.expanded('sessions', 'codex', 'work'), true)
  assert.equal(requests.length, sent)
  assert.equal(c.active, undefined)
  await c.select(hosts[1])
  assert.equal(c.expanded('sessions', 'codex', 'work'), false)
  assert.equal(c.expanded('drawer', 'codex', 'work'), true)
  await c.select(hosts[0])
  assert.equal(c.expanded('sessions', 'codex', 'work'), true)
  assert.equal(c.expanded('drawer', 'codex', 'work'), false)
})
test('both project surfaces retain empty projects, count only child sessions and never create or wake them', async (t) => {
  const { c, requests } = rig()
  t.after(() => c.dispose())
  await c.start()
  const group = c.groups[0]
  const sent = requests.length
  const rows = projectRows(c, group)
  assert.deepEqual(
    rows.map((item) => [item.id, item.rooms.length]),
    [
      ['@general', 0],
      ['work', 1],
      ['empty', 0],
      ['locked', 0],
    ],
  )
  assert.equal(priority(c, rows[1].rooms)?.phase, 'pending')
  assert.equal(priority(c, rows[2].rooms), undefined)
  assert.equal(projectRows(c, group, true).length, 1)
  c.toggleGroup('sessions', group.name, 'empty')
  c.toggleGroup('drawer', group.name, 'empty')
  assert.equal(c.active, undefined)
  assert.equal(requests.length, sent)
})

test('approval cards validate typed targets and never fall back to a conflicting legacy summary', async (t) => {
  const { c, approval, output, requests } = rig('cc', ['approval.details'])
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  output.phase = 'pending'
  const typed = { operation: 'command', target_kind: 'project', target: 'Demo', content: 'echo READY', negative: 'cancel' }
  const old = { ...approval, details: undefined, summary: '{}' }
  assert.equal(details(old as any), null)
  assert.equal(details({ ...old, details: typed }), null)
  const prompt = { ...approval, details: typed }
  assert.equal(details(prompt)?.path, 'Demo')
  for (const change of [{ target_kind: 'file' }, { target: '/Users/name' }, { operation: 'unknown' }, { content: '' }])
    assert.equal(details({ ...prompt, details: { ...typed, ...change } }), null)
  Object.assign(approval, prompt)
  await c.sync(r)
  const request = requests.find(q => q.type === 'session.read')
  assert.equal(request.agent, 'cc')
  assert.deepEqual(request.body,{session_id:r.id,turn_id:'',step:-1,offset:0})
  assert.equal(c.canDecide(r, r.pending!), true)
})

test('CC approval expiry is negotiated and never inferred from a final turn or elapsed time', async (t) => {
  for (const [agent, negotiated] of [['cc', false], ['agy', true], ['codex', true], ['cc', true]] as const) {
    const { c, requests, output } = rig(agent, negotiated ? ['approval.expiry'] : [])
    t.after(() => c.dispose())
    await c.start()
    const r = c.all[0]
    c.active = r
    await c.sync(r)
    const enabled = agent === 'cc' && negotiated
    assert.equal(requests.find(x => x.type === 'session.read')?.agent,agent)
    assert.equal(c.approvalExpired(r), false)
    await c.resume(r)
    output.text = ''
    output.expired = true
    await c.read(r)
    assert.equal(c.approvalExpired(r), enabled)
    assert.equal(c.store.getState().transcript?.expiredApprovalTurn, enabled ? 't1' : undefined)
    // A flag-only change must rerender the transcript even when the final cursor is unchanged.
    const before = c.store.getState().transcript
    output.expired = false
    await c.read(r)
    if (enabled) assert.notEqual(c.store.getState().transcript, before)
    assert.equal(c.approvalExpired(r), false)
    assert.equal(c.store.getState().transcript?.expiredApprovalTurn, undefined)
    await c.resume(r)
    assert.ok(!requests.some(x => x.type === 'session.continue'))
  }
})

test('only a negotiated CC Desktop read requests and accepts a desktop prompt notice', async t => {
  for (const [name, project, supports] of [
    ['cc','work',true], ['cc','work',false], ['cc','empty',true], ['agy','work',true], ['codex','work',true],
  ] as const) {
    const { c, output, hooks, requests } = rig(name, ['session.origins', ...(supports ? ['approval.desktop-prompt'] : [])], project)
    t.after(() => c.dispose())
    await c.start()
    const r = c.all[0]
    c.active = r
    output.phase = 'running'
    hooks.delta = { desktop_approval_pending: true }
    await c.connect()
    const enabled = name === 'cc' && project === 'work' && supports
    const req = requests.find(q => q.type === 'session.read')
    assert.equal(req.agent,name)
    assert.equal(r.desktopApprovalTurn, enabled ? r.turn : undefined)
    assert.equal(c.desktopApprovalPending(r), enabled)
    assert.equal(r.pending, undefined)
    assert.equal(r.question, undefined)
  }
})

test('a desktop-only prompt changes the running view without a cursor change or any automatic action', async t => {
  const { c, requests, output, hooks } = rig('cc',['approval.desktop-prompt','session.stop.all'])
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  output.phase = 'running'
  await c.sync(r)
  r.draft = 'queued'
  c.enqueue(r)
  r.draft = 'still typing'
  const before = c.store.getState().transcript
  const cursor = [r.turn,r.phase,r.offset,r.step,r.live]
  output.text = ''
  hooks.delta = { desktop_approval_pending: true }
  await c.read(r)
  assert.deepEqual([r.turn,r.phase,r.offset,r.step,r.live], cursor)
  assert.notEqual(c.store.getState().transcript, before)
  assert.equal(c.store.getState().transcript?.desktopApprovalTurn,'t1')
  assert.ok(c.desktopApprovalPending(r) && r.paused && c.canStopRelated(r))
  assert.ok(!c.canEnqueue(r) && !c.offersContinuation(r))
  c.enqueue(r)
  await c.resume(r)
  await c.send(r)
  assert.equal(r.draft, 'still typing')
  hooks.delta = {}
  await c.read(r)
  assert.equal(c.desktopApprovalPending(r),false)
  assert.equal(c.store.getState().transcript?.desktopApprovalTurn, undefined)
  output.phase = 'completed'
  await c.read(r)
  assert.ok(r.paused && r.queue.length === 1 && r.queue[0].text === 'queued')
  assert.ok(requests.every(q => ['session.read','session.list','session.history'].includes(q.type)))
})

test('CC desktop prompts are scoped to the current running turn and foreground connection', async t => {
  const { c, output, hooks } = rig('cc', ['approval.desktop-prompt'])
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  output.phase = 'running'
  hooks.delta = { desktop_approval_pending:true }
  await c.sync(r)
  assert.ok(c.desktopApprovalPending(r))
  output.turn = 't2'
  hooks.delta = {}
  await c.read(r)
  assert.equal(r.desktopApprovalTurn, undefined)
  for (const bad of [{ session_id:'other' }, { state:'failed' }, { state:'completed', final:true },
    { final:true }, { turn_id:'idle' }, { turn_id:'' }, { desktop_approval_pending:'true' }]) {
    hooks.delta = { desktop_approval_pending:true, ...bad }
    await c.sync(r)
    assert.equal(r.desktopApprovalTurn, undefined)
  }
  hooks.delta = { desktop_approval_pending:true }
  await c.sync(r)
  assert.equal(r.desktopApprovalTurn, 't2')
  c.setForeground(false)
  assert.equal(r.desktopApprovalTurn, undefined)
  hooks.delta = {}
  c.setForeground(true)
  await new Promise(setImmediate)
  assert.equal(c.desktopApprovalPending(r), false)
  hooks.delta = { desktop_approval_pending:true }
  await c.read(r)
  assert.equal(r.desktopApprovalTurn, 't2')
  output.phase = 'offline'
  await c.read(r)
  assert.equal(r.desktopApprovalTurn, undefined)
})

test('CC requests the continuation state only with both capabilities and ignores unsolicited blocks', async t => {
  const feature = 'session.continuation-state'
  for (const agent of ['cc', 'agy', 'codex']) {
    for (const flags of [[true, true], [true, false], [false, true], [false, false]]) {
      const [hasState, hasContinue] = flags
      const { c, agents, hooks, output, requests } = rig(agent, hasState ? [feature] : [])
      t.after(() => c.dispose())
      if (!hasContinue) agents[0].capabilities = agents[0].capabilities.filter(cap => cap !== 'session.continue')
      output.phase = 'cancelled'
      hooks.delta = { continuation_blocked: true }
      await c.start()
      const r = c.all[0]
      c.active = r
      await c.sync(r)
      const requested = agent === 'cc' && hasState && hasContinue
      const body = requests.find(q => q.type === 'session.read').body
      assert.deepEqual(body,{session_id:r.id,turn_id:'',step:-1,offset:0})
      if (!hasContinue) agents[0].capabilities.push('session.continue')
      assert.equal(c.offersContinuation(r), !requested)
      assert.equal(requests.some(q => q.type === 'session.continue'), false)
    }
  }
})

test('a remote CC block alone rerenders a cancelled turn and closes late taps even after a reconnect', async t => {
  const { c, output, requests, hooks } = rig('cc', ['session.continuation-state'])
  t.after(() => c.dispose())
  output.phase = 'cancelled'
  await c.start()
  const r = c.all[0]
  c.active = r
  await c.sync(r)
  const turn = r.turn
  const cursor = [r.turn, r.step, r.offset, r.live, r.phase]
  const before = c.store.getState().transcript
  assert.equal(before?.offersContinuation, true)
  assert.ok(r.offset > 0)
  output.text = ''
  hooks.delta = { continuation_blocked: true }
  await c.read(r)
  const blocked = c.store.getState().transcript
  assert.notEqual(before, blocked)
  assert.equal(blocked?.offersContinuation, false)
  assert.equal(c.offersContinuation(r), false)
  assert.deepEqual([r.turn, r.step, r.offset, r.live, r.phase], cursor)
  await c.resume(r, turn)
  await c.read(r)
  assert.equal(c.store.getState().transcript, blocked)
  hooks.delta = {}
  await c.connect()
  assert.equal(c.offersContinuation(r), false)
  await c.resume(r, turn)
  output.turn = 't2'
  await c.read(r)
  assert.equal(c.offersContinuation(r), true)
  await c.resume(r, turn)
  assert.ok(!requests.some(q => ['session.continue','approval.decision','message.send'].includes(q.type)))
})

test('a new CC client consumes a desktop block on its first read, including reconnect while syncing', async t => {
  for (const reconnect of [false, true]) {
    const { c, output, requests, hooks } = rig('cc', ['session.continuation-state'])
    t.after(() => c.dispose())
    await c.start()
    const r = c.all[0]
    c.active = r
    output.phase = 'cancelled'
    hooks.delta = { continuation_blocked: true }
    if (reconnect) await c.connect()
    else await c.sync(r)
    assert.equal(requests.find(q => q.type === 'session.read').agent, 'cc')
    assert.equal(r.phase, 'cancelled')
    assert.equal(c.offersContinuation(r), false)
    assert.ok(c.canPost(r))
    await c.resume(r)
    assert.equal(requests.some(q => q.type === 'session.continue'), false)
  }
})

test('a CC block only applies to the matching final cancelled delta with a literal true flag', async t => {
  const { c, output, requests, hooks } = rig('cc', ['session.continuation-state', 'approval.expiry'])
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  output.phase = 'cancelled'
  for (const override of [
    { session_id: 'other' }, { final: false }, { final: 'true' }, { state: 'running' }, { state: 'failed' },
    { turn_id: 'idle' }, { turn_id: '' }, { continuation_blocked: 'true' }, { continuation_blocked: false },
  ]) {
    hooks.delta = { continuation_blocked: true, ...override }
    await c.sync(r)
    hooks.delta = {}
    await c.sync(r)
    assert.equal(c.offersContinuation(r), true)
  }
  Object.assign(output, { phase: 'completed', expired: true })
  hooks.delta = { continuation_blocked: true }
  await c.read(r)
  assert.ok(c.approvalExpired(r) && c.offersContinuation(r))
  output.expired = false
  await c.read(r)
  assert.equal(c.offersContinuation(r), false)
  assert.equal(requests.some(q => q.type === 'session.continue'), false)
})

test('only a user click continues a timed-out CC approval and it never sends queued messages', async t => {
  const { c, requests, output } = rig('cc', ['approval.expiry'])
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  output.phase = 'running'
  await c.sync(r)
  r.draft = 'queued'
  c.enqueue(r)
  r.draft = 'keep me'
  Object.assign(output, { phase: 'completed', expired: true })
  await c.read(r)
  assert.equal(r.paused, true)
  assert.equal(c.approvalExpired(r), true)
  assert.ok(r.queue.length === 1 && r.queue[0].text === 'queued')
  const writes = () => requests.filter(x => ['message.send', 'session.continue', 'approval.decision'].includes(x.type))
  await c.read(r)
  c.setForeground(false)
  assert.equal(r.expiredApprovalTurn, undefined)
  assert.equal(c.approvalExpired(r), false)
  await c.resume(r)
  c.setForeground(true)
  await new Promise(resolve => setTimeout(resolve, 10))
  assert.equal(c.approvalExpired(r), true)
  assert.deepEqual(writes(), [])
  const turn = r.turn
  await Promise.all([c.resume(r, turn), c.resume(r, turn)])
  assert.deepEqual(writes().map(x => [x.type, x.body]), [['session.continue', { session_id: 'current', turn_id: 't1' }]])
  assert.equal(r.phase, 'waiting')
  assert.equal(c.approvalExpired(r), false)
  assert.equal(r.draft, 'keep me')
  Object.assign(output, { phase: 'running', turn: 't2', expired: false })
  await c.read(r)
  output.phase = 'completed'
  await c.read(r)
  assert.equal(c.approvalExpired(r), false)
  assert.ok(r.paused && r.queue.length === 1)
  assert.equal(writes().length, 1)
})

test('expired approvals never carry over to rejection, failure, cancellation or later turns', async t => {
  const { c, requests, output, approval } = rig('cc', ['approval.expiry'])
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  output.phase = 'pending'
  await c.sync(r)
  const original = r.pending!
  Object.assign(output, { phase: 'completed', expired: true })
  await c.read(r)
  assert.ok(c.approvalExpired(r) && !r.pending && !r.receiptKey)
  await c.decide(r, original, 'once')
  const oldTurn = r.turn
  for (const phase of ['running', 'failed', 'cancelled']) {
    output.phase = phase
    await c.read(r)
    assert.equal(c.approvalExpired(r), false)
    assert.equal(r.expiredApprovalTurn, undefined)
  }
  Object.assign(output, { phase: 'completed', turn: 't2', expired: false })
  await c.read(r)
  assert.equal(c.approvalExpired(r), false)
  output.expired = true
  await c.read(r)
  assert.equal(c.approvalExpired(r), true)
  await c.resume(r, oldTurn)
  Object.assign(approval, { approval_id: 'new-request', turn_id: 't3' })
  Object.assign(output, { phase: 'pending', turn: 't3', expired: false })
  await c.read(r)
  assert.equal(c.approvalExpired(r), false)
  output.phase = 'completed'
  await c.decide(r, r.pending!, 'deny')
  assert.equal(c.approvalExpired(r), false)
  await c.resume(r)
  assert.equal(requests.filter(x => x.type === 'approval.decision').length, 1)
  assert.equal(requests.some(x => x.type === 'session.continue'), false)
})

test('a CC continuation in doubt is held for manual resync, ordinary interrupted turns still continue', async t => {
  for (const expired of [false, true]) {
    const { c, requests, output } = rig('cc', expired ? ['approval.expiry'] : [])
    t.after(() => c.dispose())
    await c.start()
    const r = c.all[0]
    c.active = r
    Object.assign(output, { phase: expired ? 'completed' : 'cancelled', expired })
    await c.sync(r)
    output.rejection = 'rejected_or_unknown'
    await c.resume(r)
    assert.equal(r.uncertain, true)
    await c.resume(r)
    assert.equal(requests.filter(x => x.type === 'session.continue').length, 1)
    assert.ok(!requests.some(x => ['message.send', 'approval.decision'].includes(x.type)))
  }
})

test('a disappearing CC card proves no decision or timeout, and its return clears the temporary hint', async t => {
  const { c, requests, output } = rig('cc', ['approval.expiry'])
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  output.phase = 'pending'
  await c.sync(r)
  const original = r.pending!
  output.phase = 'running'
  await c.read(r)
  assert.equal(r.receiptKey, 'receipt.ccApprovalMissing')
  assert.equal(c.approvalExpired(r), false)
  assert.equal(c.offersContinuation(r), false)
  assert.equal(c.canDecide(r, original), false)
  output.phase = 'pending'
  await c.read(r)
  assert.ok(!r.receipt && r.pending && c.canDecide(r, r.pending))
  assert.equal(c.canDecide(r, original), false)
  output.phase = 'completed'
  await c.read(r)
  assert.equal(r.receipt, '')
  assert.equal(c.offersContinuation(r), false)
  assert.ok(!requests.some(q => ['message.send','session.continue','approval.decision'].includes(q.type)))
})

test('a CC denial with or without its receipt closes continuation for that turn only', async t => {
  for (const replyLost of [false, true]) {
    const { c, requests, output, approval, hooks } = rig('cc', ['approval.expiry'])
    t.after(() => c.dispose())
    await c.start()
    const r = c.all[0]
    c.active = r
    output.phase = 'pending'
    await c.sync(r)
    if (replyLost) hooks.lostReply = 'approval.decision'
    output.phase = 'cancelled'
    await c.decide(r, r.pending!, 'deny')
    assert.equal(c.offersContinuation(r), false)
    await c.connect()
    assert.equal(r.phase, 'cancelled')
    assert.equal(c.offersContinuation(r), false)
    await c.resume(r)
    Object.assign(output, { phase: 'completed', expired: true })
    await c.sync(r)
    assert.equal(c.approvalExpired(r), false)
    assert.equal(c.offersContinuation(r), false)
    await c.resume(r)
    Object.assign(approval, { approval_id: 'next', turn_id: 't2' })
    Object.assign(output, { phase: 'pending', turn: 't2', expired: false })
    await c.read(r)
    assert.ok(c.canDecide(r, r.pending!))
    output.phase = 'cancelled'
    await c.read(r)
    assert.equal(c.offersContinuation(r), true)
    await c.resume(r, 't1')
    assert.deepEqual(requests.filter(q => ['approval.decision','session.continue'].includes(q.type))
      .map(q => [q.type, q.body.turn_id, q.body.choice]), [['approval.decision', 't1', 'deny']])
  }
})

test('CC continuation stays single use across lost replies, disconnects and late terminal snapshots', async t => {
  for (const terminal of ['cancelled', 'completed']) {
    for (const result of ['submitted', 'rejected_or_unknown', 'offline']) {
      const { c, requests, output, hooks } = rig('cc', ['approval.expiry'])
      t.after(() => c.dispose())
      await c.start()
      const r = c.all[0]
      c.active = r
      output.phase = 'running'
      await c.sync(r)
      r.draft = 'queued'
      c.enqueue(r)
      r.draft = 'preserved'
      Object.assign(output, { phase: terminal, expired: terminal === 'completed' })
      await c.read(r)
      assert.equal(c.offersContinuation(r), true)
      if (result === 'offline') hooks.lostReply = 'session.continue'
      if (result === 'rejected_or_unknown') output.rejection = result
      await Promise.all([c.resume(r), c.resume(r)])
      assert.equal(c.offersContinuation(r), false)
      assert.equal(c.approvalExpired(r), false)
      if (!c.online) await c.connect()
      await c.resync(r)
      assert.equal(r.phase, terminal)
      assert.equal(c.offersContinuation(r), false)
      await c.resume(r)
      // Changing the same turn from expired to interrupted (or back) is not a new turn.
      Object.assign(output, { phase: terminal === 'completed' ? 'cancelled' : 'completed', expired: terminal !== 'completed' })
      await c.connect()
      assert.equal(c.offersContinuation(r), false)
      assert.equal(c.approvalExpired(r), false)
      assert.equal(c.canPost(r), true)
      await c.resume(r)
      Object.assign(output, { phase: 'cancelled', turn: 't2', expired: false })
      await c.read(r)
      assert.equal(c.offersContinuation(r), true)
      output.turn = 't1'
      await c.read(r)
      assert.equal(c.offersContinuation(r), false)
      await c.resume(r)
      assert.equal(r.draft, 'preserved')
      assert.equal(r.paused, true)
      assert.deepEqual(r.queue.map(item => item.text), ['queued'])
      assert.deepEqual(requests.filter(x => ['session.continue','message.send','approval.decision'].includes(x.type))
        .map(x => [x.type, x.body]), [['session.continue', {session_id:'current', turn_id:'t1'}]])
    }
  }
})

test('CC continuation is scoped to one computer even with the same session and turn IDs', async t => {
  const { c, requests, output } = rig('cc')
  t.after(() => c.dispose())
  await c.start()
  output.phase = 'cancelled'
  const a = c.all[0]
  c.active = a
  await c.sync(a)
  await c.resume(a)
  await c.select(hosts[1])
  const b = c.all[0]
  c.active = b
  await c.sync(b)
  assert.equal(c.offersContinuation(b), true)
  await c.select(hosts[0])
  c.active = a
  await c.sync(a)
  assert.equal(c.offersContinuation(a), false)
  await c.resume(a)
  assert.equal(requests.filter(q => q.type === 'session.continue').length, 1)
})

test('CC suggestion sends directly, preserves a typed draft and rejects stale cards and double taps',async t=>{
  const {c,requests,hooks,output}=rig('cc')
  t.after(()=>c.dispose())
  const last:Entry={step:3,role:'assistant',text:'Done',progress:{reply_to:'original',replies:['Run tests','Stop']}}
  hooks.history=async()=>({entries:[last],more:false})
  output.text='Done'
  await c.start()
  const r=c.all[0]
  c.active=r
  await c.sync(r)
  r.draft='keep me'
  await c.replyToSuggestion(r,{...last},'Stop')
  await c.replyToSuggestion(r,last,'Other')
  assert(!requests.some(x=>x.type==='message.send'))
  await Promise.all([c.replyToSuggestion(r,last,'Run tests'),c.replyToSuggestion(r,last,'Run tests')])
  const sent=requests.filter(x=>x.type==='message.send')
  assert.equal(sent.length,1)
  assert.equal(sent[0].body.text,'Run tests')
  assert.equal(sent[0].body.suggestion,'original')
  assert.equal(r.draft,'keep me')
})
