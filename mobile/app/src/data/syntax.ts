import core from 'highlight.js/lib/core'
import type { Emitter, LanguageFn } from 'highlight.js'
import bash from 'highlight.js/lib/languages/bash'
import c from 'highlight.js/lib/languages/c'
import cpp from 'highlight.js/lib/languages/cpp'
import csharp from 'highlight.js/lib/languages/csharp'
import css from 'highlight.js/lib/languages/css'
import dart from 'highlight.js/lib/languages/dart'
import diff from 'highlight.js/lib/languages/diff'
import dockerfile from 'highlight.js/lib/languages/dockerfile'
import go from 'highlight.js/lib/languages/go'
import graphql from 'highlight.js/lib/languages/graphql'
import ini from 'highlight.js/lib/languages/ini'
import java from 'highlight.js/lib/languages/java'
import javascript from 'highlight.js/lib/languages/javascript'
import json from 'highlight.js/lib/languages/json'
import kotlin from 'highlight.js/lib/languages/kotlin'
import lua from 'highlight.js/lib/languages/lua'
import makefile from 'highlight.js/lib/languages/makefile'
import markdown from 'highlight.js/lib/languages/markdown'
import nginx from 'highlight.js/lib/languages/nginx'
import objectivec from 'highlight.js/lib/languages/objectivec'
import php from 'highlight.js/lib/languages/php'
import powershell from 'highlight.js/lib/languages/powershell'
import protobuf from 'highlight.js/lib/languages/protobuf'
import python from 'highlight.js/lib/languages/python'
import ruby from 'highlight.js/lib/languages/ruby'
import rust from 'highlight.js/lib/languages/rust'
import scss from 'highlight.js/lib/languages/scss'
import sql from 'highlight.js/lib/languages/sql'
import swift from 'highlight.js/lib/languages/swift'
import typescript from 'highlight.js/lib/languages/typescript'
import xml from 'highlight.js/lib/languages/xml'
import yaml from 'highlight.js/lib/languages/yaml'

export type Tone = 'keyword' | 'type' | 'function' | 'property' | 'string' | 'literal' | 'comment' | 'add' | 'del'
export type CodeRun = { text: string; tone?: Tone }

function colorOf(scope: string): Tone | undefined {
  switch (scope.split('.')[0]) {
    case 'keyword': case 'name': case 'selector-tag': case 'meta': case 'section': return 'keyword'
    case 'type': case 'class': case 'built_in': return 'type'
    case 'title': return scope.includes('class') ? 'type' : 'function'
    case 'attr': case 'attribute': case 'property': case 'variable': case 'selector-class': return 'property'
    case 'string': case 'regexp': case 'char': case 'code': case 'link': return 'string'
    case 'number': case 'literal': case 'symbol': case 'bullet': return 'literal'
    case 'comment': case 'quote': case 'doctag': return 'comment'
    case 'addition': return 'add'
    case 'deletion': return 'del'
  }
}

// Consume the lexer callbacks directly. No intermediate markup or HTML
// decoding, even for literal tags, entities or embedded script fragments.
class NativeEmitter implements Emitter {
  readonly runs: CodeRun[] = []
  private scopes: (Tone | undefined)[] = []

  openNode(scope: string) {
    this.scopes.push(scope === 'subst' ? undefined : colorOf(scope) ?? this.scopes.at(-1))
  }
  closeNode() { this.scopes.pop() }
  startScope(scope: string) { this.openNode(scope) }
  endScope() { this.closeNode() }
  addText(text: string) { this.append(text, this.scopes.at(-1)) }
  __addSublanguage(other: Emitter) {
    if (other instanceof NativeEmitter)
      for (const run of other.runs) this.append(run.text, run.tone)
  }
  finalize() { this.scopes.length = 0 }
  toHTML() { return '' }

  private append(text: string, tone?: Tone) {
    if (!text) return
    // Bound native spans for generated/minified code. Always keep all text.
    if (this.runs.length >= 1024) tone = undefined
    const last = this.runs.at(-1)
    if (last && last.tone === tone) last.text += text
    else this.runs.push({ text, tone })
  }
}

// Bash includes shell builtins and coreutils. Color the development commands
// used in terminal steps too, without tokenizing quoted strings or comments.
const terminal: LanguageFn = hl => {
  const language = bash(hl)
  const words = language.keywords
  if (words && typeof words === 'object' && !Array.isArray(words) && Array.isArray(words.built_in))
    words.built_in.push('git', 'npm', 'pnpm', 'yarn', 'npx', 'bun', 'node', 'python', 'python3',
      'go', 'cargo', 'make', 'curl', 'docker', 'kubectl', 'adb', 'rg', 'jq')
  return language
}

