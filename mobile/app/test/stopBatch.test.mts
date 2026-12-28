import test from 'node:test'
import assert from 'node:assert/strict'
import { Client } from '../src/data/client.ts'

const hosts = ['a', 'b'].map(device => ({ device, name: device, relay: 'localhost', pin: device }))
async function fixture(extras: string[] = ['session.stop.preview']) {
  const requests: any[] = []
  const agents = [{
    name: 'cc', available: true,
    capabilities: ['session.list', 'session.read', 'session.activity', 'session.stop', ...extras],
  }]
  const turns = new Map([['first', 't1'], ['second', 't2']])
  const answers = new Map<string, string>()
  const c = new Client({
    async call(x: any) {
      if (x.op === 'list') return { devices: hosts }
      if (x.op === 'open') return { handle: x.device, snapshot: { agents } }
      if (x.op !== 'request') return {}
      const { type, body } = x
      const session_id = body.session_id
      requests.push(x)
      if (type === 'session.list') return { type: 'session.snapshot', body: {
        agent: 'cc', projects: [{ id: 'work', name: 'work' }],
        summary: { as_of_ms: Date.now(), running: 2, pending: 1, incomplete: false, unknown: 0 },
        sessions: ['first', 'second', 'pending'].map(id => ({
          id, project: 'work', title: id, activity: id === 'pending' ? 'pending' : 'running',
        })),
      } }
      if (type === 'session.stop.preview' && turns.has(session_id))
        return { type: 'session.stop.target', body: { session_id, turn_id: turns.get(session_id) } }
      if (type === 'session.stop') {
        const code = turns.get(session_id) === body.turn_id
          ? answers.get(session_id) ?? 'submitted' : 'stop_unavailable'
        if (code === 'offline') throw Error('offline')
        return { type: 'session.result', body: { accepted: code === 'submitted', code } }
      }
      return { type: 'session.result', body: { accepted: false, code: 'stop_unavailable' } }
    },
  })
  await c.start()
  return { c, turns, answers, calls: (type: string) => requests.filter(x => x.type === type) }
}

test('running list checks two unopened rooms, skips pending, pins turns and sends once', async t => {
  const { c, calls } = await fixture()
  t.after(() => c.dispose())
  const batch = await c.prepareStops([...c.all, c.all[0]])
  assert.equal(c.active, undefined)
  assert.equal(batch.count, 2)
  assert.equal(batch.unavailable, 1)
  assert.equal(calls('session.stop.preview').length, 2)
  assert.equal(calls('session.stop').length, 0)
  assert.equal(calls('session.history').length, 0)
  const [result, duplicate] = await Promise.all([batch.confirm(), batch.confirm()])
  assert.deepEqual(result, { submitted: 2, skipped: 1, unknown: 0 })
  assert.equal(duplicate.submitted, 0)
  assert.deepEqual(calls('session.stop').map(x => [x.agent, x.body]), [
    ['cc', { session_id: 'first', turn_id: 't1', from_list: true }],
    ['cc', { session_id: 'second', turn_id: 't2', from_list: true }],
  ])
})

test('turn replacement, ambiguous reply and disconnect never cause retries', async t => {
  for (const code of ['not_available', 'offline']) {
    const { c, answers, turns, calls } = await fixture()
    t.after(() => c.dispose())
    const batch = await c.prepareStops(c.all)
    turns.set('first', 'new')
    answers.set('second', code)
    assert.deepEqual(await batch.confirm(), { submitted: 0, skipped: 2, unknown: 1 })
    assert.equal(calls('session.stop').length, 2)
    assert.equal(calls('session.stop')[0].body.turn_id, 't1')
    await batch.confirm()
    assert.equal(calls('session.stop').length, 2)
  }
})

test('switching between computers with identical IDs invalidates a prepared stop', async t => {
  const { c, calls } = await fixture()
  t.after(() => c.dispose())
  const rows = c.all
  const batch = await c.prepareStops(rows)
  await c.select(c.desktops[1])
  assert.equal(batch.current(), false)
  assert.equal((await batch.confirm()).submitted, 0)
  assert.equal((await c.prepareStops(rows)).count, 0)
  assert.equal(calls('session.stop').length, 0)
})

test('missing preview capability suppresses previews and missing targets are not stopped', async t => {
  const old = await fixture([])
  t.after(() => old.c.dispose())
  assert.equal((await old.c.prepareStops(old.c.all)).count, 0)
  assert.deepEqual(old.calls('session.stop.preview'), [])
  const { c, calls, turns } = await fixture(['session.stop.preview'])
  t.after(() => c.dispose())
  turns.delete('first')
  const batch = await c.prepareStops(c.all)
  assert.equal(batch.count, 1)
  c.all[1].phase = 'pending'
  assert.equal((await batch.confirm()).submitted, 0)
  assert.equal(calls('session.stop').length, 0)
  assert.equal(calls('session.stop.preview')[0].agent, 'cc')
})

test('related stop is separately granted and limited to a current live CC or AGY turn', async t => {
  for (const allow of [true, false]) {
    const { c, calls } = await fixture(allow ? ['session.stop.all'] : [])
    t.after(() => c.dispose())
    const r = c.all[0]
    r.turn = 't1'
    c.active = r
    assert.equal(c.canStopRelated(r), allow)
    r.phase = 'completed'
    assert.equal(c.canStopRelated(r), false)
    assert.equal(calls('session.stop').length, 0)
  }
})
