import { test, type TestContext } from 'node:test'
import assert from 'node:assert/strict'
import { Client, details, type Approval, type ApprovalChoice } from '../src/data/client.ts'
import { permitsApproval, ref } from '../src/data/approval.ts'

type Card = NonNullable<Approval['details']>
const capabilities = ['session.list', 'session.history', 'session.read', 'approval.decision',
  'approval.scopes', 'approval.host-lifetime', 'approval.details', 'approval.changes', 'approval.session-choice']
const choices: ApprovalChoice[] = ['once', 'deny', 'directory_session', 'session', 'persistent']
const base = { session_id: 'chat', turn_id: 't1', call_id: 'job', instance_id: 'app',
  approval_id: 'card', expires_at_ms: 0, host_managed: true }
const command: Card = { operation: 'command', target_kind: 'project', target: 'Example',
  negative: 'decline', content: 'echo sample' }
const cc: Card = { ...command, allow_session: true, session_rule: 'Bash(echo sample)',
  persistent_rule: 'Bash(echo sample)', persistent_scope: 'project' }
const agy: Card = { ...command, content: '/usr/bin/printf sample', outside_sandbox: true, allow_session: true,
  session_rule: '/usr/bin/printf' }
const codex: Card = { ...command, allow_session: true, outside_sandbox: true,
  persistent_argv: ['echo','sample'], persistent_scope: 'user' }
const web: Card = { operation: 'web_fetch', target_kind: 'host', target: 'example.invalid',
  content: '', network_protocol: 'https', negative: 'cancel', persistent_scope: 'project',
  persistent_rule: 'WebFetch(domain:example.invalid)' }
const root = '/private/tmp/示例'
const read: Card = { operation: 'read', target_kind: 'file', target: root + '/file.txt',
  content: '', negative: 'decline', directory_access: 'read', session_directory: root }
const savedRead: Card = { ...read, persistent_scope: 'user', persistent_rule: 'read_file(' + read.target + ')' }
const write: Card = { ...read, operation: 'overwrite', content: 'new', directory_access: 'write' }
const directory: Card = { operation: 'directory_read', target_kind: 'directory',
  target: root, content: '', negative: 'decline', allow_session: true }

function offers(agent: string, card: Card, caps = capabilities) {
  const q = { ...base, details: card }
  return choices.filter(choice => permitsApproval(q, agent, caps, choice))
}

async function mobile(t: TestContext, name: string, caps = capabilities) {
  const agents = [{ name, available: true, capabilities: [...caps] }]
  const reads: any[] = [], writes: any[] = []
  let current: Approval
  const c = new Client({ async call({ op, type, body }) {
    if (op === 'list') return { devices: [{ device: 'phone', name: 'Offline' }] }
    if (op === 'open') return { handle: 'memory', snapshot: { agents } }
    if (op !== 'request') return {}
    if (type === 'session.list') return { type: 'session.snapshot', body: {
      agent: name, projects: [{id: 'p', name: 'Example'}],
      sessions: [{id: base.session_id, project: 'p', title: 'Sample'}],
    } }
    if (type === 'session.history') return { type: 'session.page', body: { session_id: base.session_id, entries: [] } }
    if (type === 'session.read') {
      reads.push(body)
      return { type: 'approval.request', body: structuredClone(current) }
    }
    writes.push({ type, body })
    return { type: 'session.result', body: { accepted: true, code: 'submitted' } }
  } })
  t.after(() => c.dispose())
  await c.start()
  const r = c.all[0]
  c.active = r
  async function show(card: Card, extra: Partial<Approval> = {}) {
    current = { ...base, details: card, ...extra }
    await c.read(r)
    return r.pending!
  }
  return { c, r, reads, writes, show }
}

test('approval.scopes is projected at handshake, not requested per session read', async t => {
  for (const agent of ['cc','agy','codex']) {
    for (const scoped of [false,true]) for (const session of [false,true]) {
      const caps = capabilities.filter(x => (scoped || x !== 'approval.scopes') && (session || x !== 'approval.session-choice'))
      const {show,reads} = await mobile(t, agent, caps)
      await show(command)
      assert.equal(reads.length, 1)
      const req = reads[0]
      assert.deepEqual(req,{session_id:base.session_id,turn_id:'',step:-1,offset:0})
    }
  }
})

