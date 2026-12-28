import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import {
  currentLang,
  formatCopy,
  isCopyKey,
  isLang,
  localeMeta,
  locales,
  primaryLanguages,
  resolveLang,
  setLanguage,
  t,
  uiLocale,
  type CopyKey,
} from '../src/i18n.ts'

const appRoot = dirname(dirname(fileURLToPath(import.meta.url)))

function walkTsFiles(dir: string): string[] {
  const files: string[] = []
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name)
    if (entry.isDirectory()) files.push(...walkTsFiles(full))
    else if (/\.(?:ts|tsx)$/.test(entry.name)) files.push(full)
  }
  return files
}

test('primary catalogs stay complete, non-empty, ASCII-keyed, and keep identical placeholders', () => {
  const keys = Object.keys(locales.zh.copy) as CopyKey[]
  const sortedKeys = [...keys].sort()
  const keyPattern = /^[a-z][a-zA-Z0-9]*(\.[a-z][a-zA-Z0-9]*)+$/
  const placeholders = (value: string) => (value.match(/\{\w+\}/g) ?? []).sort()

  for (const key of keys) {
    assert.match(key, keyPattern, `copy key must be ASCII dot-delimited: ${key}`)
    assert.equal(isCopyKey(key), true)
  }
  assert.equal(isCopyKey('忘记设备'), false)
  assert.equal(isCopyKey('Forget device'), false)

  for (const lang of primaryLanguages) {
    assert.deepEqual(Object.keys(locales[lang].copy).sort(), sortedKeys, `key parity failed for ${lang}`)
  }

  for (const [lang, locale] of Object.entries(locales)) {
    for (const [key, value] of Object.entries(locale.copy)) {
      assert.equal(isCopyKey(key), true, `${lang}: obsolete key ${key}`)
      assert.notEqual(value.trim(), '', `${lang}: empty value for ${key}`)
      assert.deepEqual(
        placeholders(value),
        placeholders(locales.zh.copy[key as CopyKey]),
        `${lang}: placeholder mismatch for ${key}`,
      )
      if (lang === 'en') {
        assert.doesNotMatch(value, /[\u4e00-\u9fff]/, `en: CJK character leaked into ${key}`)
      }
    }
  }
})

test('every copy key in zh catalog is referenced in source code (no stale keys)', () => {
  const sourceFiles = [join(appRoot, 'App.tsx'), ...walkTsFiles(join(appRoot, 'src'))].filter(
    (file) => !file.includes('/src/locales/'),
  )
  const corpus = sourceFiles.map((file) => readFileSync(file, 'utf8')).join('\n')
  const unused = (Object.keys(locales.zh.copy) as CopyKey[]).filter(
    (key) => !corpus.includes(`'${key}'`) && !corpus.includes(`"${key}"`),
  )
  assert.deepEqual(unused, [], `unused copy keys found: ${unused.join(', ')}`)
})

test('interpolates variables safely, including regex replacement tokens and numbers', () => {
  assert.equal(formatCopy('zh', 'device.forget.title', { name: 'MacBook Pro' }), '忘记「MacBook Pro」？')
  assert.equal(formatCopy('en', 'device.forget.title', { name: 'MacBook Pro' }), 'Forget “MacBook Pro”?')
  assert.equal(formatCopy('zh', 'device.forget.title', { name: '$&' }), '忘记「$&」？')
  assert.equal(formatCopy('en', 'device.forget.title', { name: '$$ $1' }), 'Forget “$$ $1”?')
  assert.equal(formatCopy('zh', 'approval.expiresIn', { duration: '9m' }), '剩 9m')
  assert.equal(formatCopy('en', 'approval.expiresIn', { duration: '9m' }), '9m left')
  assert.equal(formatCopy('zh', 'filter.waitElapsed', { duration: '2m' }), '已等 2m')
  assert.equal(formatCopy('en', 'filter.waitElapsed', { duration: '2m' }), 'Waiting 2m')
  assert.equal(
    formatCopy('en', 'project.newSessionA11y', { agent: 'Codex', project: 'tapit-ios' }),
    'New session in Codex tapit-ios',
  )
  assert.equal(
    formatCopy('zh', 'project.newSessionA11y', { agent: 'Codex', project: 'tapit-ios' }),
    '在 Codex tapit-ios 新建会话',
  )
  assert.equal(formatCopy('en', 'queue.editA11y', { index: 2 }), 'Edit queued message 2')
  assert.equal(
    formatCopy('en', 'settings.appearance.followingSystem', { mode: formatCopy('en', 'settings.appearance.dark') }),
    'Following system · Dark',
  )
})

