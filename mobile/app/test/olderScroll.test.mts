import assert from 'node:assert/strict'
import { test } from 'node:test'
import { previewText, type Entry, type Room } from '../src/data/session.ts'
import { historyHeader, HistoryPages, TranscriptPosition, transcriptRows } from '../src/ui/chatScroll.ts'

const row = (step: number): Entry => ({ step, role: 'user', text: String(step) })
function room() {
  return {
    id: 'test', history: [row(10), row(11)], older: true, loaded: true, version: 1,
    historyRequest: undefined as { before: number } | undefined,
  }
}

test('the top indicator tracks pagination only and replaces retry during the next attempt', () => {
  const r = room()
  const failed = r.history
  assert.equal(historyHeader(r, true), 'idle')
  assert.equal(historyHeader(r, true, failed), 'retry')
  r.historyRequest = { before: 10 }
  assert.equal(historyHeader(r, true), 'loading')
  assert.equal(historyHeader(r, true, failed), 'loading')
  assert.equal(historyHeader(r, false, failed), 'idle')
  r.historyRequest = { before: 0 }
  assert.equal(historyHeader(r, true, failed), 'idle')
  r.historyRequest = undefined
  r.history = [row(9), ...r.history]
  assert.equal(historyHeader(r, true, failed), 'idle')
  assert.equal(historyHeader({ ...r, loaded: false }, true), undefined)
  assert.equal(historyHeader({ ...r, older: false }, true), undefined)
})

test('only a gesture towards the top, including its momentum, can load more history', () => {
  const pages = new HistoryPages(), r = room()
  assert.equal(pages.begin(r), undefined)
  assert.equal(pages.approaching(500, 0, 600), false)
  pages.momentum()
  assert.equal(pages.approaching(500, 0, 600), false)
  pages.touch(100, 100, 1)
  assert.equal(pages.approaching(500, 0, 600), false)
  pages.drag()
  assert.equal(pages.approaching(400, 300, 600), false)
  assert.equal(pages.approaching(100, 150, 600), false)
  assert.equal(pages.approaching(50, 50, 600), false)
  pages.release()
  assert.equal(pages.approaching(300, 100, 600), false)
  pages.momentum()
  assert.equal(pages.approaching(300, 100, 600), true)
  const request = pages.begin(r)!
  assert.equal(request.before, 10)
  r.history = [row(9), ...r.history]
  assert.equal(pages.finish(r, request), undefined)
  assert.equal(pages.approaching(100, 0, 600), false)
  assert.equal(pages.begin(r), undefined)
  pages.stop()
  pages.drag()
  assert.equal(pages.approaching(60, 0, 600), true)
  assert.equal(pages.begin(r)?.before, 9)
})

test('short, clamped transcripts allow one deliberate vertical pull and keep the reading anchor', () => {
  const pages = new HistoryPages(), r = room(), pos = new TranscriptPosition()
  pages.touch(20, 30, 1)
  assert.equal(pages.pull(20, 39, 1, 0), false)
  assert.equal(pages.pull(80, 52, 1, 0), false)
  assert.equal(pages.pull(20, 10, 1, 0), false)
  assert.equal(pages.pull(20, 55, 1, 40), false)
  assert.equal(pages.pull(20, 55, 2, 0), false)
  assert.equal(pages.pull(20, 55, 1, 0), false)
  pages.touch(20, 30, 1)
  assert.ok(pages.pull(21, 52, 1, 0))
  const request = pages.begin(r)!
  pos.older()
  assert.equal(pages.pull(21, 72, 1, 0), false)
  assert.equal(pages.drag(), false)
  pos.settle(0)
  assert.equal(pos.following, false)
  const anchor = r.history[0]
  r.history = [row(8), row(9), ...r.history]
  assert.equal(pages.finish(r, request), undefined)
  assert.equal(r.history[2], anchor)
  pos.distance = 310
  assert.equal(pos.jump, true)
})

