import assert from 'node:assert/strict'
import { test } from 'node:test'
import { parseAssistant } from '../src/data/markdown.ts'
import { codeRuns, fileLanguage, sourceRuns, type CodeRun } from '../src/data/syntax.ts'

const original = (runs: readonly CodeRun[]) => runs.map(({ text }) => text).join('')

test('fences keep whitespace and original clipboard text, including literal markup and emoji', () => {
  const text = 'const v = "<tag> &amp; 你好 👋"\n\n\t// 留下缩进  \nconsole.log(v, 42)'
  const [block] = parseAssistant('~~~TS title="hello"\n' + text + '\n~~~')
  assert.equal(block.kind, 'code')
  const runs = codeRuns(block.text, block.language)
  assert.equal(original(runs), text)
  for (const tone of ['keyword', 'string', 'comment', 'literal'])
    assert.ok(runs.some(run => run.tone === tone), tone)
  assert.equal(block.text, text)
  assert.ok(runs.some(r => r.tone === 'string' && r.text.includes('&amp;')))
})

test('language aliases highlight representative code and preserve embedded languages', () => {
  const samples = {
    'language-js': 'const x = 42',
    tsx: 'const heading = <Title name="Tapit" />',
    py: 'def greet(name):\n    return "Hello, " + name',
    golang: 'func add(a, b int) int { return a + b }',
    rs: 'fn main() { let x = 5; }',
    kt: 'fun main() = println("hello")',
    swift: 'let count = 4',
    sql: 'SELECT count(*) FROM messages',
    json: '{"ok":true,"count":35}',
    yml: 'enabled: true',
    css: '.item { color: red; }',
    html: '<script>const count = 8;</script>',
    'c++': 'int main() { return 0; }',
    cs: 'public static int Main() { return 1; }',
  }
  for (const [language, source] of Object.entries(samples)) {
    const runs = codeRuns(source, language)
    assert.equal(original(runs), source, language)
    assert.ok(runs.some(run => run.tone), language)
  }
  assert.ok(codeRuns(samples.html, 'html').some(r => r.text === 'const' && r.tone === 'keyword'))
})

test('shell steps and unified diffs retain command, string, removal and addition boundaries', () => {
  const command = 'git status && npm test | echo "git status" # git'
  const highlighted = codeRuns(command, 'console')
  assert.equal(original(highlighted), command)
  assert.deepEqual(highlighted.filter(r => r.tone && r.text === 'git').length, 1)
  assert.ok(highlighted.some(r => r.tone === 'string' && r.text.includes('git')))
  assert.ok(highlighted.some(r => r.tone === 'comment' && r.text.includes('git')))
  const patch = '@@ -1 +1 @@\n-old\n+new'
  for (const hint of ['patch', 'diff', '']) {
    const runs = codeRuns(patch, hint)
    assert.equal(original(runs), patch)
    assert.ok(runs.some(r => r.tone === 'del' && r.text === '-old'))
    assert.ok(runs.some(r => r.tone === 'add' && r.text === '+new'))
  }
})

test('numbered source rows keep multiline scopes, blank lines and line references intact', () => {
  assert.equal(fileLanguage('src/file.ts:10-14'), 'ts')
  assert.equal(fileLanguage('C:\\src\\Main.KT#L20-L22'), 'kt')
  assert.equal(fileLanguage('service/Dockerfile.dev'), 'dockerfile')
  assert.equal(fileLanguage('Makefile'), 'makefile')
  const lines = ['/* start', '', ' * continue', ' */', 'export const id = 5', '']
  const rows = sourceRuns(lines.map(text => ({ text })), 'src/main.ts#L12')
  assert.deepEqual(rows.map(original), lines)
  assert.equal(rows[2][0].tone, 'comment')
  assert.equal(rows[4][0].tone, 'keyword')
})

test('only infer a language for distinctive unlabelled blocks and respect explicit plain text', () => {
  const code = 'const x = 42'
  assert.ok(codeRuns(code).some(r => r.tone === 'keyword'))
  for (const label of ['txt', 'text', 'plaintext', 'unknown']) {
    assert.deepEqual(codeRuns(code, label), [{ text: code }])
  }
  for (const text of ['', '/Users/example/project', 'some text', '输出结果：成功']) {
    assert.deepEqual(codeRuns(text), [{ text }])
  }
})

test('large generated input bounds the number of native spans without dropping content', () => {
  const text = 'const i = 2;\n'.repeat(1000)
  const runs = codeRuns(text, 'ts')
  assert.ok(runs.length > 1 && runs.length <= 1025)
  assert.equal(original(runs), text)
  const long = text.repeat(6)
  assert.deepEqual(codeRuns(long, 'ts'), [{ text: long }])
})
