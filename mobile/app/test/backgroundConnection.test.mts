import assert from 'node:assert/strict'
import { test, type TestContext } from 'node:test'
import { setImmediate as flush } from 'node:timers/promises'
import { Client, type Json } from '../src/data/client.ts'
import { downloadReplyFile } from '../src/data/replyFiles.ts'

const frame = (type: string, body: Json) => ({ type, body })
const done = (turn = 't1', final = true) => frame('message.delta', {
  session_id: 's', turn_id: turn, step: 1, offset: 0, text: '', reset: true, final,
  state: final ? 'completed' : 'running',
})
const submitted = frame('session.result', { accepted: true, code: 'submitted' })
const file = { id: 'a'.repeat(32), name: 'file.txt', size: 1, media_type: 'text/plain', sha256: 'b'.repeat(64) }
const pick = { model: 'next', effort: 'high' }
const models = [{ id: 'next', name: 'Next', efforts: ['high'] }]
type Call = { op: string; device: string; handle: string; type: string; body: Json }

async function rig(t: TestContext, name = 'codex', cli = false) {
  t.mock.timers.enable({ apis: ['Date', 'setInterval', 'setTimeout'], now: Date.now() })
  const agent = { name, available: true, capabilities: [
    'session.list', 'session.read', 'session.history', 'session.stream', 'agent.route', 'session.origins',
    'session.start', 'permission.start', 'message.start-options', 'message.send', 'message.model',
    'session.file.read', 'session.file.stream', 'attachment.chunks', 'approval.details', 'approval.decision', 'session.delete',
  ] }
  const snapshot = () => structuredClone({ agents: [agent] })
  const hooks: Record<string, (q: Call) => Json | Promise<Json>> = {}
  const log: Call[] = []
  const calls = (key: string) => log.filter(q => (q.type || q.op) === key)
  const writes = () => log.filter(q => q.op === 'request' &&
    !['device.hello', 'session.list', 'session.history', 'session.read'].includes(q.type)).map(q => q.type)
  const c = new Client({
    async call(q: any) {
      log.push(q)
      const key = q.type || q.op
      if (hooks[key]) return hooks[key](q)
      switch (key) {
        case 'list': return { devices: [{ device: 'A' }, { device: 'B' }] }
        case 'open': return { handle: q.device + calls('open').length, snapshot: snapshot() }
        case 'device.hello': return frame('device.snapshot', snapshot())
        case 'session.list': return frame('session.snapshot', {
          agent: name, models, projects: [{ id: 'p', name: 'Demo', can_create: true,
            start_models: models, start_permissions: ['default', 'plan'], ...(cli && { origin: 'cli' }) }],
          sessions: [{ id: 's', project: 'p', title: 'Session', can_delete: true }],
        })
        case 'session.history': return frame('session.page', { session_id: 's', entries: [] })
        case 'session.read': return done()
        case 'newUploadId': return { id: 'c'.repeat(32) }
        case 'uploadBlock': return { data: 'YQ==' }
        default: return q.op === 'request' ? submitted : {}
      }
    },
  })
  t.after(() => c.dispose())
  const tick = async (ms: number) => { t.mock.timers.tick(ms); await flush() }
  await c.start()
  const r = c.all[0]
  c.open(r)
  await flush()
  return { c, r, calls, log, agent, snapshot, hooks, tick, writes }
}

for (const agent of ['cc', 'codex', 'agy']) {
  test(agent + ' pauses the native picker visit and reuses one link without replaying or walking the catalog', async t => {
    const { c, r, calls, log, hooks, tick, writes, snapshot } = await rig(t, agent)
    const selection = Promise.withResolvers<Json>()
    hooks.pickUploads = () => selection.promise
    r.draft = 'not submitted'
    r.pick = pick
    r.queue = [{ text: 'later', pick }]
    const picker = c.uploads.pick(r, 'file')
    assert.ok(r.picking)
    c.setForeground(false)
    c.setForeground(false)
    const before = log.length
    await tick(4000)
    await Promise.all([c.read(r), c.sync(r), c.refresh(), c.send(r), c.advance(r)])
    assert.equal(log.length, before)
    assert.equal(c.online, false)
    assert.equal(calls('close').length, 0)
    const hello = Promise.withResolvers<Json>()
    hooks['device.hello'] = () => hello.promise
    c.setForeground(true)
    c.setForeground(true)
    selection.resolve({ files: [file] })
    await picker
    await c.refresh()
    assert.ok(!c.online && !c.canPost(r))
    assert.deepEqual(log.slice(before).map(q => q.type), ['device.hello'])
    hello.resolve(frame('device.snapshot', snapshot()))
    await flush()
    assert.ok(c.online && c.active === r && !r.picking)
    assert.deepEqual(r.attachments, [file])
    assert.equal(r.draft, 'not submitted')
    assert.equal(r.pick, pick)
    assert.ok(r.paused)
    assert.deepEqual(r.queue, [{ text: 'later', pick }])
    assert.deepEqual(log.slice(before).filter(q => q.op === 'request').map(q => [q.handle, q.type]), [
      ['A1', 'device.hello'], ['A1', 'session.history'], ['A1', 'session.read'],
    ])
    assert.equal(calls('session.history').at(-1)?.body.wake, undefined)
    assert.equal(calls('open').length, 1)
    assert.deepEqual(writes(), [])
  })
}

