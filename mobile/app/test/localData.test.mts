import assert from 'node:assert/strict'
import { test } from 'node:test'
import { localData } from '../src/data/localData.ts'

function fixture() {
  const kv = new Map<string, string>()
  const ui = localData({
    getItem: async k => kv.get(k) ?? null,
    setItem: async (k, value) => { kv.set(k, value) },
    multiRemove: async keys => { for (const k of keys) kv.delete(k) },
  })
  const legacy = {
    settings: { language: 'en', mode: 'dark', haptics: false, unsupported: 'dropped' },
    devices: [
      { device: 'broken', locked: true },
      { device: 'ok', name: 'work', relay: 'localhost', pin: 'pin', trail: { thread: { seen: 7 } } },
    ],
  }
  return { ui, kv, legacy }
}

test('only current UI storage supplies settings and trail, locked computers do not hide healthy ones', async () => {
  const { ui, kv, legacy } = fixture()
  const { devices, settings } = await ui.load(legacy)
  assert.deepEqual(settings, {})
  assert.equal(devices[0].name, 'work')
  assert.equal(devices[0].trail, undefined)
  assert.equal(devices[1].locked, true)
  assert.equal(kv.size, 0)
})

test('metadata writes are independent, allowlisted and forget removes only that computer', async () => {
  const { ui, kv, legacy } = fixture()
  await Promise.all([
    ui.save({ op: 'settings', value: { language: 'system', record: 'dropped' } }),
    ui.save({ op: 'metadata', device: 'ok', name: 'renamed', record: 'dropped' }),
    ui.save({ op: 'metadata', device: 'ok', trail: { thread: { seen: 8, steps: 5, title: 'dropped' } } }),
    ui.save({ op: 'metadata', device: 'broken', name: 'second' }),
  ])
  assert.equal(kv.size, 4)
  assert.equal(JSON.stringify([...kv]).includes('dropped'), false)
  const { devices, settings } = await ui.load(legacy)
  assert.equal(settings.language, 'system')
  assert.equal(devices[0].name, 'renamed')
  assert.deepEqual(devices[0].trail?.thread, { seen: 8, steps: 5 })
  await ui.forget('ok')
  assert.equal(kv.size, 2)
  assert.equal((await ui.load(legacy)).devices[1].name, 'second')
})

test('a damaged UI cache leaves the device list and stored data intact', async () => {
  const { ui, kv, legacy } = fixture()
  kv.set('tapit.ui.v1', '{')
  kv.set('tapit.ui.v1/ok/trail', '[]')
  const { devices, settings } = await ui.load(legacy)
  assert.equal(devices[0].trail, undefined)
  assert.deepEqual(settings, {})
  assert.equal(kv.get('tapit.ui.v1'),'{')
  assert.equal(kv.get('tapit.ui.v1/ok/trail'),'[]')
})
