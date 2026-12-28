import assert from 'node:assert/strict'
import { test } from 'node:test'
import type { Entry } from '../src/data/client.ts'
import { TranscriptPosition, chatPadding, changesClearance, transcriptRows, turnInsets } from '../src/ui/chatScroll.ts'

const entry = (step: number, role: Entry['role'], text: string): Entry => ({ step, role, text })
const old = [entry(1, 'user', 'same'), entry(2, 'assistant', 'first')]

test('opening a room keeps normal history; only an acknowledged send reserves the viewport', () => {
  const opened = transcriptRows(old, undefined, 'first')
  assert.equal(opened.rows, old)
  assert.deepEqual(opened.tail, [])
  assert.equal(opened.anchor, undefined)
  assert.equal(turnInsets(500, !!opened.anchor, false).turnHeight, 0)
  const sent = transcriptRows(old, 'same', 'first')
  assert.equal(sent.rows, old)
  assert.deepEqual(sent.tail, [])
  assert.ok(sent.anchor)
  const waiting = transcriptRows(old, 'same', 'second', sent.anchor)
  assert.equal(waiting.anchor, sent.anchor)
  assert.equal(waiting.rows, old)
  const prompt = entry(3, 'user', 'same')
  const running = transcriptRows([...old, prompt], undefined, 'second', waiting.anchor)
  assert.deepEqual(running.rows, old)
  assert.deepEqual(running.tail, [prompt])
  const reply = entry(4, 'assistant', 'reply')
  const final = transcriptRows([...old, prompt, reply], undefined, 'second', running.anchor)
  assert.equal(final.anchor, running.anchor)
  assert.deepEqual(final.rows, old)
  assert.deepEqual(final.tail, [prompt, reply])
  assert.equal(final.tail[0], prompt)
  assert.equal(final.tail[1], reply)
})

test('refresh, paging and a repeated next prompt preserve the original rows without recycling the anchor', () => {
  const sent = transcriptRows([], 'same', '')
  const first = transcriptRows(old, undefined, 'new', sent.anchor)
  const renumbered = old.map(m => ({ ...m, step: m.step + 100 }))
  const refreshed = transcriptRows(renumbered, undefined, 'new', first.anchor)
  assert.deepEqual(refreshed.tail, renumbered)
  const paged = transcriptRows([...old, ...renumbered], undefined, 'new', refreshed.anchor)
  assert.deepEqual(paged.rows, old)
  assert.deepEqual(paged.tail, renumbered)
  assert.equal(paged.anchor, first.anchor)
  for (const turn of ['', 'idle', 'new'])
    assert.equal(transcriptRows(renumbered, undefined, turn, paged.anchor).anchor, first.anchor)
  const sentAgain = transcriptRows([...old, ...renumbered], 'same', 'new', paged.anchor)
  assert.deepEqual(sentAgain.rows, [...old, ...renumbered])
  assert.deepEqual(sentAgain.tail, [])
  assert.equal(sentAgain.anchor?.turn, undefined)
  const desktop = transcriptRows(renumbered, undefined, 'another', paged.anchor)
  assert.equal(desktop.anchor, undefined)
  assert.equal(desktop.rows, renumbered)
  const mismatch = [...renumbered, entry(103, 'user', 'different')]
  const other = transcriptRows(mismatch, undefined, 'new', sent.anchor)
  assert.equal(other.anchor, undefined)
  assert.equal(other.rows, mismatch)
  assert.equal(transcriptRows([renumbered[1]], undefined, 'new', sent.anchor).anchor, undefined)
})

test('the native end starts each short turn at the same top and clears the fade and floating changes button', () => {
  for (const viewport of [216, 411.5, 700]) {
    const normal = turnInsets(viewport, true, false)
    const extra = turnInsets(viewport, true, true)
    assert.equal(normal.bottomInset, 34)
    assert.equal(extra.bottomInset - normal.bottomInset, 44)
    assert.equal(normal.turnHeight - extra.turnHeight, changesClearance)
    for (const { turnHeight, bottomInset } of [normal, extra]) {
      for (const preceding of [0, 400, 32000]) {
        const turnStart = chatPadding + preceding
        for (const content of [95, turnHeight, turnHeight + 1, 2500]) {
          const nativeEnd = turnStart + Math.max(turnHeight, content) + bottomInset - viewport
          assert.equal(nativeEnd, turnStart + Math.max(0, content - turnHeight))
          // Last line of the running status sits above the overlay even for a long reply.
          assert.ok(turnStart + content - nativeEnd <= viewport - bottomInset)
          if (content <= turnHeight) assert.equal(turnStart - nativeEnd, 0)
        }
      }
    }
  }
  assert.equal(turnInsets(0, true, true).turnHeight, 0)
  assert.equal(turnInsets(32, true, true).turnHeight, 0)
})

test('manual reading survives pagination, layout and delayed momentum while jump avoids short-turn controls', () => {
  const pos = new TranscriptPosition()
  pos.measureActions(80, 120)
  pos.measureTurn(500)
  pos.beginDrag()
  pos.settle(350)
  assert.equal(pos.following, false)
  assert.equal(pos.jump, false)
  pos.measureTurn(280)
  assert.equal(pos.jump, true)
  pos.measureActions(380, 120)
  assert.equal(pos.jump, false)
  pos.older()
  pos.settle(0)
  assert.equal(pos.following, false)
  pos.distance = 1000
  assert.equal(pos.jump, true)
  pos.latest()
  pos.beginMomentum()
  pos.settle(400)
  assert.equal(pos.following, true)
  assert.equal(pos.jump, false)
})