test('foreground checks a new draft again without applying its model, permission or pending attachment', async t => {
  const { c, calls, writes } = await rig(t, 'cc')
  const g = c.group('cc')!
  c.newRoom(g, g.projects[0])
  await flush()
  const draft = c.active!
  draft.draft = 'first'
  draft.pick = pick
  draft.attachments = [file]
  draft.startPermission = 'plan'
  const lists = calls('session.list').length
  c.setForeground(false)
  c.setForeground(true)
  await flush()
  assert.ok(c.online && c.active === draft && !draft.id)
  assert.equal(calls('open').length, 1)
  assert.equal(calls('session.list').length, lists + 1)
  assert.ok(calls('session.list').every(q => q.body.intent !== 'prepare-start'))
  assert.equal(draft.draft, 'first')
  assert.equal(draft.startPermission, 'plan')
  assert.equal(draft.pick, pick)
  assert.deepEqual(draft.attachments, [file])
  assert.deepEqual(writes(), [])
})

for (const failure of ['probe', 'invalid', 'history', 'read']) {
  test('one automatic read-only reopen after a failed ' + failure + ' on the retained CLI connection', async t => {
    const { c, r, calls, hooks, writes, tick } = await rig(t, 'cc', true)
    assert.ok(c.isCLI(r))
    c.setForeground(false)
    await tick(120000)
    assert.equal(calls('device.hello').length, 0)
    const key = failure === 'history' || failure === 'read' ? 'session.' + failure : 'device.hello'
    hooks[key] = () => {
      delete hooks[key]
      if (failure === 'invalid') return submitted
      throw Error('lost link')
    }
    c.setForeground(true)
    await flush()
    assert.ok(c.online && c.active === r && c.canPost(r))
    assert.deepEqual(calls('open').map(q => q.device), ['A', 'A'])
    assert.deepEqual(calls('close').map(q => q.handle), ['A1'])
    assert.equal(calls('session.read').at(-1)?.handle, 'A2')
    assert.ok(calls('session.history').slice(1).every(q => !q.body.wake))
    assert.deepEqual(writes(), [])
  })
}

test('a failed fallback backs off without polling in the background or waking CLI on retry', async t => {
  const { c, r, calls, hooks, tick, writes } = await rig(t, 'cc', true)
  c.setForeground(false)
  hooks['device.hello'] = () => { throw Error('expired') }
  hooks.open = () => { delete hooks.open; throw Error('not online') }
  c.setForeground(true)
  await flush()
  assert.equal(c.status, 'offline')
  await tick(1400)
  assert.equal(calls('open').length, 2)
  await tick(350)
  assert.equal(calls('open').length, 3)
  assert.ok(c.online && c.canPost(r))
  assert.equal(calls('session.history').at(-1)?.body.wake, undefined)
  assert.deepEqual(writes(), [])
})

