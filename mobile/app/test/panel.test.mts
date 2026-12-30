import assert from 'node:assert/strict'
import { test, type TestContext } from 'node:test'
import { setImmediate as flush } from 'node:timers/promises'
import { Client, type Json } from '../src/data/client.ts'
import { parsePanel, type PanelItem, type PanelKind } from '../src/data/panel.ts'
import { GENERAL } from '../src/data/projects.ts'
import { setLanguage } from '../src/i18n.ts'
import {
  chatAccessLabel, deliveries, filterItems, groupTitle, panelGroups, panelSections, sections, statusCounts, statusName,
} from '../src/ui/panelPresentation.ts'

test('an openable Codex side chat can become writable only after activation', () => {
  const side: PanelItem = { id: 's', title: 'Side', kind: 'side', can_open: true }
  assert.equal(chatAccessLabel('codex', side), undefined)
  assert.equal(chatAccessLabel('codex', { ...side, can_open: false }), 'timeline.brief')
  assert.equal(chatAccessLabel('codex', { ...side, kind: 'parent' }), 'panel.readOnly')
  assert.equal(chatAccessLabel('cc', side), 'panel.readOnly')
  assert.equal(chatAccessLabel('cc', { ...side, can_send: true }), undefined)
})

const source = { id: 'root', project: 'p' }
const body = { session_id: 'root', project: 'p' }
const item: PanelItem = {
  kind: 'side', id: 'opaque', title: 'Notes', session_id: 'side-12', project: 'q', can_open: true, can_send: true,
}
const reply = (items: unknown[], fields = {}) => ({ type: 'session.panel', body: { ...body, items, ...fields } })
const unavailable = { type: 'session.result', body: { accepted: false, code: 'not_available' } }

async function rig(ctx: TestContext, features = ['agent.route', 'session.panel'], project = 'p') {
  ctx.mock.timers.enable({ apis: ['setInterval', 'setTimeout'] })
  const agent = { name: 'cc', available: true, capabilities: ['session.list', 'session.history', 'session.read', ...features] }
  const calls: Json[] = []
  const saved: Json[] = []
  const next: { value: Json | Promise<Json> } = { value: reply([item]) }
  const c = new Client({
    async call(req: any) {
      if (req.op === 'list') return { devices: ['A', 'B'].map(device => ({ device, name: device, pin: '1', relay: '' })) }
      if (req.op === 'open') return { handle: req.device, snapshot: { agents: [agent] } }
      if (req.op === 'metadata') saved.push(req)
      if (req.op !== 'request') return {}
      const { session_id } = req.body
      if (req.type === 'session.list') return { type: 'session.snapshot', body: {
        agent: agent.name, sessions: ['root', 'other'].map(id => ({ id, title: id, project })),
      } }
      if (req.type === 'session.history') return { type: 'session.page', body: { session_id, entries: [] } }
      if (req.type === 'session.read') return { type: 'message.delta', body: {
        session_id, state: 'completed', turn_id: 'turn', step: 1, offset: 0, text: '', final: true, reset: true,
      } }
      if (req.type === 'session.panel.read') {
        calls.push(req)
        return next.value
      }
      return unavailable
    },
  })
  ctx.after(() => c.dispose())
  await c.start()
  const [r, other] = c.all
  c.open(r)
  await flush()
  return { c, r, other, calls, saved, next }
}

test('the panel is on demand, routed on the frame and scoped to the visible room', async ctx => {
  const { c, r, other, calls, saved, next } = await rig(ctx, undefined, '')
  await c.panel.read(other)
  assert.deepEqual(calls, [])
  const transcript = c.store.getState().transcript
  next.value = reply([{ ...item, private: 'not for display' }], { project: GENERAL, incomplete: true })
  const states: unknown[] = []
  const unsubscribe = c.subscribe(() => states.push(c.panel.snapshot(r)?.status))
  await c.panel.read(r)
  unsubscribe()
  assert.deepEqual(states, ['loading', 'ready'])
  assert.deepEqual(calls, [{
    type: 'session.panel.read', op: 'request', handle: 'A', agent: 'cc', body: { session_id: r.id, project: GENERAL },
  }])
  const panel = c.panel.snapshot(r)?.panel
  assert.deepEqual(panel, { session_id: r.id, project: GENERAL, incomplete: true, items: [item] })
  assert.equal(c.store.getState().transcript, transcript)
  assert.doesNotMatch(JSON.stringify(saved), /Notes|side-12|opaque/)
  assert.equal(c.panel.allows(r, item), false)
  assert.equal(c.panel.allows(r, panel!.items[0]), true)
  assert.equal(c.panel.allows(other, panel!.items[0]), false)
  c.panel.clear(r)
  assert.equal(c.panel.allows(r, panel!.items[0]), false)
})

