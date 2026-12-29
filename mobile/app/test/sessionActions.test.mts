import { test, type TestContext } from 'node:test'
import assert from 'node:assert/strict'
import { Client, type Project, type Thread } from '../src/data/client.ts'
import { uploadLabels } from '../src/data/uploads.ts'
import type { PermissionMode } from '../src/data/permissions.ts'

const result = (ok: boolean, code = 'submitted') => ({ type: 'session.result', body: { accepted: ok, code } })

async function fixture(t: TestContext, name = 'cc', modes: PermissionMode[] = []) {
  const device = { device: 'd', name: 'Desktop', pin: '', relay: '' }
  const agent = { name, available: true, capabilities: [
    'agent.route', 'session.list', 'session.start', 'message.send', 'session.history', 'session.read',
    'permission.start', 'session.archive', 'session.delete', 'session.rename', 'session.task', 'attachment.chunks',
    ...(name === 'cc' ? ['session.delete-pending'] : []),
  ] }
  const p: Project = { id: 'p', name: 'Project', can_create: true, start_permissions: modes }
  const sessions: Thread[] = [{ id: 's', title: 'Current', project: p.id, can_archive: true, can_delete: true }]
  const commands: any[] = []
  const host = { turn: 'prior', entries: [{ step: 1, role: 'user', text: 'first' }] }
  const deferred = Promise.withResolvers<any>()
  const hooks: Record<string,(q:any)=>any> = {}
  const c = new Client({ async call(q: any) {
    if (q.op === 'list') return { devices: [device] }
    if (q.op === 'open') return { handle: 'phone', snapshot: { agents: [agent] } }
    if (q.op !== 'request') return hooks[q.op]?.(q) ?? {}
    switch (q.type) {
      case 'device.hello': return { type: 'device.snapshot', body: { agents: [agent] } }
      case 'session.list':
        return { type: 'session.snapshot', body: { agent: name, projects: [{ ...p }], sessions: sessions.map(s => ({ ...s })) } }
      case 'session.history':
        return { type: 'session.page', body: { session_id: q.body.session_id, entries: [...host.entries] } }
      case 'session.read':
        return { type: 'message.delta', body: { session_id: q.body.session_id, turn_id: host.turn,
          step: 2, reset: true, final: true, state: 'completed', text: '', offset: 0 } }
      default:
        commands.push(q)
        return hooks[q.type]?.(q) ?? deferred.promise
    }
  } })
  t.after(() => c.dispose())
  await c.start()
  const existing = c.all[0]
  async function visit() {
    c.active = existing
    await c.sync(existing)
    assert.equal(existing.phase, 'completed')
    return existing
  }
  function draft() {
    c.newRoom(c.groups[0], c.groups[0].projects[0])
    return c.active!
  }
  return { c, hooks, commands, sessions, deferred, existing, visit, draft, host }
}

for (const [agent, mode] of [['cc', 'acceptEdits'], ['agy', 'review'], ['codex', 'on-request']] as const) {
  test(agent + ' only offers verified first-turn options and restores the exact draft on refusal', async t => {
    const { c, commands, draft, deferred } = await fixture(t, agent, [mode, mode, 'custom'])
    const r = draft()
    assert.deepEqual(c.permissions.startChoices(r), [mode])
    assert.equal(c.permissions.selectStart(r, 'custom'), false)
    assert.equal(c.permissions.selectStart(r, mode), true)
    assert.equal(commands.length, 0)
    const text = '  a first line\nsecond line  '
    r.draft = text
    const send = c.send(r)
    assert.equal(c.store.getState().transcript?.outgoing, text.trim())
    assert.equal(c.store.getState().draft.text, '')
    assert.equal(c.recent.length, 0)
    assert.equal(c.all.length, 1)
    await c.send(r)
    assert.equal(c.permissions.selectStart(r), false)
    assert.deepEqual(commands.map(q => q.type), ['session.start'])
    assert.deepEqual(commands[0].body, { agent, project: 'p', permission: mode, text: text.trim() })
    deferred.resolve(result(false, 'start_not_dispatched'))
    await send
    assert.equal(c.store.getState().draft.text, text)
    assert.equal(r.startPermission, mode)
    assert.equal(r.receiptKey, 'receipt.startNotDispatched')
    assert.equal(r.outgoing, undefined)
    assert.equal(r.uncertain, false)
    assert.equal(r.id, '')
    assert.equal(c.all.length, 1)
  })
}

