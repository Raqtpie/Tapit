import assert from 'node:assert/strict'
import { test, type TestContext } from 'node:test'
import { Client, type Thread } from '../src/data/client.ts'

const tick = () => new Promise<void>((resolve) => setImmediate(resolve))
const frame = (type: string, body: any) => ({ type, body })
function delta(state = 'completed', text = '', turn = 't1') {
  return frame('message.delta', {
    turn_id: turn, step: 1, reset: true, state, final: state !== 'running', text, offset: text.length,
  })
}

async function fixture(ctx: TestContext, sessions?: Thread[]) {
  const agents = [{
    name: 'codex', available: true,
    capabilities: [
      'session.list', 'session.read', 'session.history', 'session.activity',
      'message.send', 'session.start', 'permission.read', 'question.answer',
    ],
  }]
  const setup = {
    reply: delta(), policy: 'on-request', rows: sessions ?? [
      { id: 's1', project: 'code', title: 'One', steps: 1, activity: 'idle' },
      { id: 's2', project: 'code', title: 'Two', steps: 2, activity: 'idle' },
    ],
  }
  const c = new Client({
    async call(cmd: any) {
      if (cmd.op === 'list') return {
        devices: ['A','B'].map((device) => ({ device, name: device, pin: 'test', relay: '' })),
      }
      if (cmd.op === 'open') return { handle: cmd.device, snapshot: { agents } }
      if (cmd.type === 'device.hello') return frame('device.snapshot', { agents })
      if (cmd.type === 'session.list') return frame('session.snapshot', {
        agent: 'codex',
        projects: [{ id: 'code', name: 'Code', can_create: true }],
        sessions: setup.rows, summary: { as_of_ms: 123, incomplete: false, unknown: 0 },
      })
      const session_id = cmd.body?.session_id
      if (cmd.type === 'session.history') return frame('session.page', { session_id, entries: [] })
      if (cmd.type === 'session.read') return frame(setup.reply.type, { ...setup.reply.body, session_id })
      if (cmd.type === 'permission.read') return frame('permission.snapshot', {
        session_id, mode: setup.policy, revision: '1', choices: ['on-request', 'full-access'],
      })
      if (cmd.type === 'session.start') return frame('session.snapshot', {
        agent: 'codex', sessions: [{ id: 'new', title: 'New', project: 'code', steps: 1 }],
      })
      return {}
    },
  })
  ctx.after(() => c.dispose())
  await c.start()
  return { c, setup, store: c.store, actions: c.store.getState().actions }
}

test('locale, folds and metadata notify the workspace, incremental text does not', async ctx => {
  const { c, store, setup } = await fixture(ctx)
  const r = c.all[0]
  c.open(r)
  await tick()
  setup.reply = delta('running','a')
  await c.read(r)
  const first = store.getState()
  let updates = 0
  ctx.after(store.subscribe(s => s.workspace, () => updates++))
  setup.reply = delta('running','abcdef')
  await c.read(r)
  c.emit()
  assert.equal(store.getState().workspace,first.workspace)
  assert.notEqual(store.getState().transcript,first.transcript)
  assert.equal(updates,0)
  c.toggleGroup('drawer',r.agent,r.project)
  assert.equal(updates,1)
  const renamed = c.current!
  await c.rename(renamed,'Workstation')
  assert.equal(updates,2)
  c.setSystemLocale('zh-Hans')
  c.change({language:'system'})
  const start = updates
  c.setSystemLocale('en-US')
  assert.equal(store.getState().workspace.language,'en')
  assert.equal(updates,start+1)
  c.setSystemLocale('en-US')
  assert.equal(updates,start+1)
  c.change({language:'zh'})
})

test('mark read stores an unvisited room without creating a recent visit or persisting its title', async ctx => {
  const { c, setup, store } = await fixture(ctx)
  const r = c.all[1]
  const host = c.current!
  const before = store.getState().workspace
  c.markRead()
  assert.deepEqual(host.trail?.[r.key],{seen:0,steps:2})
  assert.notEqual(store.getState().workspace,before)
  assert.deepEqual(c.recent,[])
  const marked = host.trail!
  setup.rows = setup.rows.map(row => ({...row, steps:row.steps! + 1}))
  await c.refresh()
  assert.equal(c.unread(r),true)
  c.open(c.all[0])
  await tick()
  assert.equal(host.trail?.[r.key].steps,2)
  c.back()
  c.markRead()
  assert.equal(c.unread(r),false)
  assert.equal(host.trail?.[r.key].steps,3)
  assert.equal(marked[r.key].steps,2)
  assert.equal(c.recent.length,1)
  assert.ok(!JSON.stringify(host.trail).includes(r.title))
})

