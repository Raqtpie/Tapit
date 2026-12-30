import assert from 'node:assert/strict'
import { test } from 'node:test'
import type { Entry } from '../src/data/session.ts'
import type { TurnStep } from '../src/data/telemetry.ts'
import { livePlacement, followsLive, turnSections, timelinePlacement, projectActivity, activityRows, timelineIdentity, viewFiles } from '../src/ui/turnActivity.ts'
import { replyFooters } from '../src/data/messageTime.ts'

const user: Entry = { step: 0, role: 'user', text: 'check' }
const note: Entry = { step: 1, role: 'assistant', text: 'checking', process: { kind: 'note', turn: 't' } }
const answer: Entry = { step: 7, role: 'assistant', text: 'done', process: { kind: 'answer', turn: 't' } }
test('a Codex live reply stays before a steer and appears exactly once after history catches up', () => {
  const play = { ...note, reply_key: 'a', text: 'Play APK', intermediate: true }
  const steer = { ...user, step: 3, text: 'check prediction' }
  const r = { agent: 'codex', history: [user, play, steer], live: play.text, liveKey: 'a', phase: 'running' as const }
  assert.equal(livePlacement(r).newText, false)
  assert.equal(livePlacement({ ...r, liveKey: undefined }).newText, false)
  assert.equal(livePlacement({ ...r, liveKey: 'b' }).newText, true)
  assert.equal(livePlacement({ ...r, live: 'Play APK explained' }).replace, play)
  assert.equal(livePlacement({ ...r, history: [user, play], live: 'Play APK explained' }).partial, true)
  const echo = { entry: steer, after: 2, anchor: { turn: 't', step: 1, key: 'a' } }
  const cursor = { ...r, turn: 't', step: 1 }
  assert.ok(followsLive(echo, cursor))
  assert.ok(!followsLive(echo, { ...cursor, liveKey: 'b', step: 2 }))
  assert.ok(!followsLive({ entry: steer, after: 2 }, cursor))
  assert.ok(!followsLive(echo, { ...cursor, turn: 'next' }))
})

function image(n: number, after = 's' + n): Entry {
  return { role: 'assistant', step: n, intermediate: true, text: '',
    process: { kind: 'view', turn: 't', after, viewed: 1,
      previews: [{ id: 'small' + n, uri: 'tapit-thumb:///preview-' + n + '.jpg' }] },
    files: [{ id: 'large' + n, uri: 'tapit-view:///view-' + n + '.png' }] }
}
function step(n: number, tool='command'): TurnStep {
  return { step_id: 's' + n, sequence: n + 1, type: 'tool', status: 'completed', session_id: 's', turn_id: 't', tool }
}

test('tool steps before the first process entry keep their identity as the turn fills in', () => {
  const roomKey = 'room', currentTurn = 't'
  const { tail } = projectActivity([user], 'running', true)
  const first = { ...step(1), status: 'running' as const }
  assert.deepEqual(tail, [])
  assert.equal(activityRows([first], tail).length, 1)
  const key = timelineIdentity({ roomKey, currentTurn, entries: tail }, undefined, first)
  assert.equal(key, JSON.stringify(['room', 't']))
  for (const entries of [undefined, [note], [image(1)]]) {
    assert.equal(timelineIdentity({ roomKey, currentTurn, entries }, undefined, first), key)
  }
  assert.notEqual(timelineIdentity({ roomKey, currentTurn: 'next', entries: [] }), key)
  assert.equal(timelineIdentity({ roomKey, entries: [] }, answer), key)
  assert.equal(timelineIdentity({ roomKey }, { ...answer, process: undefined }),
    JSON.stringify(['room', answer.step]))
})

test('a current timeline retains its turn snapshot when the same room advances', () => {
  const room = { key: 'room', turn: 'first' }
  const current = { roomKey: room.key, currentTurn: room.turn }
  const reply = { ...answer, process: undefined }
  room.turn = 'second'
  assert.equal(timelineIdentity(current, reply), JSON.stringify(['room', 'first']))
  assert.notEqual(timelineIdentity(current, reply), timelineIdentity({ roomKey: room.key, currentTurn: room.turn }, reply))
  assert.equal(timelineIdentity({ roomKey: room.key, currentTurn: '' }, reply), JSON.stringify(['room', '']))
})

test('only public process rows fold into the same final answer without changing pagination', () => {
  const raw = [user, note, image(3), image(5), answer]
  const {messages, groups} = projectActivity(raw, 'completed', false)
  assert.deepEqual(messages, [user, answer])
  assert.deepEqual(groups.get(answer), raw.slice(1, 4))
  assert.equal(raw.length, 5)
  assert.deepEqual([...replyFooters(messages, true)], [answer])
  const earlier = projectActivity([...raw, {...user, step:8}], 'running', true)
  assert.deepEqual(earlier.groups.get(answer), raw.slice(1, 4))
  const agy = raw.map(e => e.process ? {...e, process:{...e.process,turn:undefined}} : e)
  assert.equal(projectActivity(agy, 'completed', false).messages.length, 2)
})

test('live tail stays available until a definitive final, including connection loss and cancellation', () => {
  const raw = [user, note, image(3)]
  for (const phase of ['failed','cancelled','pending','unknown','completed'] as const)
    assert.deepEqual(projectActivity(raw,phase,false).messages, raw)
  const running = projectActivity(raw,'running',false)
  assert.deepEqual(running.messages,[user])
  assert.deepEqual(running.tail,raw.slice(1))
  assert.deepEqual(projectActivity(raw,'completed',true).tail,raw.slice(1))
  assert.deepEqual(projectActivity([user,note,{...answer,intermediate:true}],'completed',false).groups.size,0)
})

