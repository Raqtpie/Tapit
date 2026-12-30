import { test, type TestContext } from 'node:test'
import assert from 'node:assert/strict'
import { Client, type Project, type Thread } from '../src/data/client.ts'
import { confirmedTitle, GENERAL, generalRoom, newChatProject, projectRows } from '../src/data/projects.ts'

// The daemon sends a public title in the creation acknowledgement.
function hostTitle(text: string) {
  const points = Array.from(text.trim().replace(/\s+/gu, ' '))
  return points.slice(0,22).join('') + (points.length > 22 ? '…' : '')
}

async function setup(t: TestContext, general = true, name = 'codex') {
  const requests: any[] = []
  const devices = ['one', 'two'].map((device) => ({ name: device, device, pin: '', relay: '' }))
  const generalTarget = { id: GENERAL, name: 'General', can_create: true }
  const projects: Project[] = [
    { id: 'b', name: 'B', can_create: true },
    { id: 'a', name: 'A', can_create: true },
    { id: 'locked', name: 'Locked', can_create: false },
  ]
  if (general) projects.splice(1, 0, generalTarget)
  const sessions: Thread[] = [
    { id: 'old', project: 'b', title: 'Original' },
    { id: 'legacy', project: '', title: 'Legacy' },
  ]
  const agent = {
    name,
    available: true,
    capabilities: ['session.start', 'session.list', 'session.history', 'session.read', 'message.send'],
  }
  const hooks: { start?: (p: string) => Promise<any>; list?: Promise<void> } = {}
  let counter = 0
  const c = new Client({
    async call(cmd: any) {
      if (cmd.op === 'list') return { devices }
      if (cmd.op === 'open') return { handle: cmd.device, snapshot: { agents: [agent] } }
      if (cmd.op === 'close') return {}
      requests.push(cmd)
      if (cmd.op === 'metadata') return {}
      const b = cmd.body
      switch (cmd.type) {
        case 'device.hello':
          return { type: 'device.snapshot', body: { agents: [agent] } }
        case 'session.list': {
          const list = {
            type: 'session.snapshot',
            body: {
              agent: name,
              projects: projects.map((p) => ({ ...p })),
              sessions: sessions.map((s) => ({ ...s })),
            },
          }
          if (hooks.list) await hooks.list
          return list
        }
        case 'session.start': {
          if (hooks.start) return hooks.start(b.project)
          const newRow = { id: 'new-' + ++counter, project: b.project, title: hostTitle(b.text) }
          sessions.unshift(newRow)
          return { type: 'session.snapshot', body: { agent: name, sessions: [newRow] } }
        }
        case 'session.history':
          return { type: 'session.page', body: { session_id: b.session_id, entries: [] } }
        case 'session.read':
          return {
            type: 'message.delta',
            body: {
              session_id: b.session_id,
              turn_id: 't1',
              text: '',
              step: 1,
              offset: 0,
              final: true,
              state: 'completed',
            },
          }
        default:
          throw Error('unexpected')
      }
    },
  })
  t.after(() => c.dispose())
  await c.start()
  const open = (project: string) => {
    const g = c.groups[0]
    const target = g.projects.find((p) => p.id === project)!
    c.newRoom(g, target)
    return c.active!
  }
  const starts = () => requests.filter((q) => q.type === 'session.start')
  return { c, open, requests, starts, projects, sessions, hooks, devices, agent }
}
test('the general group is first with or without authorization and never defaults to the first directory', async (t) => {
  const { c, projects, starts } = await setup(t, false)
  const g = c.groups[0]
  const rows = projectRows(c, g)
  assert.deepEqual(
    rows.map((item) => item.id),
    [GENERAL, 'b', 'a', 'locked'],
  )
  assert.equal(rows[0].rooms.length, 1)
  assert.equal(rows[0].name, '普通对话')
  assert.equal(c.project(rows[0].rooms[0]), undefined)
  c.newRoom(g, { id: GENERAL, name: 'forged', can_create: true })
  c.newRoom(g, { id: 'locked', name: 'forged', can_create: true })
  assert.equal(c.active, undefined)
  projects.push({ id: '', name: 'legacy', can_create: true })
  await c.refresh()
  const current = c.groups[0]
  assert.equal(c.canCreate(current, current.projects.at(-1)!), false)
  assert.equal(starts().length, 0)
})
test('blank drafts are disposable across back, project, agent view and device changes, existing drafts survive', async (t) => {
  const { c, open, starts, devices } = await setup(t)
  const existing = c.all[0]
  existing.draft = 'Keep me'
  c.open(existing)
  const blank = open('a')
  blank.draft = 'discard on switch'
  assert.equal(c.recent.length, 1)
  assert.equal(c.recent[0], existing)
  assert.equal(c.all.length, 2)
  const other = open('b')
  assert.equal(blank.draft, '')
  other.draft = 'discard on back'
  c.back()
  assert.equal(other.draft, '')
  assert.equal(open('a').draft, '')
  const host = open(GENERAL)
  host.draft = 'discard on device change'
  await c.select(devices[1])
  assert.equal(host.draft, '')
  await c.select(devices[0])
  assert.equal(open(GENERAL).draft, '')
  assert.equal(existing.draft, 'Keep me')
  assert.equal(starts().length, 0)
})
test('first send confirms a general chat once, receives a Unicode title from the host and accepts a later host rename', async (t) => {
  const { c, open, starts, requests, sessions } = await setup(t)
  const draft = open(GENERAL)
  assert.equal(c.all.length, 2)
  assert.equal(c.recent.length, 0)
  assert.equal(c.projectName(draft), '普通对话')
  const text = '本地测试' + '😊'.repeat(21) + '不要截断代理对'
  draft.draft = text
  const title = Array.from(text).slice(0, 22).join('') + '…'
  assert.equal(open(GENERAL), draft)
  await Promise.all([c.send(draft), c.send(draft)])
  assert.ok(!Object.hasOwn(starts()[0], 'agent'))
  assert.deepEqual(
    starts().map((x) => x.body),
    [{ agent: 'codex', project: GENERAL, text }],
  )
  assert.equal(c.active?.id, 'new-1')
  assert.equal(c.active?.title, title)
  assert.equal(Array.from(c.active!.title).length, 23)
  assert.equal(c.all.length, 3)
  assert.equal(c.recent[0], c.active)
  assert.equal(projectRows(c, c.groups[0])[0].rooms.length, 2)
  const metadata = requests.filter((q) => q.op === 'metadata')
  assert.ok(metadata.length)
  assert.ok(!JSON.stringify(metadata).includes('本地测试'))
  assert.ok(!JSON.stringify(metadata).includes('title'))
  sessions[0].title = 'Host renamed'
  await c.refresh()
  assert.equal(c.active?.title, 'Host renamed')
  assert.equal(c.recent[0]?.title, 'Host renamed')
  assert.equal(c.all.length, 3)
})
test('a revoked target, stale row or offline client cannot start a session', async (t) => {
  const { c, open, projects, starts } = await setup(t)
  const old = c.groups[0]
  const draft = open('a')
  draft.draft = 'not sent'
  projects.find((p) => p.id === 'a')!.can_create = false
  await c.refresh()
  assert.equal(c.active, undefined)
  assert.equal(draft.draft, '')
  await c.send(draft)
  c.newRoom(old, old.projects[0])
  assert.equal(c.active, undefined)
  c.setForeground(false)
  c.newRoom(c.groups[0], c.groups[0].projects[0])
  assert.equal(c.active, undefined)
  assert.equal(starts().length, 0)
})
test('failure, mismatched project, existing ID and ambiguous acknowledgement cannot turn into a successful chat', async (t) => {
  for (const reply of [
    { type: 'session.result', body: { accepted: false, code: 'creation_not_confirmed' } },
    { type: 'session.result', body: { accepted: true, code: 'submitted' } },
    { type: 'session.snapshot', body: { agent: 'codex', sessions: [{ id: 'new', project: 'b' }] } },
    { type: 'session.snapshot', body: { agent: 'codex', sessions: [{ id: 'old', project: 'a' }] } },
    { type: 'session.snapshot', body: { agent: 'cc', sessions: [{ id: 'new', project: 'a' }] } },
  ]) {
    const { c, open, hooks, starts } = await setup(t)
    hooks.start = async () => reply
    const draft = open('a')
    draft.draft = 'retain until explicit exit'
    await c.send(draft)
    await c.send(draft)
    await c.connect()
    assert.ok(draft.uncertain)
    assert.equal(c.canPost(draft), false)
    assert.equal(c.all.length, 2)
    assert.equal(c.recent.length, 0)
    assert.equal(starts().length, 1)
  }
})
test('an older list response cannot roll back a newly accepted chat', async (t) => {
  const { c, open, hooks } = await setup(t)
  const draft = open('a')
  const gate = Promise.withResolvers<void>()
  hooks.list = gate.promise
  const refresh = c.refresh()
  await new Promise(setImmediate)
  draft.draft = 'new chat'
  await c.send(draft)
  gate.resolve()
  await refresh
  assert.equal(c.active?.id, 'new-1')
  assert.equal(c.all.length, 3)
  assert.equal(c.recent[0], c.active)
})
test('late create replies cannot steal focus or cross to another computer', async (t) => {
  for (const switchDevice of [false, true]) {
    const { c, open, hooks, devices, starts } = await setup(t)
    const gate = Promise.withResolvers<void>()
    hooks.start = async (project) => {
      await gate.promise
      return { type: 'session.snapshot', body: { agent: 'codex', sessions: [{ id: 'late', project }] } }
    }
    const draft = open('a')
    draft.draft = 'confirm once'
    const pending = c.send(draft)
    if (switchDevice) await c.select(devices[1])
    const other = open('b')
    other.draft = 'still mine'
    gate.resolve()
    await pending
    assert.equal(c.active, other)
    assert.equal(c.active.draft, 'still mine')
    assert.equal(starts().length, 1)
    assert.equal(c.all.filter((r) => r.id === 'late').length, switchDevice ? 0 : 1)
  }
})