for (const features of [[], ['session.panel'], ['agent.route']]) {
  test('no unsupported panel request with capabilities ' + features.join(', '), async ctx => {
    const { c, r, calls } = await rig(ctx, features)
    assert.equal(c.panel.available(r), false)
    await c.panel.read(r)
    assert.deepEqual(calls, [])
  })
}

test('revocation, explicit refresh failure and malformed replies remove old destinations', async ctx => {
  const { c, r, calls, next } = await rig(ctx)
  await c.panel.read(r)
  const row = c.panel.snapshot(r)!.panel!.items[0]
  for (const invalid of [unavailable, reply([item], { project: 'other' }), reply([item], { session_id: 'other' }),
    reply([{ ...item, can_send: 1 }])]) {
    next.value = invalid
    const loading = c.panel.read(r)
    assert.equal(c.panel.allows(r, row), false)
    if (invalid === unavailable) assert.equal(c.panel.snapshot(r)?.panel?.items[0], row)
    await loading
    assert.deepEqual(c.panel.snapshot(r), { status: 'error' })
  }
  const count = calls.length
  c.groups[0].capabilities = c.groups[0].capabilities.filter(x => x !== 'agent.route')
  c.emit()
  await c.panel.read(r)
  assert.equal(c.panel.snapshot(r), undefined)
  assert.equal(calls.length, count)
})

test('one read in flight per visit, and closing then reopening discards a late first reply', async ctx => {
  const { c, r, next, calls } = await rig(ctx)
  const stale = Promise.withResolvers<Json>()
  next.value = stale.promise
  const initial = c.panel.read(r)
  await c.panel.read(r)
  assert.equal(calls.length, 1)
  c.panel.clear(r)
  next.value = reply([])
  await c.panel.read(r)
  const fresh = c.panel.snapshot(r)
  assert.equal(fresh?.status, 'ready')
  stale.resolve(reply([item]))
  await initial
  assert.equal(c.panel.snapshot(r), fresh)
  assert.deepEqual(fresh?.panel?.items, [])
})

for (const change of ['room', 'turn', 'version', 'device', 'project', 'background', 'capability']) {
  test('drop delayed panel data after a change of ' + change, async ctx => {
    const { c, r, other, next } = await rig(ctx)
    const stale = Promise.withResolvers<Json>()
    next.value = stale.promise
    const read = c.panel.read(r)
    if (change === 'room') c.open(other)
    if (change === 'device') await c.select(c.desktops[1])
    if (change === 'version') r.version++
    if (change === 'turn') r.turn = 'new-turn'
    if (change === 'project') r.project = 'q'
    if (change === 'background') c.setForeground(false)
    if (change === 'capability') c.groups[0].capabilities = []
    c.emit()
    stale.resolve(reply([item]))
    await read
    assert.equal(c.panel.snapshot(r), undefined)
    assert.equal(c.panel.snapshot(other), undefined)
  })
}

test('reject invalid identities, malformed fields, oversized UTF-8 and non-web targets', () => {
  const parse = (items: unknown) => parsePanel({ ...body, items }, source)
  const sourceRow = { id: 'opaque', kind: 'source', title: 'Website' }
  for (const invalid of [
    [item, item], null, {}, [null], new Array(257).fill(null).map((_, i) => ({ ...sourceRow, id: String(i) })),
    ...[
      { kind: 'unknown' }, { id: '' }, { id: 'x\u2066' }, { title: '字'.repeat(171) },
      { title: 'bad\n' }, { detail: 'x\u202ey' }, { detail: 'a'.repeat(1025) },
      { status: {} }, { status: 'x'.repeat(129) }, { branch: 'a\r\nb' },
      { project: '' }, { session_id: '' }, { session_id: 'root' }, { project: 'x'.repeat(257) },
      { can_send: 'true' }, { can_open: false }, { can_open: false, can_send: false },
      { kind: 'agent' }, { kind: 'worktree' }, { kind: 'pr' }, { kind: 'source' },
      { url: 'file:///tmp/private' }, { url: 'https://fake@host.example/' },
      { url: 'https://a.example/\\bad' }, { url: 'javascript:alert(1)' }, { url: 'https://a.example:99999/' },
    ].map(fields => [{ ...item, ...fields }]),
    [{ ...sourceRow, can_send: true }], [{ ...sourceRow, can_open: true }],
  ]) assert.equal(parse(invalid), undefined)
  assert.equal(parsePanel({ ...body, items: [], incomplete: 1 }, source), undefined)
  const allowed = { ...sourceRow, detail: 'Read\nfile', url: 'https://github.com/example/project/pull/12' }
  assert.deepEqual(parse([item, allowed])?.items, [item, allowed])
  assert.equal(parse([{ ...item, kind: 'agent', can_send: false }])?.items[0].can_open, true)
})