test('a revoked first-turn choice blocks dispatch until the user returns to desktop defaults', async t => {
  const { c, draft, deferred, commands } = await fixture(t, 'codex', ['on-request'])
  const r = draft()
  r.draft = 'hello'
  assert.ok(c.permissions.selectStart(r, 'on-request'))
  c.project(r)!.start_permissions = []
  assert.ok(c.permissions.invalidStart(r))
  await c.send(r)
  assert.equal(commands.length, 0)
  assert.ok(c.permissions.selectStart(r))
  const sending = c.send(r)
  assert.ok(!('permission' in commands[0].body))
  deferred.resolve(result(false, 'not_available'))
  await sending
  assert.equal(r.draft, 'hello')
})

test('CC paints before the request returns, preserves the bubble while Desktop lags and reconciles the transcript once', async t => {
  const { c, visit, deferred, host, commands } = await fixture(t)
  const r = await visit()
  r.draft = 'second'
  const send = c.send(r)
  assert.equal(c.store.getState().draft.text, '')
  assert.equal(c.store.getState().transcript?.outgoing, 'second')
  await c.send(r)
  assert.equal(commands.length, 1)
  deferred.resolve(result(true))
  await send
  assert.equal(r.phase, 'waiting')
  assert.equal(r.outgoing, 'second')
  assert.equal(r.receipt, '')
  assert.equal(r.note, '')
  assert.equal(r.draft, '')
  host.turn = 'next'
  host.entries.push({ step: 3, text: 'second', role: 'user' })
  await c.read(r)
  assert.equal(r.outgoing, undefined)
  assert.deepEqual(r.history.map(e => e.text), ['first', 'second'])
  assert.equal(commands.length, 1)
})

test('CC definite non-delivery withdraws only the optimistic bubble, restores the text and lets the user retry', async t => {
  const { c, visit, deferred, commands } = await fixture(t)
  const r = await visit()
  const text = '  draft\nwith whitespace  '
  r.draft = text
  const sending = c.send(r)
  assert.equal(c.store.getState().draft.text, '')
  assert.equal(r.outgoing, text.trim())
  deferred.resolve(result(false, 'prompt_not_submitted'))
  await sending
  assert.equal(c.store.getState().draft.text, text)
  assert.equal(c.store.getState().draft.held, true)
  assert.equal(r.receiptKey, 'receipt.promptNotSubmitted')
  assert.equal(r.outgoing, undefined)
  assert.equal(c.canPost(r), true)
  assert.deepEqual(commands.map(q => q.type), ['message.send'])
})

test('deletion requires a second gesture, cancellation and duplicate gestures never dispatch twice', async t => {
  const { c, visit, sessions, commands, deferred } = await fixture(t)
  const r = await visit()
  const m = c.management
  m.open(r)
  const choice = m.menu!
  assert.deepEqual(choice.actions, ['archive', 'delete'])
  m.choose(choice, 'delete')
  const cancelled = m.menu!
  assert.equal(cancelled.stage, 'delete')
  m.close(cancelled)
  m.confirmDelete(cancelled)
  assert.equal(commands.length, 0)
  m.open(r)
  m.choose(m.menu!, 'delete')
  const confirmation = m.menu!
  m.confirmDelete(choice)
  assert.equal(commands.length, 0)
  const deleting = m.confirmDelete(confirmation)
  m.confirmDelete(confirmation)
  assert.equal(m.menu?.stage, 'working')
  assert.equal(c.all.length, 1)
  assert.equal(commands.length, 1)
  assert.equal(commands[0].agent, 'cc')
  assert.equal(commands[0].type, 'session.manage')
  assert.deepEqual(commands[0].body, { session_id: 's', project: 'p', action: 'delete', confirmed: true })
  sessions.splice(0)
  deferred.resolve(result(true))
  await deleting
  assert.equal(m.menu, undefined)
  assert.equal(c.active, undefined)
  assert.equal(c.all.length, 0)
  assert.equal(c.recent.length, 0)
  assert.ok(!c.current!.trail?.[r.key])
})