test('resolves BCP 47 locale tags and updates active language cleanly', (ctx) => {
  ctx.after(() => setLanguage('zh'))

  assert.equal(isLang('zh'), true)
  assert.equal(isLang('en'), true)
  assert.equal(isLang('fr'), false)
  assert.equal(localeMeta.zh.name, '简体中文')
  assert.equal(localeMeta.en.name, 'English')

  for (const [tag, expected] of [
    ['zh-CN', 'zh'],
    ['zh-Hans-CN', 'zh'],
    ['zh-TW', 'zh'],
    ['zh-HK', 'zh'],
    ['en-US', 'en'],
    ['en-GB', 'en'],
    ['ja-JP', 'en'],
    ['not_a_tag', 'en'],
    [undefined, 'en'],
  ] as const) {
    assert.equal(resolveLang(tag), expected, `resolveLang(${String(tag)})`)
  }

  setLanguage('en')
  assert.equal(currentLang(), 'en')
  assert.equal(uiLocale(), 'en-US')
  assert.equal(t('nav.home'), 'Home')
  assert.equal(t('project.general'), 'Conversations')

  setLanguage('system', 'zh-CN')
  assert.equal(currentLang(), 'zh')
  assert.equal(uiLocale(), 'zh-CN')
  assert.equal(t('nav.home'), '主页')
  assert.equal(t('project.general'), '普通对话')

  setLanguage('system', 'en-GB')
  assert.equal(currentLang(), 'en')
  assert.equal(uiLocale(), 'en-US')
})

test('client stateful notices, receipts and project names update live on language switch', async (ctx) => {
  const { Client } = await import('../src/data/client.ts')
  ctx.after(() => setLanguage('zh'))
  let phase = 'completed'
  const c = new Client({
    async call(cmd: any) {
      if (cmd.op === 'list') return { devices: [{ device: 'd1', name: 'Mac', pin: 'abc', relay: '' }] }
      if (cmd.op === 'open')
        return {
          handle: 'h1',
          snapshot: {
            agents: [
              {
                name: 'codex',
                available: true,
                capabilities: ['session.list', 'session.history', 'session.read', 'message.send'],
              },
            ],
          },
        }
      if (cmd.op === 'settings') throw new Error('storage')
      if (cmd.op === 'close') return {}
      if (cmd.type === 'session.list')
        return {
          type: 'session.snapshot',
          body: {
            agent: 'codex',
            projects: [],
            sessions: [{ id: 's1', project: '', title: 'Hello' }],
          },
        }
      if (cmd.type === 'session.history')
        return { type: 'session.page', body: { session_id: 's1', entries: [] } }
      if (cmd.type === 'session.read')
        return {
          type: 'message.delta',
          body: { session_id: 's1', turn_id: 't1', state: phase, step: 1, offset: 0, final: true, text: '' },
        }
      if (cmd.type === 'message.send') {
        phase = 'running'
        return { type: 'session.result', body: { accepted: false, code: 'turn_busy' } }
      }
      return {}
    },
  })
  ctx.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  await c.sync(r)
  r.draft = 'hi'
  await c.send(r)

  assert.equal(c.projectName(r), '普通对话')
  assert.equal(r.receipt, '当前轮次忙，消息未发送。草稿已保留。')

  c.change({ language: 'en' })
  await new Promise(setImmediate)
  assert.equal(c.projectName(r), 'Conversations')
  assert.equal(r.receipt, 'Turn in progress. Your message was not sent. Draft kept.')
  assert.equal(c.notice, 'This change is temporary.')

  c.change({ language: 'zh' })
  assert.equal(c.projectName(r), '普通对话')
  assert.equal(r.receipt, '当前轮次忙，消息未发送。草稿已保留。')
  assert.equal(c.notice, '设置仅在本次运行生效。')
})