test('a superseded hello cannot close the newer visit to the same handle; changing desktops never reuses it', async t => {
  const { c, calls, hooks, snapshot } = await rig(t)
  const old = Promise.withResolvers<Json>()
  hooks['device.hello'] = () => old.promise
  c.setForeground(false)
  c.setForeground(true)
  c.setForeground(false)
  hooks['device.hello'] = () => frame('device.snapshot', snapshot())
  c.setForeground(true)
  await flush()
  old.reject(Error('late'))
  await flush()
  assert.ok(c.online)
  assert.equal(calls('open').length, 1)
  assert.equal(calls('close').length, 0)
  c.setForeground(false)
  await c.select(c.desktops[1])
  assert.deepEqual(calls('close').map(q => q.handle), ['A1'])
  c.setForeground(true)
  await flush()
  assert.deepEqual(calls('close').map(q => q.handle), ['A1'])
  assert.deepEqual(calls('device.hello').map(q => q.body.device_id), ['A', 'A'])
  assert.equal(calls('session.list').at(-1)?.handle, 'B2')
  c.setForeground(false)
  c.dispose()
  assert.deepEqual(calls('close').map(q => q.handle), ['A1', 'B2'])
})

for (const scenario of ['short', 'expired', 'reopen']) {
  test('an acknowledged send still waits for a different turn after ' + scenario + ' backgrounding', async t => {
    const { c, r, calls, hooks, writes, tick } = await rig(t)
    r.draft = 'once'
    await c.send(r)
    assert.equal(r.phase, 'waiting')
    r.queue = [{ text: 'another' }]
    c.setForeground(false)
    if (scenario === 'reopen') hooks['device.hello'] = () => { throw Error('expired') }
    await tick(scenario === 'expired' ? 46000 : 500)
    c.setForeground(true)
    await flush()
    assert.equal(r.phase, 'waiting')
    assert.equal(c.canPost(r), false)
    assert.equal(r.outgoing, 'once')
    assert.ok(r.paused)
    if (scenario === 'expired') {
      assert.equal(r.noteKey, 'note.submittedWaitSync')
      assert.ok(r.uncertain)
      c.setForeground(false)
      c.setForeground(true)
      await flush()
      assert.ok(r.uncertain && !c.canPost(r))
    } else {
      hooks['session.read'] = () => done('t2', false)
      await tick(100)
      assert.equal(r.turn, 't2')
      await tick(8)
      assert.equal(calls('session.read').at(-1)?.body.follow, true)
    }
    assert.deepEqual(writes(), ['message.send'])
  })
}

test('a stale delete confirmation and a submitted approval cannot be applied on a reused handle', async t => {
  const { c, r, calls, hooks, writes } = await rig(t)
  c.management.open(r)
  c.management.choose(c.management.menu!, 'delete')
  const old = c.management.menu!
  assert.equal(old.stage, 'delete')
  c.setForeground(false)
  c.setForeground(true)
  await flush()
  assert.equal(c.management.menu, undefined)
  await c.management.confirmDelete(old)
  assert.deepEqual(writes(), [])
  const approval = frame('approval.request', {
    session_id: 's', turn_id: 't1', instance_id: 'instance', call_id: 'call',
    approval_id: 'approval', expires_at_ms: Date.now() + 10000,
    details: { operation: 'command', target_kind: 'project', target: 'demo', content: 'example', negative: 'decline' },
  })
  hooks['session.read'] = () => structuredClone(approval)
  await c.read(r)
  const ref = r.pending!
  const decision = Promise.withResolvers<Json>()
  hooks['approval.decision'] = () => decision.promise
  const click = c.decide(r, ref, 'once')
  assert.equal(r.action, 'approval.decision')
  c.setForeground(false)
  assert.equal(r.pending, undefined)
  c.setForeground(true)
  await flush()
  decision.resolve(submitted)
  await click
  assert.ok(r.pending && r.pending !== ref)
  assert.equal(c.canDecide(r, r.pending), false)
  await c.decide(r, ref, 'once')
  await c.decide(r, r.pending, 'once')
  assert.equal(calls('open').length, 1)
  assert.deepEqual(writes(), ['approval.decision'])
})