test('display titles are supplied by the host without local shortening', () => {
  const title = '桌面端的标题 ' + '😀'.repeat(23)
  assert.equal(confirmedTitle({title, project:'test', id:'row'}), title)
})
test('only the sidebar shows the open ephemeral row, with counts and recent unchanged until acceptance', async (t) => {
  for (const id of [GENERAL, 'a']) {
    const { c, open, requests } = await setup(t)
    const g = c.groups[0]
    const group = (drawer: boolean, only = false) =>
      projectRows(c, g, only, drawer).find((row) => row.id === id)
    const previous = group(false)!.rooms.length
    c.toggleGroup('drawer', 'codex', id)
    const blank = open(id)
    blank.draft = 'do not persist a draft'
    assert.equal(blank.title, '新对话')
    assert.equal(c.expanded('drawer', 'codex', id), true)
    assert.equal(group(true)?.rooms[0], blank)
    assert.equal(group(false)?.rooms.length, previous)
    assert.equal(group(true, true), undefined)
    assert.equal(c.all.length, 2)
    assert.deepEqual(c.recent, [])
    c.back()
    assert.equal(group(true)?.rooms.length, previous)
    assert.equal(
      requests.some((q) => q.type === 'session.start' || q.op === 'metadata'),
      false,
    )
  }
})
test('confirmed chats reveal their project, survive placeholder titles and later adopt a real rename', async (t) => {
  const { c, open, sessions, requests } = await setup(t)
  c.toggleGroup('agent', 'codex')
  const blank = open(GENERAL)
  assert.equal(c.expanded('sessions', 'codex', GENERAL), false)
  blank.draft = ' First   message\n with     spaces '
  await c.send(blank)
  assert.equal(c.expanded('agent', 'codex'), true)
  assert.equal(c.expanded('sessions', 'codex', GENERAL), true)
  assert.equal(c.expanded('sessions', 'codex', 'a'), false)
  for (const title of ['未命名会话', 'Untitled', '新对话', '  ']) {
    sessions[0].title = title
    await c.refresh()
    assert.equal(c.active?.title, 'First message with spa…')
    assert.equal(c.recent[0].title, c.active?.title)
  }
  sessions[0].title = 'Updated on desktop'
  await c.refresh()
  assert.equal(c.recent[0].title, 'Updated on desktop')
  sessions[0].title = 'Untitled'
  await c.refresh()
  assert.equal(c.recent[0].title, 'Untitled')
  assert.ok(!JSON.stringify(requests.filter((q) => q.op === 'metadata')).includes('First'))
})