test('a delayed Claude deletion points to the source chat and only reloads the catalog on recheck', async t => {
  const { c, sessions, existing: r, commands, deferred } = await fixture(t)
  const m = c.management
  m.open(r)
  m.choose(m.menu!, 'delete')
  const old = m.menu!
  const pending = m.confirmDelete(old)
  sessions[0] = { id: 's', project: 'p', title: r.title, delete_pending: { source: 'elsewhere' } }
  sessions.push({ id: 'elsewhere', project: 'p', title: 'Release review' })
  deferred.resolve(result(false, 'desktop_delete_pending'))
  await pending
  assert.equal(m.menu!.stage, 'desktop')
  assert.equal(m.deleteSource(r), 'Release review')
  assert.deepEqual(m.available(r), [])
  assert.ok(c.thread(r))
  m.close(m.menu!)
  assert.ok(m.canOpen(r))
  m.open(r)
  assert.equal(m.menu!.stage, 'desktop')
  m.confirmDelete(old)
  m.confirmDelete(m.menu!)
  sessions.splice(0, 1)
  await m.checkDelete(m.menu!)
  assert.equal(m.menu, undefined)
  assert.equal(c.thread(r), undefined)
  assert.equal(c.all[0].title, 'Release review')
  assert.deepEqual(commands.map(q => q.body.action), ['delete'])
})

test('a hidden source, refusal or older Claude backend never implies successful deletion', async t => {
  for (const code of ['desktop_delete_pending', 'rejected_or_unknown']) {
    const { c, sessions, existing: r, commands, deferred } = await fixture(t)
    const m = c.management
    m.open(r)
    m.choose(m.menu!, 'delete')
    const pending = m.confirmDelete(m.menu!)
    if (code === 'desktop_delete_pending')
      sessions[0] = { id: 's', project: 'p', title: r.title, delete_pending: {} }
    deferred.resolve(result(false, code))
    await pending
    if (code === 'desktop_delete_pending') {
      assert.equal(m.menu!.stage, 'desktop')
      assert.equal(m.deleteSource(r), undefined)
      sessions[0] = { id: 's', project: 'p', title: r.title, can_delete: true }
      await m.checkDelete(m.menu!)
    }
    assert.equal(m.menu!.stage, 'unconfirmed')
    assert.ok(c.thread(r))
    assert.equal(commands.length, 1)
  }
})

test('an archive refusal never hides the room, and no unoffered operation can be dispatched', async t => {
  const { c, commands, existing: r, deferred } = await fixture(t, 'agy')
  const m = c.management
  c.thread(r)!.can_delete = false
  m.open(r)
  assert.deepEqual(m.menu?.actions, ['archive'])
  m.choose(m.menu!, 'delete')
  assert.equal(commands.length, 0)
  const archiving = m.choose(m.menu!, 'archive')
  deferred.resolve(result(false, 'not_available'))
  await archiving
  assert.equal(m.menu?.stage, 'failed')
  assert.deepEqual(commands.map(q => q.body.action), ['archive'])
  assert.equal(c.all[0].id, 's')
})

test('stale management confirmations are bound to the same idle session and device', async t => {
  const { c, existing: r, commands } = await fixture(t)
  const m = c.management
  m.open(r)
  m.choose(m.menu!, 'delete')
  const saved = m.menu!
  r.phase = 'running'
  m.confirmDelete(saved)
  assert.deepEqual(m.available(r), [])
  r.phase = 'completed'
  r.title = 'renamed'
  m.confirmDelete(saved)
  r.title = saved.title
  c.thread(r)!.can_delete = false
  m.confirmDelete(saved)
  c.thread(r)!.can_delete = true
  await c.select(c.current!)
  m.confirmDelete(saved)
  assert.equal(commands.length, 0)
})

test('the drawer refreshes native actions after a new session finishes without resyncing its transcript', async t => {
  const { c, visit, commands } = await fixture(t)
  const r = await visit()
  const history = r.history
  c.thread(r)!.can_delete = c.thread(r)!.can_archive = false
  assert.deepEqual(c.management.available(r), [])
  await c.management.refreshDrawer(r)
  assert.deepEqual(c.management.available(r), ['archive','delete'])
  assert.equal(r.history, history)
  assert.equal(commands.length,0)
})