test('an inactive client owns no heartbeat and resumes with one timer', async ctx => {
  const begin = ctx.mock.method(globalThis,'setInterval')
  const end = ctx.mock.method(globalThis,'clearInterval')
  const { c } = await fixture(ctx)
  const heartbeats = () => begin.mock.calls.filter(call => call.arguments[1] === 350)
  assert.equal(heartbeats().length,1)
  const timer = heartbeats()[0].result
  c.setForeground(false)
  c.setForeground(false)
  assert.equal(end.mock.calls.filter(call => call.arguments[0] === timer).length,1)
  c.setForeground(true)
  c.setForeground(true)
  await tick()
  assert.equal(heartbeats().length,2)
  c.dispose()
  assert.equal(end.mock.calls.filter(call => call.arguments[0] === heartbeats()[1].result).length,1)
})

test('absent idle rooms are evicted, queued messages and drafts survive a catalog gap', async ctx => {
  ctx.mock.timers.enable({apis:['Date','setInterval'], now:Date.now()})
  const { c, setup } = await fixture(ctx)
  const [idle, protectedRoom] = c.all
  c.open(idle)
  await tick()
  c.back()
  protectedRoom.draft = 'unsent'
  protectedRoom.queue = [{text:'later'}]
  const rows = setup.rows
  setup.rows = []
  await c.refresh()
  ctx.mock.timers.tick(11 * 60_000)
  await tick()
  setup.rows = rows
  await c.refresh()
  assert.notEqual(c.all[0],idle)
  assert.equal(c.all[1],protectedRoom)
  assert.equal(c.all[1].draft,'unsent')
  assert.equal(c.all[1].queue[0].text,'later')
  c.open(idle)
  assert.equal(c.active,undefined)
})

test('typing only changes the composer text and the edge between empty and nonempty', async (ctx) => {
  const { c, actions, store } = await fixture(ctx)
  const r = c.all[0]
  c.open(r)
  await tick()
  const counts = { route: 0, workspace: 0, transcript: 0, form: 0, queue: 0, preferences: 0 }
  for (const key of Object.keys(counts) as (keyof typeof counts)[]) {
    ctx.after(store.subscribe((s) => s[key], () => counts[key]++))
  }
  let edits = 0, ready = 0
  ctx.after(store.subscribe((s) => s.draft.text, () => edits++))
  ctx.after(store.subscribe((s) => s.draft.hasText, () => ready++))
  for (let i = 1; i <= 100; i++) actions.setDraft(r, '字'.repeat(i))
  assert.equal(edits, 100)
  assert.equal(ready, 1)
  assert.equal(store.getState().draft.text, r.draft)
  assert.deepEqual(counts, { route: 0, workspace: 0, transcript: 0, form: 0, queue: 0, preferences: 0 })
  assert.equal(c.fillDraft(r, 'from history'), true)
  assert.equal(store.getState().draft.held, true)
  actions.setDraft(r, '/Mo')
  assert.equal(store.getState().draft.slash, '/mo')
  assert.equal(store.getState().draft.held, false)
  actions.setDraft(r, '/model X')
  assert.equal(store.getState().draft.slash, '/model')
  actions.setDraft(r, '')
  assert.equal(ready, 2)
})

test('stream, permission, disconnect, reconnect, device change and back reach their subscribers', async (ctx) => {
  const { c, setup, store, actions } = await fixture(ctx)
  const r = c.all[0]
  c.open(r)
  await tick()
  const initial = store.getState()
  assert.equal(initial.route.active, r)
  assert.equal(initial.transcript?.policy?.mode, 'on-request')
  setup.reply = delta('running', 'live text')
  await c.read(r)
  assert.equal(store.getState().transcript?.live, 'live text')
  assert.equal(store.getState().transcript?.phase, 'running')
  assert.equal(store.getState().route, initial.route)
  setup.policy = 'full-access'
  await c.permissions.read(r)
  assert.equal(store.getState().transcript?.policy?.mode, 'full-access')
  c.setForeground(false)
  assert.equal(store.getState().route.status, 'offline')
  assert.equal(store.getState().transcript?.phase, 'unknown')
  assert.equal(store.getState().transcript?.policy, undefined)
  actions.setDraft(r, 'offline draft')
  c.setForeground(true)
  await tick()
  assert.equal(store.getState().route.status, 'online')
  assert.equal(store.getState().transcript?.phase, 'running')
  assert.equal(store.getState().draft.text, 'offline draft')
  c.open(c.all[1])
  await tick()
  assert.equal(store.getState().draft.text, '')
  actions.setDraft(r, 'stale event')
  assert.equal(r.draft, 'offline draft')
  assert.equal(store.getState().draft.text, '')
  await c.select(c.desktops[1])
  const onB = c.all[0]
  c.open(onB)
  await tick()
  assert.notEqual(onB, r)
  assert.equal(store.getState().transcript?.host, 'B')
  assert.equal(store.getState().draft.text, '')
  c.back()
  assert.equal(store.getState().route.active, undefined)
  assert.equal(store.getState().transcript, undefined)
  assert.equal(store.getState().queue, undefined)
})

