import assert from 'node:assert/strict'
import { test } from 'node:test'
import { localData } from '../src/data/localData.ts'
import { parsePull, pullId, pullName, pullTarget, pullURL, type Pull } from '../src/data/localPulls.ts'
import { roomKey } from '../src/data/session.ts'

const target = (device = 'a', agent = 'codex', id = 's') =>
  pullTarget(device, { agent, id, key: roomKey(device, agent, 'chat', id) })!
const first = parsePull('https://github.com/Owner/Repository/pull/42')!
const second = parsePull('https://github.com/Other/Repository/pull/42')!
const third = parsePull('https://github.com/Owner/Repository/pull/99')!
function fixture() {
  const kv = new Map<string, string>()
  const store = {
    getItem: async (k: string) => kv.get(k) ?? null,
    setItem: async (k: string, v: string) => { kv.set(k, v) },
    multiRemove: async (keys: string[]) => { for (const k of keys) kv.delete(k) },
  }
  const data = localData(store)
  return { kv, store, data, pulls: data.pulls }
}

test('manual links are exact GitHub pull requests, never arbitrary URLs or issues', () => {
  assert.deepEqual(first, { owner: 'Owner', repo: 'Repository', number: '42' })
  assert.deepEqual(parsePull('  github.com/Owner/Repository/pull/42/ '), first)
  assert.equal(pullName(first), 'Owner/Repository#42')
  assert.equal(pullId(first), 'owner/repository#42')
  assert.equal(pullURL(first), 'https://github.com/Owner/Repository/pull/42')
  assert.equal(parsePull('https://GitHub.com/test-org/.github/pull/9999999999999999')?.number, '9999999999999999')
  for (const invalid of [
    'https://github.com/Owner/Repository/issues/42', 'https://github.com/o/r/pulls/42',
    'http://github.com/o/r/pull/42', 'https://x.github.com/o/r/pull/42', 'https://github.com.evil/o/r/pull/42',
    'https://github.com:443/o/r/pull/42', 'https://user:pw@github.com/o/r/pull/42',
    'https://github.com@other.test/o/r/pull/42', 'https://github.com/o/r/pull/42?token=private',
    'https://github.com/o/r/pull/42#private', 'https://github.com/o/r/pull/42/files',
    'https://github.com/o/../pull/42', 'https://github.com/o/%2e%2E/pull/42',
    'https://github.com/o/r%2ftest/pull/42', 'https://github.com/o/r/pull/0',
    'github.com/o/r/pull/042', 'github.com/bad-/r/pull/12', 'github.com/-bad/r/pull/12',
    'github.com/o/r/pull/-1', 'github.com/o/r/pull/12.3', 'github.com/o/r/pull/42\nmessage',
    'file:///a/b/pull/1', 'javascript:alert(1)', 'https://github.com/o/r\u202E/pull/1',
  ]) assert.equal(parsePull(invalid), undefined, invalid)
})

test('only manual owner, repo and number persist, in insertion order, without altering the device trail', async () => {
  const { data, pulls, kv, store } = fixture()
  const root = target()
  const items = await Promise.all([first, second, third].map(pull => pulls.change(root, {
    action: 'add', pull: { ...pull, title: 'private', url: 'https://example.invalid?q=token', history: 'text' } as Pull,
  })))
  assert.deepEqual(items.at(-1)?.items, [first, second, third])
  assert.equal((await pulls.change(root, { action: 'add', pull: { ...first, owner: 'owner', repo: 'REPOSITORY' } })).duplicate, true)
  assert.equal(kv.size, 1)
  assert.deepEqual(JSON.parse(kv.get('tapit.ui.v1/a/pulls')!), { [root.key]: [first, second, third] })
  assert.doesNotMatch(JSON.stringify([...kv]), /github|https|private|text|token|title|history|url|trail|seen/i)
  assert.deepEqual(await localData(store).pulls.list(root), [first, second, third])
  const { devices } = await data.load({ devices: [{ device: 'a', name: 'A', pulls: [first] }] })
  assert.deepEqual(devices[0], { device: 'a', name: 'A', pin: '', relay: '' })
})