test('bundled CLDR forms match catalog placeholders and inflect English counts', async () => {
  const { plurals } = await import('../src/locales/resources.ts')
  for (const lang of primaryLanguages) {
    const placeholders = (value: string) => (value.match(/\{\w+\}/g) ?? []).sort()
    for (const [name, value] of Object.entries(plurals[lang])) {
      const base = name.replace(/_(one|other)$/, '')
      assert.ok(isCopyKey(base))
      assert.ok(value.trim())
      assert.deepEqual(placeholders(value), placeholders(locales[lang].copy[base]))
    }
  }
  assert.equal(formatCopy('en', 'project.sessionCount', { count: 0 }), '0 sessions')
  assert.equal(formatCopy('en', 'project.sessionCount', { count: 1 }), '1 session')
  assert.equal(formatCopy('zh', 'project.sessionCount', { count: 2 }), '2 个会话')
  assert.equal(formatCopy('en', 'device.selectA11y', { name: '$t(nav.home) {name} & <x>' }),
    'Select $t(nav.home) {name} & <x>')
})

test('native language changes are reactive in system mode and do not override a manual choice', async (ctx) => {
  const { Client } = await import('../src/data/client.ts')
  const { i18n } = await import('../src/i18n.ts')
  const c = new Client({
    async call(cmd: any) {
      return cmd.op === 'list' ? { devices: [], settings: { language: 'system' } } : {}
    },
  })
  const changes: string[] = []
  const record = (lang: string) => { changes.push(lang) }
  setLanguage('zh')
  i18n.on('languageChanged', record)
  ctx.after(() => {
    i18n.off('languageChanged', record)
    c.dispose()
    setLanguage('zh')
  })
  c.setSystemLocale('en-AU')
  await c.start()
  assert.equal(t('nav.home'), 'Home')
  c.setSystemLocale('zh-Hant-TW')
  assert.equal(t('nav.home'), '主页')
  c.setSystemLocale('zh-CN')
  c.change({ language: 'zh' })
  c.setSystemLocale('en-CA')
  assert.equal(t('nav.home'), '主页')
  c.change({ language: 'system' })
  assert.equal(t('nav.home'), 'Home')
  assert.deepEqual(changes, ['en', 'zh', 'en'])
})

test('compact elapsed time, spoken relative labels and remaining time share rounding boundaries', async () => {
  const { ageLabel, expiryLabel, waitLabel, resetTimeFormats } = await import('../src/data/messageTime.ts')
  assert.equal(ageLabel(0, 59999, 'en-US'), 'Now')
  assert.equal(ageLabel(0, 60000, 'zh-CN'), '1m')
  assert.equal(ageLabel(0, 3600000, 'zh-CN'), '1h')
  assert.equal(ageLabel(0, 86400000, 'en-US'), '1d')
  assert.equal(ageLabel(0, 60000, 'en-US', true), '1 minute ago')
  assert.equal(ageLabel(0, 120000, 'en-US', true), '2 minutes ago')
  assert.equal(waitLabel(0, 0, 'zh-CN'), '已等 0s')
  assert.equal(waitLabel(0, 119999, 'en-US'), 'Waiting 1m')
  assert.equal(waitLabel(0, 3600000, 'en-US'), 'Waiting 1h')
  assert.equal(expiryLabel(0, 0, 'zh-CN'), '已失效')
  assert.equal(expiryLabel(1, 0, 'en-US'), '1s left')
  assert.equal(expiryLabel(60001, 0, 'en-US'), '2m left')
  resetTimeFormats()
  assert.equal(ageLabel(0, 60000, 'en-US', true), '1 minute ago')
})
