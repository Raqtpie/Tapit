const assert = require('node:assert/strict')
const { execFileSync } = require('node:child_process')
const { mkdtempSync, readFileSync, rmSync } = require('node:fs')
const path = require('node:path')
const test = require('node:test')
const { compileModsAsync } = require('expo/config-plugins')
const app = path.resolve(__dirname, '../../../..')
const plugin = require(path.join(app, 'tool/withPushIOS.cjs'))

test('Expo autolinks the push subscriber with TapitCore', () => {
  const { modules } = JSON.parse(execFileSync(process.execPath, [
    'node_modules/expo/bin/autolinking', 'resolve', '--platform', 'apple', '--json',
  ], { cwd: app }))
  const core = modules.find(m => m.packageName === 'tapit-core')
  assert.ok(core.swiftModuleNames.includes('TapitCore'))
  assert.deepEqual(core.appDelegateSubscribers, ['TapitPushSubscriber'])
})

test('APNs prebuild is opt-in, repeatable and reversible on the installed Expo template', async t => {
  const projectRoot = mkdtempSync(path.join(__dirname, '.prebuild-'))
  t.after(() => rmSync(projectRoot, { recursive: true, force: true }))
  const previous = process.env.TAPIT_APNS_ENVIRONMENT
  function setEnvironment(value) {
    if (value === undefined) delete process.env.TAPIT_APNS_ENVIRONMENT
    else process.env.TAPIT_APNS_ENVIRONMENT = value
  }
  t.after(() => setEnvironment(previous))
  execFileSync('tar', ['-xzf', path.join(app, 'node_modules/expo/template.tgz'),
    '--strip-components', '1', '-C', projectRoot, 'package/ios'])
  const file = path.join(projectRoot, 'ios/HelloWorld/SceneDelegate.swift')
  const readScene = () => readFileSync(file, 'utf8')
  const original = readScene()
  async function run(value) {
    setEnvironment(value)
    const config = plugin({ name: 'HelloWorld', slug: 'hello-world', ios: {
      bundleIdentifier: 'dev.example.hello', entitlements: { existing: true },
      infoPlist: { NSCameraUsageDescription: 'camera' },
    } })
    const { ios } = await compileModsAsync(config, { projectRoot, platforms: ['ios'] })
    assert.equal(ios.infoPlist.NSCameraUsageDescription, 'camera')
    assert.equal(ios.entitlements.existing, true)
    assert.equal(ios.infoPlist.TapitAPNsEnabled, value ? true : undefined)
    assert.equal(ios.entitlements['aps-environment'], value)
    if (value) {
      assert.equal(readScene().split('TapitPushSubscriber.handle(response)').length, 2)
      assert.match(readScene(), /connectionOptions.notificationResponse[\s\S]*super.scene\(/)
      if (process.platform === 'darwin') execFileSync('swiftc', ['-parse', file])
    } else {
      assert.equal(readScene(), original)
    }
  }
  await run(undefined)
  await run('development')
  const enabled = readScene()
  await run('development')
  await run('production')
  assert.equal(readScene(), enabled)
  await run(undefined)
  await assert.rejects(run('sandbox'), /TAPIT_APNS_ENVIRONMENT/)
})