test('command rules preserve the exact host text, sandbox state and independent choices', () => {
  for (const [agent,card] of [['cc',cc],['agy',agy],['codex',codex]] as const) {
    const d = details({ ...base, details: card })!
    assert.equal(d.content, card.content)
    assert.equal(d.sessionRule, card.session_rule)
    assert.equal(d.persistentRule, card.persistent_argv ? JSON.stringify(card.persistent_argv) : card.persistent_rule)
    assert.equal(d.persistentScope, card.persistent_scope)
    assert.equal(!!d.outsideSandbox, !!card.outside_sandbox)
    assert.deepEqual(offers(agent, card), agent === 'agy' ? ['once','deny','session'] : ['once','deny','session','persistent'])
    assert.ok(!offers(agent,card,capabilities.filter(x=>x!=='approval.session-choice')).includes('session'))
    assert.deepEqual(offers(agent, { ...card, persistent_scope: undefined, persistent_rule: undefined, persistent_argv: undefined }),
      ['once','deny','session'])
    assert.deepEqual(offers(agent, { ...card, allow_session: undefined, session_rule: undefined }),
      agent === 'agy' ? ['once','deny'] : ['once','deny','persistent'])
    assert.deepEqual(offers(agent, { ...command, outside_sandbox: true }), ['once','deny'])
  }
  assert.deepEqual(offers('codex', command), ['once','deny'])
  assert.deepEqual(offers('codex', { ...command, allow_session: true },
    ['approval.details','approval.session-choice']), ['once','deny','session'])
})

test('directory, file and web approvals expose only the exact operation and matching agent', () => {
  for (const operation of ['directory_read','directory_write']) {
    const card = { ...directory, operation }
    assert.equal(details({ ...base, details: card })?.path, root)
    assert.deepEqual(offers('codex', card), ['once','deny','session'])
    for (const agent of ['cc','agy']) assert.deepEqual(offers(agent, card), [])
  }
  for (const operation of ['read','create','overwrite','replace']) {
    const card = operation === 'read' ? read : { ...write, operation }
    const d = details({ ...base, details: card })!
    assert.equal(d.directoryAccess, operation === 'read' ? 'read' : 'write')
    assert.equal(d.path, card.target)
    assert.equal(d.sessionDirectory, root)
    assert.deepEqual(offers('cc', card), ['once','deny','directory_session'])
    assert.deepEqual(offers('agy', card), ['create','read'].includes(operation) ? ['once','deny','directory_session'] : [])
    assert.deepEqual(offers('codex', card), [])
  }
  assert.deepEqual(offers('cc', { ...write, operation:'replace' }, capabilities.filter(x=>x!=='approval.changes')), [])
  for (const network_protocol of ['http','https']) {
    const card = { ...web, network_protocol }
    assert.equal(details({ ...base, details: card })?.path, network_protocol + ' · example.invalid')
    assert.deepEqual(offers('cc', card), ['once','deny','persistent'])
    assert.deepEqual(offers('cc', { ...card, persistent_scope:undefined, persistent_rule:undefined }), ['once','deny'])
    for (const agent of ['agy','codex']) assert.deepEqual(offers(agent, card), [])
  }
})

test('AGY always-read is a fixed user rule for precisely the displayed file', () => {
  assert.deepEqual(offers('agy',savedRead), ['once','deny','directory_session','persistent'])
  assert.equal(details({ ...base, details:savedRead })?.persistentRule,savedRead.persistent_rule)
  assert.deepEqual(offers('cc',savedRead), [])
  assert.deepEqual(offers('codex',savedRead), [])
  assert.deepEqual(offers('agy',savedRead,[...capabilities,'approval.read-parents']), [])
  for (const change of [
    {persistent_scope:'project'}, {negative:'cancel'}, {persistent_rule:undefined}, {persistent_scope:undefined},
    {persistent_rule:'read_file(' + root + ')'}, {persistent_rule:'read_file(' + root + '/other.txt)'},
    {persistent_rule:'write_file(' + read.target + ')'}, {operation:'create',directory_access:'write'},
  ] as Partial<Card>[]) assert.deepEqual(offers('agy',{ ...savedRead,...change }), [])
  for (const path of ['/tmp/some*/a.txt', '/tmp/directory(a)/a.txt', '/tmp/f/file.go', '/tmp/f/../file.txt']) {
    assert.deepEqual(offers('agy',{...savedRead, target:path, session_directory:path.slice(0,path.lastIndexOf('/')),
      persistent_rule:'read_file(' + path + ')' }), [])
  }
})