function createLexer() {
  const hl = core.newInstance()
  hl.configure({ __emitter: NativeEmitter })
  for (const [name, language] of Object.entries({
    bash: terminal, c, cpp, csharp, css, dart, diff, dockerfile, go, graphql, ini, java, javascript, json,
    kotlin, lua, makefile, markdown, nginx, objectivec, php, powershell, protobuf, python, ruby,
    rust, scss, sql, swift, typescript, xml, yaml,
  })) hl.registerLanguage(name, language)
  const aliases = {
    bash: ['shell', 'shellscript', 'console', 'sh', 'zsh'], cpp: ['cc', 'h', 'hpp', 'c++'],
    csharp: ['cs', 'c#'], diff: ['patch'], go: ['golang'], ini: ['toml'], javascript: ['js', 'jsx', 'mjs', 'cjs'],
    json: ['jsonl', 'jsonc'], kotlin: ['kt', 'kts'], markdown: ['md', 'mdx'], objectivec: ['m', 'mm'],
    powershell: ['ps1', 'pwsh'], protobuf: ['proto'], python: ['py'], ruby: ['rb'], rust: ['rs'],
    sql: ['mysql', 'postgresql', 'pgsql', 'sqlite'], typescript: ['ts', 'tsx', 'cts', 'mts'],
    xml: ['html', 'htm', 'vue', 'svg', 'svelte'], yaml: ['yml'],
  }
  for (const [languageName, names] of Object.entries(aliases)) hl.registerAliases(names, { languageName })
  return hl
}

let lexer: ReturnType<typeof createLexer> | undefined

// Prefer the explicit fence or filename. Only infer a language for unlabelled
// blocks with distinctive syntax, avoiding a full auto-detect pass per frame.
function infer(text: string) {
  const sample = text.slice(0, 512).trimStart()
  if (/^(?:diff --git |@@ -\d|--- .+\n\+\+\+ )/.test(sample)) return 'diff'
  if (/^(?:\{\s*"|\[\s*\{)/.test(sample)) return 'json'
  if (/^(?:#!.*\bpython|(?:async )?def \w+\(|from [\w.]+ import |print\()/.test(sample)) return 'python'
  if (/^(?:#!.*\b(?:ba|z)?sh|\$ |(?:git|npm|pnpm|yarn|echo|curl|docker|kubectl|go) )/.test(sample)) return 'bash'
  if (/^(?:package \w+\s|func \w+\()/.test(sample)) return 'go'
  if (/^(?:pub )?fn \w+\(/.test(sample)) return 'rust'
  if (/^(?:export |const |let |var |(?:async )?function |interface |import .+ from |console\.)/.test(sample)) return 'typescript'
  if (/^(?:<!doctype html|<\?xml|<[a-z][\w-]*[ >])/i.test(sample)) return 'xml'
  if (/^(?:select .+ from |insert into |create table |update \w+ set )/i.test(sample)) return 'sql'
  return ''
}

export function fileLanguage(path: string) {
  const name = path.split(/[\r\n#]/, 1)[0].trim().replace(/:\d+(?:-\d+)?$/, '').split(/[/\\]/).at(-1)!.toLowerCase()
  if (/^(?:dockerfile|makefile)(?:\.|$)/.test(name)) return name.split('.')[0]
  return name.includes('.') ? name.split('.').at(-1)! : ''
}

export function codeRuns(text: string, hint = ''): CodeRun[] {
  const plain = [{ text }]
  const language = hint.trim().toLowerCase().replace(/^language-/, '') || infer(text)
  if (!language || !text || text.length > 65536) return plain
  try {
    const hl = lexer ??= createLexer()
    if (!hl.getLanguage(language)) return plain
    const { _emitter, errorRaised } = hl.highlight(text, { language, ignoreIllegals: true })
    if (errorRaised || !(_emitter instanceof NativeEmitter)) return plain
    const runs = _emitter.runs
    return runs.map(r => r.text).join('') === text ? runs : plain
  } catch {
    return plain
  }
}

// Parse a source window once so multiline comments and strings retain their
// color across numbered rows. Keep blank lines and their indices intact.
export function sourceRuns(lines: readonly { text: string }[], path: string) {
  const rows: CodeRun[][] = [[]]
  for (const run of codeRuns(lines.map(line => line.text).join('\n'), fileLanguage(path))) {
    run.text.split('\n').forEach((text, i) => {
      if (i) rows.push([])
      if (text) rows.at(-1)!.push({ text, tone: run.tone })
    })
  }
  return rows
}