test('sections keep chats, agents, Git branches, PRs, tasks and references separate', () => {
  const kinds = Object.values(sections).flat()
  assert.equal(new Set(kinds).size, 15)
  const row = (kind: PanelKind): PanelItem => ({ kind, id: 'x', title: 'Same label' })
  const groups = panelGroups([
    ...kinds.map(row), { ...item, kind: 'fork', id: 'duplicate' }, item,
    { ...row('task'), id: 'plan-1', status: 'completed' },
    { ...row('task'), id: 'different', status: 'completed', detail: 'A separate task' },
  ], [{ text: 'Same label', state: 'completed' }])
  for (const kind of kinds) assert.equal(groups.get(kind)?.length, kind === 'side' || kind === 'task' ? 2 : 1)
  assert.equal(groups.get('side')?.[1], item)
  assert.deepEqual(groups.get('task')?.map(x => x.id), ['x', 'different'])
  assert.equal(groups.get('fork')?.[0].id, 'x')
  assert.notEqual(groupTitle('side', 'agy'), groupTitle('side', 'codex'))
})

test('large lists filter by localized status, visible titles, details, URLs and branches but never opaque IDs', ctx => {
  ctx.after(() => setLanguage('zh'))
  setLanguage('zh')
  const jobs: PanelItem[] = Array.from({ length: 75 }, (_, i) => ({
    kind: 'agent', id: 'internal' + i, title: 'Check ' + i, status: i < 2 ? 'running' : 'completed',
  }))
  assert.deepEqual(statusCounts(jobs), [['运行中', 2], ['已完成', 73]])
  assert.deepEqual(filterItems(jobs, ' check ', '运行中'), jobs.slice(0, 2))
  assert.equal(filterItems(jobs, 'internal').length, 0)
  setLanguage('en')
  assert.equal(statusName('detached'), 'Detached')
  assert.notEqual(statusName('merged-event'), statusName('merged'))
  assert.equal(filterItems(jobs, 'completed').length, 73)
  const trees: PanelItem[] = Array.from({ length: 82 }, (_, i) => ({
    kind: 'worktree', id: String(i), title: 'Repo', branch: 'feature/' + i, detail: 'Directory ' + i,
  }))
  assert.deepEqual(filterItems(trees, 'feature/81'), [trees[81]])
  assert.deepEqual(filterItems(trees, 'directory 56'), [trees[56]])
  assert.equal(filterItems([{ ...trees[0], kind: 'pr', url: 'https://github.com/x/y/pull/19' }], 'PULL/19').length, 1)
})

test('deliveries use only exact assistant output references in loaded history', () => {
  const file = (id: string) => ({ id, uri: 'tapit-output:///Panel%20demo.png' })
  const a = file('a'), b = file('b')
  assert.deepEqual(deliveries([
    { role: 'assistant', text: '', step: 1, files: [a, { id: 'regular', uri: '/tmp/other.png' }] },
    { role: 'user', text: '', step: 2, files: [file('upload')] },
    { role: 'assistant', text: '', step: 3, process: { kind: 'view' }, files: [file('view')] },
    { role: 'assistant', text: '', step: 4, process: { kind: 'answer' }, files: [b, a] },
  ]), [{ name: 'Panel demo.png', ref: b }, { name: 'Panel demo.png', ref: a }])
})

test('code is visible only for host items or file changes, with one read-only PR group', ctx => {
  ctx.after(() => setLanguage('zh'))
  const prs: PanelItem[] = [
    { kind: 'pr', id: 'a', title: '#42 One' },
    { kind: 'pr', id: 'b', title: '#43 Two' },
  ]
  const groups = panelGroups(prs)
  assert.deepEqual(panelSections(panelGroups([]), false), ['overview'])
  assert.deepEqual(panelSections(panelGroups([]), true), ['overview', 'code'])
  assert.deepEqual(panelSections(groups, false), ['overview', 'code'])
  assert.deepEqual(groups.get('pr'), prs)
  assert.deepEqual([...groups.keys()], ['pr'])
  for (const language of ['zh', 'en'] as const) {
    setLanguage(language)
    for (const host of ['cc', 'agy', 'codex'])
      assert.equal(groupTitle('pr', host), language === 'zh' ? 'PR' : 'Pull requests')
  }
})