test('scoped requests need a live host, negotiated details and intact field pairs', () => {
  for (const [agent,card] of [['cc',cc],['agy',agy],['codex',codex],['cc',web],
    ['codex',directory],['agy',read],['agy',savedRead],['cc',write]] as const) {
    for (const omit of ['approval.scopes','approval.details','approval.host-lifetime']) {
      assert.deepEqual(offers(agent, card, capabilities.filter(x=>x!==omit)), [])
    }
    const q = { ...base, details: card }
    for (const invalid of [{host_managed:false},{host_managed:undefined},{expires_at_ms:123},
      {host_managed:false,expires_at_ms:Date.now()+60000},{summary:'{}'}])
      assert.equal(details({ ...q, ...invalid }), null)
    for (const invalid of [{negative:'allow'}, {target_kind:'unknown'}, {changes:[]}, {target:'a\u202Eb'}])
      assert.equal(details({ ...q, details:{ ...card, ...invalid } }), null)
    assert.equal(permitsApproval(q, agent, capabilities, 'unexpected' as ApprovalChoice), false)
    assert.equal(permitsApproval({ ...q, instance_id:'' }, agent, capabilities, 'once'), false)
  }
})

test('malformed, crossed and oversized command rules cannot be submitted', () => {
  for (const extra of [
    {allow_session:false}, {session_rule:undefined}, {persistent_scope:'user'}, {persistent_rule:undefined},
    {persistent_scope:undefined}, {persistent_rule:'Bash(echo other)'}, {session_rule:'Bash(echo other)'},
    {outside_sandbox:'true'}, {directory_access:'write'}, {network_protocol:'http'}, {session_directory:root},
    ...['', ' ', 'Bash(\t)', 'Bash(\u2028)', 'Bash(\u200B)', 'Bash(\r)', 'Bash(\u2069)', '汉'.repeat(342)]
      .map(session_rule=>({session_rule})),
  ]) assert.deepEqual(offers('cc', { ...cc, ...extra } as Card), [])
  for (const persistent_argv of [[],null,[1],{},[null],[''],['a\nb'],['a\u2069b'],['arg '],
    '["echo","sample"]', ['x',[]], Array(65).fill('x'), ['a'.repeat(1023),'bc']]) {
    assert.deepEqual(offers('codex', { ...codex, persistent_argv } as Card), [])
  }
  assert.deepEqual(offers('codex', { ...codex, persistent_rule:'["echo","sample"]' }), [])
  assert.deepEqual(offers('codex', { ...codex, persistent_argv:undefined, persistent_rule:'["echo","sample"]' }), [])
  assert.deepEqual(offers('cc', codex), [])
  assert.deepEqual(offers('agy', codex), [])
  const exactArgv = { ...codex, persistent_argv: ['a'.repeat(1023),'b'] }
  assert.ok(offers('codex', exactArgv).includes('persistent'))
  assert.deepEqual(offers('codex', { ...codex, persistent_scope:'project' }), [])
  assert.deepEqual(offers('codex', { ...codex, session_rule:'echo' }), [])
  assert.deepEqual(offers('agy', { ...agy, session_rule:undefined }), [])
  const exact = 'a'.repeat(1024)
  assert.ok(offers('agy', { ...agy, content:exact, session_rule:exact }).includes('session'))
  assert.deepEqual(offers('agy', { ...agy, content:exact+'a', session_rule:exact+'a' }), [])
})