for (const target of ['draft', 'queue', 'inactive']) {
  test('a paused ' + target + ' attachment batch releases staging and cannot send when its chunk returns', async t => {
    const { c, r, calls, hooks, writes } = await rig(t)
    if (target !== 'queue') {
      r.attachments = [file]
      r.draft = 'text'
    } else r.queue = [{ text: 'text', attachments: [file] }, { text: 'second' }]
    const chunk = Promise.withResolvers<Json>()
    hooks['attachment.chunk'] = () => chunk.promise
    const transfer = target === 'queue' ? c.advance(r) : c.send(r)
    await flush()
    assert.ok(r.upload && r.action === 'attachment.upload')
    if (target === 'inactive') c.back()
    c.setForeground(false)
    assert.equal(r.upload, undefined)
    assert.equal(r.action, '')
    assert.ok(!r.uncertain)
    assert.deepEqual(calls('close').map(q => q.handle), ['A1'])
    c.setForeground(true)
    await flush()
    chunk.resolve(submitted)
    await transfer
    if (target !== 'queue') {
      assert.deepEqual(r.attachments, [file])
      assert.equal(r.draft, 'text')
    } else {
      assert.deepEqual(r.queue, [{ text: 'text', attachments: [file] }, { text: 'second' }])
      assert.ok(r.paused)
    }
    assert.equal(calls('dropUpload').length, 0)
    assert.deepEqual(writes(), ['attachment.begin', 'attachment.chunk'])
  })
}

for (const kind of ['message.send', 'session.start']) {
  test('a lost ' + kind + ' acknowledgement after the final chunk replays neither the file nor the text', async t => {
    const { c, calls, hooks, writes, tick } = await rig(t)
    if (kind === 'session.start') {
      const g = c.group('codex')!
      c.newRoom(g, g.projects[0])
      await flush()
    }
    const r = c.active!
    r.attachments = [file]
    r.draft = 'file once'
    const reply = Promise.withResolvers<Json>()
    hooks[kind] = () => reply.promise
    const send = c.send(r)
    await flush()
    assert.equal(r.action, kind)
    c.setForeground(false)
    assert.ok(r.uncertain)
    c.setForeground(true)
    await flush()
    reply.resolve(submitted)
    await send
    await tick(12000)
    if (kind === 'session.start') {
      assert.ok(r.uncertain && !c.canPost(r))
      await c.send(r)
    }
    assert.equal(r.draft, 'file once')
    assert.deepEqual(r.attachments, [file])
    assert.equal(calls('open').length, 1)
    assert.equal(calls('dropUpload').length, 0)
    assert.deepEqual(writes(), ['attachment.begin', 'attachment.chunk', kind])
  })
}

test('a late send receipt cannot drop a queued attachment or replay it after a completed readback', async t => {
  const { c, r, hooks, writes, tick } = await rig(t)
  const queue = [{ text: 'first', attachments: [file], pick }, { text: 'second' }]
  r.queue = queue
  r.draft = 'other'
  const gate = Promise.withResolvers<Json>()
  hooks['message.send'] = () => gate.promise
  const send = c.advance(r)
  await flush()
  assert.equal(r.action, 'message.send')
  c.setForeground(false)
  c.setForeground(true)
  await flush()
  assert.ok(c.online && r.phase === 'completed' && !r.uncertain)
  gate.resolve(submitted)
  await send
  await tick(2000)
  assert.deepEqual(r.queue, queue)
  assert.ok(r.paused)
  assert.equal(r.draft, 'other')
  assert.deepEqual(writes(), ['attachment.begin', 'attachment.chunk', 'message.send'])
})

test('a changed offer forces a new catalog before restoring access, even on an immediate return', async t => {
  const { c, r, agent, calls, writes } = await rig(t)
  r.draft = 'keep'
  c.setForeground(false)
  agent.capabilities = agent.capabilities.filter(cap => cap !== 'message.send')
  c.setForeground(true)
  await flush()
  assert.equal(calls('open').length, 1)
  assert.equal(calls('session.list').length, 2)
  assert.equal(c.canPost(r), false)
  await c.send(r)
  assert.deepEqual(writes(), [])
  assert.equal(r.draft, 'keep')
})

test('AGY waits for a readable new turn through transient misses without submitting twice', async t => {
  const { c, r, hooks, tick, writes } = await rig(t, 'agy')
  r.draft = 'once'
  hooks['session.read'] = () => frame('session.result', { accepted: false, code: 'not_available' })
  await c.send(r)
  assert.equal(r.phase, 'waiting')
  assert.equal(r.noteKey, undefined)
  assert.equal(c.canPost(r), false)
  await tick(18_000)
  assert.equal(r.phase, 'waiting')
  assert.ok(!r.uncertain)
  hooks['session.read'] = () => done()
  await tick(2000)
  assert.equal(r.phase, 'waiting')
  hooks['session.read'] = () => done('t2', false)
  await tick(2000)
  assert.equal(r.phase, 'running')
  assert.equal(r.turn, 't2')
  assert.deepEqual(writes(), ['message.send'])
})