test('redacted create acknowledgements never publish first-message text as a title, even for a single render', async (t) => {
  for (const [agent, title] of [
    ['codex', 'Codex · a1b2c3'],
    ['cc', 'Claude Code · 672903'],
    ['agy', 'Tapit 新会话'],
  ]) {
    for (const created of [true, undefined]) {
      const { c, open, hooks, sessions, requests } = await setup(t, true, agent)
      const id = 'fresh'
      hooks.start = async (project) => {
        const row = { id, project, title, ...(created ? { created } : {}) }
        sessions.unshift(row)
        return { type: 'session.snapshot', body: { agent, sessions: [row] } }
      }
      const r = open('a')
      r.draft = 'PRIVATE-FIRST-LINE 我只该出现在正文'
      const frames: string[] = []
      const unsubscribe = c.subscribe(() => {
        if (c.active?.id === id) frames.push(c.active.title)
        for (const row of [...c.recent, ...c.all, ...c.groups[0].sessions])
          if (row.id === id) frames.push(row.title)
      })
      await c.send(r)
      unsubscribe()
      assert.ok(frames.length)
      assert.deepEqual([...new Set(frames)], [title])
      assert.equal(c.recent[0].title, title)
      assert.equal(c.groups[0].sessions[0].title, title)
      assert.equal(r.outgoing, 'PRIVATE-FIRST-LINE 我只该出现在正文')
      sessions[0].title = '未命名会话'
      await c.refresh()
      assert.equal(c.recent[0].title, title)
      sessions[0].title = 'Changed on desktop'
      await c.refresh()
      assert.equal(c.recent[0].title, 'Changed on desktop')
      const meta = JSON.stringify(requests.filter((q) => q.op === 'metadata'))
      assert.ok(!meta.includes('PRIVATE-FIRST-LINE') && !meta.includes(title))
    }
  }
})
test('a missing host title stays neutral', () => {
  assert.equal(confirmedTitle({ id:'one', project:'a', title: '  ' }), '新对话')
})