test('AGY checks the desktop command prefix and never converts its saved file read into a command scope', () => {
  for (const prefix of ['/usr/bin/printf', '/usr/bin/printf sample', 'go test ./...', 'tool_v2 --flag X+Y']) {
    assert.deepEqual(offers('agy', { ...agy, session_rule: prefix, content: prefix + ' more' }), ['once','deny','session'])
  }
  for (const extra of [
    {session_rule:'/usr/bin/print'}, {session_rule:'printf'}, {session_rule:'Bash(/usr/bin/printf sample)'},
    {session_rule:'a  b',content:'a  b'}, {session_rule:'a*',content:'a* b'}, {allow_session:false},
    {content:'/usr/bin/printf ' + 'a'.repeat(5000)}, {negative:'cancel'},
    {persistent_rule:agy.session_rule,persistent_scope:'user'},
    {persistent_rule:agy.session_rule,persistent_scope:'project'},
  ] as Partial<Card>[]) assert.deepEqual(offers('agy', { ...agy,...extra }), [])
})

test('non-persistent scopes accept the host filename without special-casing source code extensions', () => {
  for (const name of ['main.go','中文 文件.ts','Makefile','a.b.c','资料.json']) {
    const target = root + '/' + name
    for (const agent of ['agy', 'cc']) {
      assert.deepEqual(offers(agent,{ ...read, target }), ['once','deny','directory_session'])
    }
    assert.deepEqual(offers('cc',{ ...write, target }), ['once','deny','directory_session'])
    assert.deepEqual(offers('agy',{ ...savedRead, target, persistent_rule:'read_file(' + target + ')' }), [])
  }
})

test('file and web cards reject ambiguous paths, mismatched suggestions and cross-operation fields', () => {
  const invalidPath = ['/', '/tmp', 'relative', '/tmp/.hidden', '/tmp/../root', '/tmp/test/', '/tmp//test',
    '/tmp/empty ', '/tmp/a\\b', '/tmp/a:b', '/tmp/name\n', '/tmp/'+'汉'.repeat(342)]
  for (const target of invalidPath) {
    assert.deepEqual(offers('codex', { ...directory, target }), [])
    assert.deepEqual(offers('agy', { ...read, session_directory:target, target:target+'/file.txt' }), [])
  }
  for (const extra of [
    { content:'extra' }, { allow_session:false }, { session_directory:root }, { negative:'cancel' },
    { directory_access:'read' }, { outside_sandbox:true }, { persistent_scope:'user',persistent_rule:'x' },
  ]) assert.deepEqual(offers('codex', { ...directory, ...extra } as Card), [])
  for (const extra of [
    { content:'extra' }, { session_directory:undefined }, { directory_access:undefined },
    { target:root+'/sub/file.txt' }, { target:root+'-other/file.txt' }, { target:root+'/.hidden' },
    { target:'file.txt' }, { directory_access:'write' }, { outside_sandbox:true },
    { allow_session:true }, { network_protocol:'https' },
  ]) assert.deepEqual(offers('cc', { ...read, ...extra } as Card), [])
  for (const target of ['*','*.site.invalid','user@site.invalid','site.invalid:80','site.invalid/a',
    'site.invalid?foo', 'site.invalid.', '-site.invalid', 'site..invalid', '127.0.0.1', '::1', 'a\n.invalid']) {
    assert.deepEqual(offers('cc', { ...web, target, persistent_scope:undefined, persistent_rule:undefined }), [])
  }
  for (const extra of [
    { persistent_scope:'user' }, { persistent_rule:'WebFetch(domain:other.invalid)' }, { allow_session:true },
    {network_protocol:'socks5Tcp'}, {outside_sandbox:true}, {session_directory:root}, {content:'payload'},
  ]) assert.deepEqual(offers('cc', { ...web, ...extra } as Card), [])
})

test('submit sends only the five-part reference and an offered choice, never a rule, host or path', async t => {
  for (const [agent,card] of [['cc',cc],['agy',agy],['codex',codex],['cc',web],
    ['codex',directory],['agy',read],['agy',savedRead],['cc',write]] as const) {
    const {c,r,show,writes} = await mobile(t, agent)
    const options = offers(agent,card)
    for (const choice of choices) {
      const q = await show(card, { approval_id:'case-'+choice })
      assert.equal(c.canOfferDirectory(r,q), options.includes('directory_session'))
      assert.equal(c.canOfferSession(r,q), options.includes('session'))
      assert.equal(c.canOfferPersistent(r,q), options.includes('persistent'))
      const previous = writes.length
      await Promise.all([c.decide(r,q,choice), c.decide(r,q,choice)])
      if (options.includes(choice)) {
        assert.equal(writes.length, previous+1)
        assert.deepEqual(writes.at(-1), { type:'approval.decision', body:{ ...ref(q), choice } })
      } else assert.equal(writes.length, previous)
    }
  }
})