test('network changes coalesce and recover an accepted send without replay or losing its turn guard', async t => {
  const { c, r, calls, hooks, snapshot, tick, writes } = await rig(t)
  let path = 'lan'
  hooks.open = () => ({ handle: 'route-' + path, snapshot: snapshot(), transport: path })
  c.networkChanged()
  c.networkChanged()
  await tick(400)
  assert.equal(c.transport, 'lan')
  assert.equal(calls('open').length, 2)
  r.draft = 'do not repeat'
  await c.send(r)
  path = 'relay'
  c.networkChanged()
  await tick(400)
  assert.equal(c.transport, 'relay')
  assert.equal(r.phase, 'waiting')
  assert.equal(r.outgoing, 'do not repeat')
  assert.equal(c.canPost(r), false)
  hooks['session.read'] = () => done('t2', false)
  await tick(500)
  assert.equal(r.turn, 't2')
  c.change({ preferLAN: false })
  await tick(400)
  assert.equal((calls('open').at(-1) as unknown as Json).prefer_lan, false)
  const count = calls('open').length
  c.networkChanged()
  await tick(400)
  assert.equal(calls('open').length, count)
  assert.deepEqual(writes(), ['message.send'])
})
test('a route change drains concurrent previews and a multi-batch APK before reconnecting once', async t => {
  const { c, r, hooks, calls, tick, writes } = await rig(t)
  const first = Promise.withResolvers<Json>(), last = Promise.withResolvers<Json>()
  const preview = Promise.withResolvers<Json>()
  hooks.download = () => [first, preview, last][calls('download').length - 1].promise
  const start = (name: string) => downloadReplyFile(
    r.id, { uri: '/work/' + name, id: name }, 'file:///cache/' + name, 1000000,
    () => c.online && c.active === r, q => c.downloadFile(r, q),
  )
  const apk = start('tapit.apk'), image = start('preview.jpg')
  c.networkChanged()
  await tick(400)
  assert.equal(calls('close').length, 0)
  first.resolve({ name: 'tapit.apk', size: 200000, version: 'a', offset: 131072, done: false })
  preview.resolve({ name: 'preview.jpg', size: 1000, version: 'b', offset: 1000, done: true })
  assert.equal(await image, 1000)
  c.networkChanged()
  await tick(700)
  assert.deepEqual(calls('download').map(q => q.handle), ['A1', 'A1', 'A1'])
  assert.equal(calls('close').length, 0)
  last.resolve({ name: 'tapit.apk', size: 200000, version: 'a', offset: 200000, done: true })
  assert.equal(await apk, 200000)
  await tick(700)
  assert.deepEqual(calls('close').map(q => q.handle), ['A1'])
  assert.equal(calls('open').length, 2)
  assert.equal(calls('download').length, 3)
  assert.deepEqual(writes(), [])
})

test('a lost download does not block a new link or release a newer transfer on a late callback', async t => {
  const { c, r, hooks, calls, tick } = await rig(t)
  const old = Promise.withResolvers<Json>(), current = Promise.withResolvers<Json>()
  const read = () => c.downloadFile(r, {session_id: r.id, ref: 'ref', name: 'a', offset: 0, dest: 'a'})
  hooks.download = () => old.promise
  const stale = read()
  await c.connect()
  assert.equal(calls('open').length, 2)
  hooks.download = () => current.promise
  const next = read()
  old.reject(Error('stale connection'))
  assert.equal(await stale, undefined)
  c.networkChanged()
  await tick(400)
  assert.equal(calls('open').length, 2)
  current.resolve({ file_error: 'storage' })
  assert.equal((await next)?.file_error, 'storage')
  await tick(400)
  assert.equal(calls('open').length, 3)
  assert.equal(calls('download').length, 2)
})

test('a broken transport still drops the link during download without replay', async t => {
  const { c, r, hooks, calls, tick } = await rig(t)
  const gate = Promise.withResolvers<Json>()
  hooks.download = () => gate.promise
  const transfer = c.downloadFile(r, {session_id: r.id, ref: 'ref', name: 'a', offset: 0, dest: 'a'})
  c.networkChanged()
  gate.reject(Error('offline'))
  assert.equal(await transfer, undefined)
  assert.equal(c.online, false)
  await tick(2000)
  assert.equal(c.online, true)
  assert.equal(calls('download').length, 1)
  assert.equal(calls('open').length, 2)
})