test('CC task buttons are bound to a visible live offer, do not transmit prompts or alter the composer', async t => {
  const { c, visit, deferred, commands } = await fixture(t)
  const r = await visit()
  r.draft = 'unrelated text'
  const task = {id:'taskA',title:'build',prompt:'Display only',actions:['here','start'] as ('start'|'here')[]}
  r.history = [{role:'assistant',step:5,text:'Summary',progress:{tasks:[task]}}]
  await c.useTask(r,{...task},'start')
  await c.useTask(r,task,'dismiss')
  assert.equal(commands.length,0)
  const request = c.useTask(r, task, 'start')
  await c.useTask(r, task, 'here')
  assert.equal(commands.length,1)
  assert.equal(commands[0].type,'session.task')
  assert.equal(commands[0].agent,'cc')
  assert.deepEqual(commands[0].body,{session_id:'s',id:'taskA',action:'start'})
  deferred.resolve(result(true))
  await request
  assert.equal(r.taskResult?.state,'start')
  assert.equal(r.draft,'unrelated text')
  r.history = [{role:'assistant',step:5,text:'Summary',progress:{tasks:[task]}}]
  assert.equal(c.canUseTask(r,task,'here'),false)
})

test('an uncertain CC task action stays unavailable after refresh and never executes the display summary',async t=>{
  const {c,visit,commands,deferred}=await fixture(t)
  const r=await visit()
  const task={id:'taskB', title:'build',prompt:'Shown to user',actions:['here'] as 'here'[]}
  const entry={role:'assistant' as const,step:7,text:'summary',progress:{tasks:[task]}}
  r.history=[entry]
  deferred.resolve(result(false,'rejected_or_unknown'))
  await c.useTask(r,task,'here')
  r.history=[entry]
  await c.useTask(r,task,'here')
  assert.equal(r.taskResult?.state,'unknown')
  assert.equal(r.taskResult?.prompt,task.prompt)
  assert.deepEqual(commands.map(q=>q.type),['session.task'])
})

const sample = { id:'f'.repeat(32), name:'普通 文件.txt', size:131073, media_type:'text/plain', sha256:'a'.repeat(64) }

async function filesFixture(t: TestContext, name = 'agy') {
  const f = await fixture(t,name,['review'])
  const dropped:string[] = []
  let attempt = 0
  const h=f.hooks
  h.pickUploads=()=>({files:[sample]})
  h.newUploadId=()=>({id:(++attempt).toString(16).padStart(32,'0')})
  h.uploadBlock=({offset})=>({data:Buffer.alloc(offset===0?131072:1,48).toString('base64')})
  h.dropUpload=({id})=>{dropped.push(id);return {}}
  h['attachment.begin']=h['attachment.chunk']=h['attachment.cancel']=()=>result(true)
  return {...f,dropped}
}

test('first-turn upload uses the draft project and streams files only on send, retries use fresh IDs',async t=>{
  const {c,draft,hooks,commands,dropped}=await filesFixture(t)
  const r=draft()
  c.permissions.selectStart(r,'review')
  await c.uploads.pick(r,'file')
  assert.equal(commands.length,0)
  r.draft='Read this'
  hooks['session.start']=()=>result(false,'start_not_dispatched')
  await c.send(r)
  assert.deepEqual(commands.map(q=>q.type),['attachment.begin','attachment.chunk','attachment.chunk','session.start'])
  for(const q of commands.slice(0,3)){
    assert.equal(q.agent,'agy')
    assert.equal(q.body.project,'p')
    assert.ok(!('session_id' in q.body))
  }
  assert.equal(commands[1].body.offset,0)
  assert.equal(commands[1].body.final,false)
  assert.equal(commands[2].body.offset,131072)
  assert.equal(commands[2].body.final,true)
  assert.equal(commands[3].body.permission,'review')
  assert.deepEqual(commands[3].body.attachments,[commands[0].body.attachment_id])
  assert.ok(!JSON.stringify(commands).includes(sample.id))
  assert.equal(r.attachments?.[0],sample)
  assert.equal(r.draft,'Read this')
  assert.equal(dropped.length,0)
  hooks['session.start']=()=>({type:'session.snapshot',body:{agent:'agy',sessions:[{project:'p',id:'created',title:'Read this'}]}})
  await c.send(r)
  assert.notEqual(commands[0].body.attachment_id,commands[4].body.attachment_id)
  assert.deepEqual(dropped,[sample.id])
  assert.equal(c.active?.id,'created')
  assert.equal(c.active?.attachments,undefined)
})