test('parent selection is relative to the active offer and sends one integer, never a path', async t => {
  for (const agent of ['cc','agy']) for (const access of ['read','write']) {
    const caps = [...capabilities,'approval.' + access + '-parents']
    const { c,r,show,writes } = await mobile(t,agent,caps)
    const card: Card = access === 'read' ? read : { ...write, operation:'create' }
    const q = await show({ ...card, target:root + '/代码.go' })
    assert.equal(c.directoryAt(r,q,0), root)
    assert.equal(c.directoryAt(r,q,1), '/private/tmp')
    for (const n of [-1, 1.5, Infinity, NaN, 65536]) {
      assert.equal(c.directoryAt(r,q,n),undefined)
      await c.decide(r,q,'directory_session',n)
    }
    await c.decide(r,q,'once',1)
    assert.deepEqual(writes, [])
    await Promise.all([c.decide(r,q,'directory_session',1),c.decide(r,q,'directory_session',1)])
    assert.deepEqual(writes,[{type:'approval.decision',body:{...ref(q),choice:'directory_session',directory_levels:1}}])
  }
})

test('old, mismatched or revoked parent capabilities cannot change the native offer', async t => {
  for (const agent of ['cc','agy','codex']) {
    const {c,r,show,writes} = await mobile(t,agent,[...capabilities,'approval.write-parents'])
    const q = await show(agent === 'codex' ? directory : read)
    assert.equal(c.directoryAt(r,q,1),undefined)
    await c.decide(r,q,'directory_session',1)
    const group = c.group(agent)!
    group.capabilities.push('approval.read-parents')
    assert.equal(c.directoryAt(r,q,1), agent === 'codex' ? undefined : '/private/tmp')
    const current = await show(agent === 'codex' ? directory : read, {approval_id:'replaced'})
    await c.decide(r,q,'directory_session',1)
    group.capabilities = [...capabilities]
    await c.decide(r,current,'directory_session',1)
    assert.deepEqual(writes,[])
  }
})

test('a changed card, revoked capability, old connection or missing offer closes delayed confirmations', async t => {
  const {c,r,show,writes} = await mobile(t, 'cc')
  const old = await show(cc)
  const replacement = await show({ ...cc, persistent_rule:undefined, persistent_scope:undefined })
  await c.decide(r,old,'persistent')
  await c.decide(r,replacement,'persistent')
  const next = await show(cc, {instance_id:'new'})
  await c.connect()
  await c.decide(r,next,'persistent')
  const q = r.pending!
  assert.ok(c.canOfferPersistent(r,q))
  await c.decide(r,q,undefined as unknown as ApprovalChoice)
  await c.decide(r,q,'unknown' as ApprovalChoice)
  const g = c.group('cc')!
  g.capabilities = g.capabilities.filter(x=>x!=='approval.scopes')
  await c.decide(r,q,'persistent')
  await c.decide(r,q,'once')
  assert.deepEqual(writes, [])
})

test('a fixed AGY directory uses the full file target and offers no parent selection', async t => {
  const card: Card = {...write, operation:'create',target:root + '/one.md',content:'new'}
  const {c,r,show,writes} = await mobile(t,'agy')
  for (const invalid of [{target:'one.md'}, {directory_access:undefined}, {target:root+'/sub/one.md'}]) {
    assert.deepEqual(offers('agy', {...card,...invalid}), [])
  }
  const q = await show(card)
  assert.equal(c.canOfferDirectory(r,q), true)
  assert.equal(c.directoryAt(r,q,0), root)
  assert.equal(c.directoryAt(r,q,1), undefined)
  await c.decide(r,q,'directory_session',1)
  assert.equal(writes.length,0)
  await c.decide(r,q,'directory_session')
  assert.deepEqual(writes,[{type:'approval.decision',body:{...ref(q),choice:'directory_session'}}])
})
