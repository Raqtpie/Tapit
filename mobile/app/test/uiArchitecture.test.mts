import assert from 'node:assert/strict'
import { test } from 'node:test'
import { refKey, type Client, type Entry, type Room } from '../src/data/client.ts'
import { details, type Approval } from '../src/data/approval.ts'
import { setLanguage, t } from '../src/i18n.ts'
import { approvalState, scopeOffers } from '../src/ui/approvalPresentation.ts'
import { CopyFeedback } from '../src/ui/chatInteraction.ts'
import { latestAssistant } from '../src/ui/conversationPreview.ts'
import { displayRoute, modelInfo } from '../src/ui/modelPresentation.ts'

const command = 'tool  --target "sample folder"'
const prefix = '[ "tool", "--target" ]'
const card: Approval = {
  session_id: 's', instance_id: 'i', turn_id: 't', call_id: 'c', approval_id: 'a',
  expires_at_ms: 0, host_managed: true,
  details: {
    operation: 'command', target_kind: 'project', target: 'Demo', content: command,
    negative: 'decline', allow_session: true, persistent_scope: 'user', persistent_rule: prefix,
  },
}

test('an approval retains its UI key across polls but never across another room or request identity', () => {
  const r = { key: 'A' } as Room
  const key = refKey(r, card)
  assert.equal(refKey(r, structuredClone(card)), key)
  assert.notEqual(refKey({ ...r, key: 'B' }, card), key)
  for (const field of ['session_id', 'turn_id', 'instance_id', 'call_id', 'approval_id']) {
    assert.notEqual(refKey(r, { ...card, [field]: 'other' }), key)
  }
})

test('unsupported, busy, expired and previously answered approvals have different states', () => {
  const r = { key: 'A' } as Room
  let blocked = false
  const c = {
    capability: () => true, canDecide: () => false, approvalBlocked: () => blocked,
  } as unknown as Client
  const state = (q = card) => approvalState({ c, r, q }, details(q), 2000)
  assert.equal(state(), 'desktop')
  blocked = true
  assert.equal(state(), 'duplicate')
  r.action = 'approval.decision'
  assert.equal(state(), 'busy')
  r.action = ''
  r.uncertain = true
  assert.equal(state(), 'busy')
  assert.equal(state({ ...card, host_managed: false, expires_at_ms: 1000 }), 'expired')
})

test('Codex shows the original command for both scopes and the exact prefix only for persistent authorization', ctx => {
  ctx.after(() => setLanguage('zh'))
  const c = { canOfferSession: () => true, canOfferPersistent: () => true } as unknown as Client
  const r = { agent: 'codex' } as Room
  for (const language of ['en', 'zh'] as const) {
    setLanguage(language)
    const [session, persistent] = scopeOffers({ c, r, q: card }, details(card)!, t)
    assert.equal(session.choice, 'session')
    assert.equal(session.command, command)
    assert.equal(session.rule, undefined)
    assert.equal(persistent.choice, 'persistent')
    assert.equal(persistent.command, command)
    assert.equal(persistent.rule, prefix)
    assert.equal(persistent.ruleLabel, t('approval.ruleUserPrefix'))
    const network = { ...card, details: {
      operation: 'network', target_kind: 'host', target: 'example.invalid', network_protocol: 'https',
      content: '', allow_session: true, negative: 'decline',
    } }
    const [host] = scopeOffers({ c, r, q: network }, details(network)!, t)
    assert.equal(host.target, 'https · example.invalid')
    assert.equal(host.command, undefined)
  }
})

test('the model label does not scan history or present a CLI slider suggestion as a selected effort', ctx => {
  ctx.after(() => setLanguage('zh'))
  const r = { agent: 'cc', get history() { throw Error('model rendering read history') } } as Room
  let selected: { model: string; effort: string } | undefined
  const c = {
    isCLI: () => true,
    availableModels: () => [{ id: 'm', name: 'Example', efforts: ['low', 'medium', 'high'] }],
    selectedModel: () => selected,
  } as unknown as Client
  for (const language of ['en', 'zh'] as const) {
    setLanguage(language)
    selected = undefined
    assert.equal(modelInfo(c, r).label, t('model.cliDefaults'))
    selected = { model: 'm', effort: '' }
    assert.equal(modelInfo(c, r).label, 'Example · ' + t('model.default'))
    selected.effort = 'high'
    assert.equal(modelInfo(c, r).label, 'Example · High')
  }
})