test('host display titles remain authoritative across languages, including empty or placeholder replies', () => {
  const body = 'PRIVATE-FIRST-LINE'
  for (const title of ['Tapit New Session', '新会话', 'Untitled', 'Nouvelle conversation', '']) {
    const row = { id: 's', project: 'a', title }
    const display = confirmedTitle(row)
    assert.ok(display.length && !display.includes(body))
    if (title) assert.equal(display, title)
  }
})

test('Claude scratch sessions share General in both lists while keeping their real bindings', async t => {
  const { c, projects, sessions, agent, starts } = await setup(t, true, 'cc')
  agent.capabilities.push('session.origins')
  const name = 'scratch-2026-12-29-225479'
  projects.push({ id: 'named', name, can_create: true })
  for (const id of ['first', 'second', 'empty']) {
    projects.push({ id, name, origin: 'scratch', can_create: false })
    if (id !== 'empty') sessions.push({ id: 'chat-' + id, project: id, title: 'Chat' })
  }
  await c.refresh()
  const group = c.groups[0]
  for (const drawer of [false, true]) {
    const rows = projectRows(c, group, false, drawer)
    assert.deepEqual(rows.map(p => p.id), [GENERAL, 'b', 'a', 'locked', 'named'])
    assert.deepEqual(rows[0].rooms.map(r => r.id), ['legacy', 'chat-first', 'chat-second'])
    assert.equal(rows.at(-1)?.name, name)
  }
  const chat = projectRows(c, group)[0].rooms[1]
  assert.equal(chat.project, 'first')
  assert.equal(c.project(chat)?.id, 'first')
  assert.equal(c.projectName(chat), '普通对话')
  assert.equal(generalRoom(c, chat), true)
  assert.ok(c.capability(chat, 'message.send'))
  chat.phase = 'running'
  const active = projectRows(c, group, true)
  assert.equal(active.length, 1)
  assert.equal(active[0].id, GENERAL)
  assert.deepEqual(active[0].rooms, [chat])
  const target = newChatProject(c, chat)
  assert.ok(target && target.id === GENERAL)
  c.newRoom(group, target)
  assert.equal(c.active?.project, GENERAL)
  assert.equal(starts().length, 0)
})

test('a scratch origin grants no draft target and only affects Claude Desktop', async t => {
  for (const name of ['cc', 'codex']) {
    const { c, projects, sessions } = await setup(t, false, name)
    projects.push({ id: 'standalone', name: 'scratch', origin: 'scratch', can_create: true })
    sessions.push({ id: 'scratch-chat', project: 'standalone', title: 'Independent' })
    await c.refresh()
    const g = c.groups[0]
    const r = c.all.find(r => r.id === 'scratch-chat')!
    assert.equal(c.projectName(r), name === 'cc' ? '普通对话' : 'scratch')
    assert.equal(c.canCreate(g, c.project(r)!), name !== 'cc')
    assert.equal(newChatProject(c, r)?.id, name === 'cc' ? undefined : 'standalone')
    assert.equal(projectRows(c, g).some(p => p.id === 'standalone'), name !== 'cc')
  }
})