test('cancel during a file chunk prevents submitting the prompt, retains originals and removes staging',async t=>{
  const {c,visit,hooks,commands,dropped}=await filesFixture(t,'cc')
  const r=await visit()
  r.draft='keep me'
  await c.uploads.pick(r,'file')
  hooks['attachment.chunk']=()=>{ c.uploads.cancel(r);return result(true) }
  await c.send(r)
  assert.deepEqual(commands.map(q=>q.type),['attachment.begin','attachment.chunk','attachment.cancel'])
  assert.equal(commands[0].body.session_id,'s')
  assert.equal(r.upload,undefined)
  assert.equal(r.receiptKey,'upload.canceled')
  assert.equal(c.store.getState().draft.text,'keep me')
  assert.equal(r.attachments?.[0],sample)
  c.uploads.remove(r,sample)
  assert.deepEqual(dropped,[sample.id])
})

test('a rejected block, damaged local copy or revoked feature cannot turn an upload into a text-only send',async t=>{
  for(const reason of ['invalid','revoked','refused']){
    const {c,visit,hooks,commands}=await filesFixture(t)
    const r=await visit()
    await c.uploads.pick(r,'file')
    assert.equal(c.store.getState().draft.hasText,true)
    if(reason==='invalid')hooks.uploadBlock=()=>({data:'xx'})
    if(reason==='refused')hooks['attachment.chunk']=()=>result(false,'not_available')
    if(reason==='revoked')c.groups[0].capabilities=c.groups[0].capabilities.filter(v=>v!=='attachment.chunks')
    await c.send(r)
    assert.ok(!commands.some(q=>q.type==='message.send'))
    assert.equal(r.receiptKey,'upload.failed')
    assert.equal(r.attachments?.[0],sample)
    assert.equal(r.action,'')
  }
})

test('an interrupted queued upload restores one paused item and never steers a file as plain text', async t=>{
  const { c, visit, hooks, commands, dropped }=await filesFixture(t)
  const r=await visit()
  r.phase='running'
  c.groups[0].capabilities.push('message.steer')
  await c.uploads.pick(r,'image')
  r.draft='Describe'
  assert.equal(await c.steer(r),false)
  c.enqueue(r)
  assert.equal(r.attachments,undefined)
  assert.equal(r.queue[0].attachments?.[0],sample)
  assert.equal(await c.steer(r,r.queue[0]),false)
  r.phase='completed'
  hooks['attachment.chunk']=()=>result(false,'not_available')
  await c.advance(r)
  assert.equal(r.queue.length,1)
  assert.equal(r.paused,true)
  assert.equal(dropped.length,0)
  c.store.getState().actions.removeQueued(r,r.queue[0])
  assert.deepEqual(dropped,[sample.id])
  assert.ok(!commands.some(q=>q.type==='message.send'||q.type==='message.steer'))
})

test('a picker result after leaving a draft releases its handles, never attaching files to another chat', async t=>{
  const { c, draft, hooks, dropped, commands, existing }=await filesFixture(t)
  const r=draft(), picked=Promise.withResolvers<any>()
  hooks.pickUploads=()=>picked.promise
  const pending=c.uploads.pick(r,'file')
  c.open(existing)
  picked.resolve({files:[sample]})
  await pending
  assert.deepEqual(dropped,[sample.id])
  assert.equal(existing.attachments,undefined)
  assert.equal(commands.length,0)
})

test('Tapit paths reduce to file labels for display only and unrelated content stays untouched',()=>{
  const e={step:5,role:'user' as const,text:'Read\n\n[Tapit attachments]\n/Library/Caches/Tapit/uploads/'+'3'.repeat(32)+'/data/进度.md'}
  assert.deepEqual(uploadLabels(e),{...e,text:'Read',uploadNames:['进度.md']})
  for(const other of [{...e,role:'assistant' as const},{...e,text:e.text+'\n/path/private.png'}])
    assert.equal(uploadLabels(other),other)
})

for (const name of ['codex', 'cc', 'agy']) {
  test(name + ' uploads images into a running turn directly or from the queue', async t => {
    for (const queued of [true, false]) {
      const { c, visit, hooks, commands, dropped } = await filesFixture(t, name)
      const r = await visit()
      r.phase = 'running'
      r.turn = 'original'
      c.groups[0].capabilities.push('message.steer', 'attachment.steer')
      hooks.pickUploads = () => ({files:[{ ...sample, name:'capture.png', media_type:'image/png' }]})
      hooks['message.steer'] = () => result(true)
      await c.uploads.pick(r, 'image')
      r.draft = queued ? 'check the chart' : ''
      if (queued) { c.enqueue(r); r.draft = 'keep this' }
      const item = queued ? r.queue[0] : undefined
      assert.equal(c.canSteer(r, item), true)
      assert.equal(await c.steer(r, item), true)
      assert.deepEqual(commands.map(q=>q.type), ['attachment.begin','attachment.chunk','attachment.chunk','message.steer'])
      const q = commands[3]
      assert.equal(q.agent, name)
      assert.equal(q.body.turn_id,'original')
      assert.equal(q.body.session_id, 's')
      assert.ok(q.body.text)
      assert.deepEqual(q.body.attachments,[commands[0].body.attachment_id])
      assert.equal(r.draft, queued ? 'keep this' : '')
      assert.equal(r.attachments, undefined)
      assert.equal(r.queue.length,0)
      assert.deepEqual(dropped,[sample.id])
    }
  })
}