test('steers, questions, stable partials, visuals and file deliveries never enter a collapsed run', () => {
  for(const boundary of [
    {...user,step:-3}, {...user,step:3,replies:[{question:'why',answer:'yes'}]},
    {...note,step:3,process:undefined}, {...note,step:3,progress:{ask:'continue?'}},
    {...note,step:3,files:[{id:'id',uri:'tapit-output:///generated-1.png'}]},
    {...note,step:3,files:[{id:'v',uri:'tapit-visual:///visual-1.html'}]},
    {...answer,step:3,process:{kind:'answer' as const,turn:'another'}},
  ]) {
    const input = [user,note,boundary,answer]
    assert.deepEqual(projectActivity(input,'completed',false).messages,input)
  }
})

test('standalone screenshots before a question stay in one gallery without hiding later replies', () => {
  const views = [image(2), image(3), image(4), image(5)]
  const question: Entry = { role: 'assistant', step: 6, text: 'What next?', intermediate: true }
  const next = image(8)
  const other = image(9)
  other.process!.turn = 'different'
  const raw = [user, note, ...views, question, answer, next, other, { ...user, step: 10 }]
  const { messages, groups } = projectActivity(raw, 'running', true)
  assert.deepEqual(messages, [user, note, views[0], question, answer, next, other, raw.at(-1)])
  assert.equal(groups.size, 1)
  assert.deepEqual(groups.get(views[0])!.flatMap(viewFiles).map(file => file.original.id),
    ['large2', 'large3', 'large4', 'large5'])
  assert.equal(raw.length, 11)
  assert.deepEqual([...replyFooters(messages, false)], [])
})

test('merge anonymous commands only when adjacent and successful, preserving real details and chronology', () => {
  const steps = [step(1),step(2),{...step(3),command:'npm test'},step(4),{...step(5),status:'failed' as const},
    {...step(6),status:'cancelled' as const},{...step(7),status:'running' as const}]
  const rows = activityRows(steps,[note,{...note,step:2,process:{kind:'note',after:'s3'}}])
  assert.deepEqual(rows.map(r=>r.type),['note','summary','step','note','summary','step','step','step'])
  assert.ok(rows[1].type==='summary' && rows[1].count===2)
  assert.ok(rows[2].type==='step' && rows[2].step.command==='npm test')
})

test('five screenshot results form one ordered gallery even with capture commands in between', () => {
  const entries = [1,3,5,7,9].map(i=>image(i))
  const steps = Array.from({length:10},(_,i)=>step(i,i%2?'read':'command'))
  const rows = activityRows(steps,entries)
  assert.deepEqual(rows.map(r=>r.type),['summary','images'])
  assert.ok(rows[0].type==='summary' && rows[0].count===5)
  assert.ok(rows[1].type==='images' && rows[1].count===5)
  assert.deepEqual(rows[1].files.map(f=>f.original.id),['large1','large3','large5','large7','large9'])
  assert.equal(rows[1].files[2].preview?.id,'small5')
  assert.deepEqual(activityRows([], [image(1),note,image(3)]).map(r=>r.type),['images','note','images'])
  assert.deepEqual(viewFiles({...image(1),files:[{id:'id',uri:'file:///tmp/a.png'}]}),[])
  assert.deepEqual(viewFiles({...image(1),files:undefined}),[])
  assert.deepEqual(viewFiles({...image(1),process:{kind:'answer'}}),[])
})

test('summary-only command groups preserve observed action counts and anonymous rows', () => {
  const rows = activityRows(['rg', 'go test', '', 'rg'].map((summary,i)=>({...step(i),summary})))
  assert.ok(rows.length===1 && rows[0].type==='summary')
  assert.equal(rows[0].count,4)
  assert.deepEqual([...rows[0].actions], [['rg',2],['go test',1],['',1]])
})

test('CC keeps earlier tools and notes above a tool-only steer, including after a history reload', () => {
  const guide: Entry = { step: 4, role: 'user', text: 'only local', steer: { turn: 't', through: 2 } }
  const steps = [step(0), step(1), step(2)]
  const history = [user, note, guide, answer]
  const room = { agent: 'cc', turn: 't', phase: 'completed' as const, history, steps }
  const sections = turnSections(room)
  assert.equal(sections.first, guide)
  assert.deepEqual(sections.before.get(guide)?.steps, steps.slice(0, 2))
  assert.deepEqual(sections.steps, [steps[2]])
  const { messages, groups } = projectActivity(history, room.phase, false)
  assert.deepEqual(messages, [user, guide, answer])
  assert.deepEqual(groups.get(guide), [note])
  assert.deepEqual([...replyFooters([user, { ...answer, step: 2 }, guide, answer], true)], [answer])
  assert.equal(turnSections({ ...room, turn: 'next' }).before.size, 0)
  assert.equal(turnSections({ ...room, turn: 'next' }).steps, undefined)
  const trimmed = turnSections({ ...room, steps: steps.slice(2) })
  assert.equal(trimmed.before.get(guide)?.steps, undefined)
  assert.deepEqual(trimmed.steps, [steps[2]])
})

test('while posting a new message only the old historical answer may keep the old steps', () => {
  for (const phase of ['completed', 'waiting'] as const) {
    const r = { phase, outgoing: 'new prompt', live: '' }
    const posting = phase === 'completed'
    assert.deepEqual(timelinePlacement(r, answer, false, false, posting), {answer,showTail:false})
    assert.deepEqual(timelinePlacement(r, user, false, false, posting), {answer:undefined,showTail:false})
    assert.equal(timelinePlacement(r, answer, true, false, posting).showTail, false)
  }
  assert.equal(timelinePlacement({phase:'running',live:''}, user, false, false, false).showTail, true)
})