test('a manual link and its undo are scoped to one device, host agent and actual chat', async () => {
  const { pulls, data, kv } = fixture()
  const root = target()
  const targets = [target('a', 'cc'), target('a', 'agy'), target('a', 'codex', 'side'), target('b')]
  await pulls.change(root, { action: 'add', pull: first })
  for (const other of targets) {
    assert.deepEqual(await pulls.list(other), [])
    await pulls.change(other, { action: 'add', pull: second })
  }
  const { removed } = await pulls.change(root, { action: 'remove', pull: first })
  assert.ok(removed)
  for (const other of targets) {
    await assert.rejects(pulls.change(other, { action: 'undo', removed }))
    assert.deepEqual(await pulls.list(other), [second])
  }
  await pulls.change(root, { action: 'undo', removed })
  assert.deepEqual(await pulls.list(root), [first])
  await data.forget('a')
  assert.equal(kv.has('tapit.ui.v1/a/pulls'), false)
  for (const key of [root, ...targets.slice(0, 3)]) assert.deepEqual(await pulls.list(key), [])
  assert.deepEqual(await pulls.list(target('b')), [second])
})

test('removal undo restores the original position without duplicating a subsequent add', async () => {
  const { pulls } = fixture()
  const root = target()
  for (const pull of [first, second, third]) await pulls.change(root, { action: 'add', pull })
  const { removed, items } = await pulls.change(root, { action: 'remove', pull: second })
  assert.deepEqual(items, [first, third])
  assert.ok(removed)
  const undo = { action: 'undo', removed } as const
  assert.deepEqual((await pulls.change(root, undo)).items, [first, second, third])
  assert.equal((await pulls.change(root, undo)).duplicate, true)
  assert.deepEqual(await pulls.list(root), [first, second, third])
})

test('reject draft, cross-device, forged and unsafe keys, and project only valid cached pull fields', async () => {
  const { pulls, kv } = fixture()
  const root = target()
  assert.equal(pullTarget('a', { id: 's', agent: 'codex', key: roomKey('a', 'codex', 'draft', 's') }), undefined)
  assert.equal(target('a', 'codex', ''), undefined)
  assert.equal(target('a', 'codex', 'https://secret.invalid?a=b'), undefined)
  assert.equal(target('a', 'other'), undefined)
  await assert.rejects(pulls.list({ ...root, device: 'b' }))
  await assert.rejects(pulls.change(root, { action: 'add', pull: { ...first, repo: '../secrets' } }))
  assert.equal(kv.size, 0)
  kv.set('tapit.ui.v1/a/pulls', JSON.stringify({
    [target('b').key]: [third], other: [first],
    [root.key]: [{ ...first, url: 'private' }, first, { ...second, repo: '../../' }, null, 9],
  }))
  assert.deepEqual(await pulls.list(root), [first])
  await pulls.change(root, { action: 'add', pull: second })
  assert.deepEqual(JSON.parse(kv.get('tapit.ui.v1/a/pulls')!), { [root.key]: [first, second] })
})

test('forget waits for an in-flight save and a failed read cannot overwrite existing storage', async () => {
  const { data, pulls, kv, store } = fixture()
  const root = target()
  kv.set('tapit.ui.v1/a/pulls', '{')
  await assert.rejects(pulls.change(root, { action: 'add', pull: first }))
  assert.equal(kv.get('tapit.ui.v1/a/pulls'), '{')
  kv.clear()
  const ready = Promise.withResolvers<void>(), resume = Promise.withResolvers<void>()
  store.setItem = async (k, value) => { ready.resolve(); await resume.promise; kv.set(k, value) }
  const save = pulls.change(root, { action: 'add', pull: first })
  await ready.promise
  const forget = data.forget('a')
  resume.resolve()
  await Promise.all([save, forget])
  assert.equal(kv.size, 0)
})