test('a turn change, cancellation or refused steer keeps the original file without starting a new turn', async t => {
  for (const scenario of ['changed','cancelled','capability','denied','unknown']) {
    const { c, visit, hooks, commands, dropped } = await filesFixture(t,'cc')
    const r = await visit()
    r.phase = 'running'
    r.turn = 'original'
    c.groups[0].capabilities.push('message.steer','attachment.steer')
    r.draft = 'keep'
    await c.uploads.pick(r,'file')
    hooks['attachment.chunk'] = () => {
      if (scenario === 'changed') r.turn = 'other'
      if (scenario === 'cancelled') c.uploads.cancel(r)
      if (scenario === 'capability') c.groups[0].capabilities = c.groups[0].capabilities.filter(v=>v!=='attachment.steer')
      return result(true)
    }
    hooks['message.steer'] = () => result(false,scenario==='denied'?'prompt_not_submitted':'rejected_or_unknown')
    assert.equal(await c.steer(r),false)
    assert.equal(r.attachments?.[0],sample)
    assert.equal(r.draft,'keep')
    assert.equal(r.upload,undefined)
    assert.equal(r.action,'')
    assert.equal(dropped.length,0)
    assert.ok(!commands.some(q=>q.type==='message.send'))
    const dispatched = scenario === 'denied'||scenario === 'unknown'
    assert.equal(commands.at(-1).type,dispatched?'message.steer':'attachment.cancel')
    assert.equal(!!r.uncertain,scenario==='unknown')
  }
})

for (const name of ['cc', 'codex', 'agy']) {
  test(name + ' rename updates the exact room while keeping history, draft and queue', async t => {
    const { c, visit, sessions, commands, deferred } = await fixture(t, name)
    const r = await visit()
    c.thread(r)!.can_rename = true
    r.queue = [{ text: 'queued' }]
    r.draft = 'keep this'
    const m = c.management
    m.open(r)
    m.choose(m.menu!, 'rename')
    const menu = m.menu!
    assert.equal(menu.stage, 'rename')
    for (const title of [' ', ' Current ', 'line\nbreak', 'a'.repeat(257)]) m.rename(menu, title)
    assert.equal(commands.length, 0)
    const saved = m.rename(menu, '  新标题 ✨ ')
    m.rename(menu, 'duplicate')
    assert.equal(commands.length, 1)
    assert.equal(commands[0].type, 'session.manage')
    assert.deepEqual(commands[0].body, { session_id:'s', project:'p', action:'rename', title:'新标题 ✨', confirmed:true })
    assert.equal(r.title, 'Current')
    sessions[0].title = '新标题 ✨'
    deferred.resolve(result(true))
    await saved
    assert.equal(c.active, r)
    assert.equal(r.title, sessions[0].title)
    assert.equal(c.thread(r)?.title, sessions[0].title)
    assert.equal(m.menu, undefined)
    assert.equal(r.draft, 'keep this')
    assert.deepEqual(r.queue, [{ text: 'queued' }])
    assert.equal(r.history[0].text, 'first')
  })
}

test('a refused or stale rename never removes a room or changes its title', async t => {
  const { c, visit, commands, deferred } = await fixture(t)
  const r = await visit()
  const m = c.management
  c.thread(r)!.can_rename = true
  m.open(r)
  m.choose(m.menu!, 'rename')
  const menu = m.menu!
  c.thread(r)!.can_rename = false
  m.rename(menu, 'stale')
  assert.equal(commands.length, 0)
  c.thread(r)!.can_rename = true
  const pending = m.rename(menu, 'pending')
  deferred.resolve(result(false, 'not_available'))
  await pending
  assert.equal(m.menu?.stage, 'failed')
  assert.equal(c.active, r)
  assert.equal(r.title, 'Current')
})