test('message previews inspect just the needed suffix and preserve insertion order', () => {
  const history: Entry[] = [
    { role: 'user', step: 1, text: 'old' },
    { role: 'assistant', step: 2, text: 'reply', model: 'first' },
    { role: 'assistant', step: 3, text: '   ', model: 'last' },
    { role: 'user', step: 4, text: 'pending' },
  ]
  const tail = new Proxy(Object.freeze(history), {
    get(target, key) {
      if (key === '0' || key === Symbol.iterator) throw Error('unnecessary history traversal')
      return Reflect.get(target, key)
    },
  })
  assert.equal(latestAssistant(tail, 'model'), history[2])
  assert.equal(latestAssistant(tail, 'text'), history[1])
  assert.equal(latestAssistant([], 'model'), undefined)
})

test('copy feedback ignores late results and clears pending timers on unmount', async ctx => {
  ctx.mock.timers.enable({ apis: ['setTimeout'] })
  const feedback = new CopyFeedback()
  const states: boolean[] = []
  const show = (copied: boolean) => { states.push(copied) }
  const late = Promise.withResolvers<void>()
  const first = feedback.copy(() => late.promise, show)
  await feedback.copy(async () => {}, show)
  ctx.mock.timers.tick(1000)
  await feedback.copy(async () => {}, show)
  late.reject(Error('superseded'))
  await first
  ctx.mock.timers.tick(1499)
  assert.deepEqual(states, [true, true])
  ctx.mock.timers.tick(1)
  assert.deepEqual(states, [true, true, false])
  await feedback.copy(async () => {}, show)
  feedback.cancel()
  ctx.mock.timers.tick(1500)
  const afterUnmount = feedback.copy(async () => {}, show)
  feedback.cancel()
  await afterUnmount
  assert.deepEqual(states, [true, true, false, true])
})

test('CC distinguishes Magpie providers while preserving the tier on the composer', () => {
  const alias = 'mythos-magpie-1234567890[1m]'
  const name = 'GPT-6.2 Astra · routing group'
  assert.deepEqual(displayRoute('cc', alias, name), { name: 'GPT-6.2 Astra', provider: 'routing group' })
  assert.deepEqual(displayRoute('cc', 'magpie-1234567890.anthropic.claude-opus-5-5[1m]', 'Claude Opus 5.5 · WorkBuddy'),
    { name: 'Claude Opus 5.5', provider: 'WorkBuddy' })
  assert.deepEqual(displayRoute('cc', 'workbuddy/claude-opus-5-5[1m]', 'Claude Opus 5.5 · WorkBuddy'),
    { name: 'Claude Opus 5.5', provider: 'WorkBuddy' })
  assert.equal(displayRoute('cc', 'custom', name).name, name)
  const c = {
    availableModels: () => [{ id: alias, name, efforts: ['low', 'medium', 'high', 'xhigh'] }],
    selectedModel: () => ({ model: alias, effort: 'xhigh' }),
  } as unknown as Client
  assert.equal(modelInfo(c, {agent:'cc'} as Room).label, '6.2 Astra · Extra High')
})

test('Codex keeps its native routing key and displays a space after the GPT version', () => {
  assert.equal(displayRoute('codex', 'gpt-6.3-astra', 'GPT-6.3-Astra').name, 'GPT-6.3 Astra')
  assert.equal(displayRoute('cc', 'gpt-6.3-astra', 'GPT-6.3-Astra').name, 'GPT-6.3-Astra')
  assert.equal(displayRoute('codex', 'gpt-6.3-astra', 'GPT-6.3 Astra').name, 'GPT-6.3 Astra')
})