test('in-flight reads, the end of history and an invalid cursor never trigger duplicate or head requests', () => {
  const pages = new HistoryPages(), r = room()
  pages.drag()
  for (const override of [
    { loaded: false }, { older: false }, { id: '' }, { history: [] }, { history: [row(0)] },
    { historyRequest: { before: 0 } }, { historyRequest: { before: 10 } },
  ]) assert.equal(pages.begin({ ...r, ...override }), undefined)
  assert.equal(pages.begin(r, true), undefined)
  const request = pages.begin(r)!
  pages.touch(20, 30, 1)
  assert.equal(pages.begin(r), undefined)
  assert.equal(pages.begin(r, true), undefined)
  r.older = false
  assert.equal(pages.finish(r, request), undefined)
  assert.equal(pages.begin(r, true), undefined)
})

test('a rejected or non-advancing page requires an explicit retry on that walk only', () => {
  for (const empty of [false, true]) {
    const pages = new HistoryPages(), r = room()
    pages.drag()
    const first = pages.begin(r)!
    if (empty) r.history = [...r.history]
    assert.equal(pages.finish(r, first), r.history)
    for (let i = 0; i < 5; i++) {
      pages.touch(20, 20, 1)
      assert.equal(pages.begin(r), undefined)
    }
    const retry = pages.begin(r, true)!
    assert.equal(retry.before, first.before)
    assert.equal(pages.begin(r, true), undefined)
    assert.equal(pages.finish(r, retry), r.history)
    r.history = r.history.map(entry => ({ ...entry }))
    pages.touch(20, 20, 1)
    assert.equal(pages.begin(r, true), undefined)
    assert.equal(pages.begin(r)?.before, first.before)
  }
})

test('a new Codex walk reuses its first cursor and ignores late success or failure from the old one', () => {
  const pages = new HistoryPages(), r = room()
  const cursor = (1 << 30) - 20
  r.history = Array.from({ length: 20 }, (_, i) => row(cursor + i))
  pages.drag()
  const previous = pages.begin(r)!
  r.historyRequest = { before: 0 }
  pages.touch(20, 20, 1)
  assert.equal(pages.begin(r), undefined)
  r.historyRequest = undefined
  r.history = r.history.map(entry => ({ ...entry }))
  pages.drag()
  const current = pages.begin(r)!
  assert.equal(previous.before, current.before)
  assert.equal(pages.finish(r, previous), undefined)
  pages.touch(20, 20, 1)
  assert.equal(pages.begin(r), undefined)
  r.history = [...Array.from({ length: 20 }, (_, i) => row(cursor - 20 + i)), ...r.history]
  assert.equal(pages.finish(r, current), undefined)
  pages.drag()
  assert.equal(pages.begin(r)?.before, cursor - 20)
})

test('superseded, disconnected and unmounted requests do not leave retry controls', () => {
  for (const mode of ['version', 'head', 'connection', 'dispose']) {
    const pages = new HistoryPages(), r = room()
    pages.drag()
    const request = pages.begin(r)!
    if (mode === 'version') r.version++
    if (mode === 'head') r.historyRequest = { before: 0 }
    if (mode === 'connection') r.loaded = false
    if (mode === 'dispose') pages.dispose()
    assert.equal(pages.finish(r, request), undefined)
  }
})

test('a staged send uses the same top anchor as the accepted outgoing message', () => {
  const r = { ...room(), draft: '  draft  ', sendingDraft: true } as Room
  const sent = transcriptRows(r.history, previewText(r), 'first')
  assert.equal(sent.anchor?.text, 'draft')
  r.outgoing = 'draft'
  r.sendingDraft = false
  const waiting = transcriptRows(r.history, previewText(r), 'first', sent.anchor)
  assert.equal(waiting.anchor, sent.anchor)
  r.outgoing = undefined
  assert.equal(transcriptRows(r.history, previewText(r), 'first', sent.anchor).anchor, undefined)
})