test('queued edits publish immutable snapshots, and stale item identities cannot replace another row', async (ctx) => {
  const { c, setup, store, actions } = await fixture(ctx)
  const r = c.all[0]
  setup.reply = delta('running')
  c.open(r)
  await tick()
  actions.setDraft(r, 'first')
  c.enqueue(r)
  const one = store.getState().queue!
  actions.setDraft(r, 'second')
  c.enqueue(r)
  assert.equal(one.items.length, 1)
  const first = one.items[0]
  assert.ok(actions.pauseForEdit(r, first))
  assert.equal(store.getState().queue?.paused, true)
  assert.ok(actions.editQueued(r, first, '  edited  '))
  assert.equal(first.text, 'first')
  assert.deepEqual(store.getState().queue?.items.map((i) => i.text), ['edited', 'second'])
  assert.equal(actions.editQueued(r, first, 'obsolete'), false)
  actions.removeQueued(r, first)
  assert.equal(r.queue.length, 2)
  actions.removeQueued(r, r.queue[0])
  assert.equal(store.getState().transcript?.queueLength, 1)
  assert.equal(store.getState().queue?.items[0].text, 'second')
})

test('a new form input changes only the form slice and is dropped when the desktop answers', async (ctx) => {
  const { c, setup, store, actions } = await fixture(ctx)
  const r = c.all[0]
  setup.reply = frame('question.request', {
    question_id: 'q', call_id: 'call', turn_id: 't', instance_id: 'i',
    questions: ['a', 'b'].map((id) => ({
      id, question: 'Why?', allow_custom: true, options: [], multiple: false,
    })),
  })
  c.open(r)
  await tick()
  const form = r.question!
  const before = store.getState()
  actions.moveQuestion(r, form, 0, 1)
  assert.equal(store.getState().form?.index, 0)
  actions.answerItem(r, form, 0, { id: 'a', selected: [], custom: 'new' })
  assert.equal(before.form?.answers[0].custom, '')
  assert.equal(store.getState().form?.answers[0].custom, 'new')
  assert.equal(store.getState().transcript, before.transcript)
  assert.equal(store.getState().workspace, before.workspace)
  assert.equal(store.getState().draft, before.draft)
  actions.moveQuestion(r, form, 0, 1)
  assert.equal(store.getState().form?.index, 1)
  setup.reply = delta('completed', 'done', 't')
  await c.read(r)
  assert.equal(store.getState().form, undefined)
  actions.answerItem(r, form, 1, { id: 'b', selected: [], custom: 'stale' })
  assert.equal(store.getState().form, undefined)
})

test('unread state and mark-all scale linearly and refresh their per-catalog index', async (ctx) => {
  let idsRead = 0
  const n = 3000
  const rows = Array.from({ length: n }, (_, index) => ({
    get id() { idsRead++; return 's' + index },
    title: 'Chat', project: 'code', steps: 1, activity: 'idle' as const,
  }))
  const { c, setup } = await fixture(ctx, rows)
  assert.ok(idsRead < n * 12, 'catalog must index duplicate checks')
  idsRead = 0
  assert.equal(c.unreadKnown, true)
  assert.equal(c.all.filter((r) => c.unread(r)).length, 0)
  c.markRead()
  assert.ok(idsRead < n * 4, 'per-row lookups must not scan the list')
  setup.rows = rows.map((row, i) => ({ ...row, steps: i % 2 ? 1 : 2 }))
  await c.refresh()
  assert.equal(c.all.filter((r) => c.unread(r)).length, n / 2)
  c.markRead()
  assert.equal(c.all.filter((r) => c.unread(r)).length, 0)
})

test('a confirmed creation invalidates the session list and route even when it reuses a room object', async (ctx) => {
  const { c, store, actions } = await fixture(ctx)
  const original = c.all
  c.newRoom(c.groups[0], c.groups[0].projects[0])
  const blank = c.active!
  const key = store.getState().route.roomKey
  actions.setDraft(blank, 'Hello')
  await c.send(blank)
  assert.equal(c.active, blank)
  assert.notEqual(key, store.getState().route.roomKey)
  assert.equal(store.getState().draft.text, '')
  assert.notEqual(c.all, original)
  assert.equal(c.all.length, 3)
  assert.equal(c.thread(blank)?.id, 'new')
})
