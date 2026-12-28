import assert from 'node:assert/strict'
import { test } from 'node:test'
import { effortPoint, effortTrack, holdDuration } from '../src/ui/effortTrack.ts'
test('Codex separates ∞ from the last ordinary stop. Dragging waits at Ultra until the hold finishes',()=>{
  const levels=['low','medium','high','xhigh','max','ultra','persistent']
  const t=effortTrack('codex',levels,320)
  assert.deepEqual([t.last,t.max,t.gap,t.ultra,holdDuration],[5,6,48,253,960])
  for(let i=0;i<6;i++)assert.equal(effortPoint(t,19+i*t.travel/5,false).tier,i)
  assert.equal(effortPoint(t,258,false).charge,false)
  assert.equal(effortPoint(t,302,false).tier,5)
  assert.equal(effortPoint(t,302,false).charge,true)
  assert.equal(effortPoint(t,302,true).tier,6)
  assert.equal(effortPoint(t,246,true).tier,5)
  for(const ordinary of [effortTrack('codex',levels.slice(0,-1),320),effortTrack('cc',['low','high'],320)]){
    assert.equal(ordinary.hasInfinity,false)
    assert.equal(effortPoint(ordinary,320,false).charge,false)
    assert.equal(effortPoint(ordinary,320,false).tier,ordinary.max)
  }
})
