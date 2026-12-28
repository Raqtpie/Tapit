import MarkdownIt from 'markdown-it'

// Parse into native text and layout primitives. Keep image sources and raw
// HTML out of the opener. Only an explicit tap can follow a web link.
const parserOptions = {
  html: false,
  linkify: false,
  typographer: false,
  maxNesting: 18,
}
const md = new MarkdownIt(parserOptions)
md.linkify.set({ fuzzyLink: false, fuzzyEmail: false })

// markdown-it normalizes Unicode domains to ASCII. Require a host, exclude
// userinfo and keep the original path, query and fragment without decoding.
export function isWebLink(href: string) {
  const match = /^https?:\/\/([a-z0-9_-]+(?:\.[a-z0-9_-]+)*\.?)(?::(\d{1,5}))?(?:[/?#]|$)/i.exec(href)
  return !!match && (!match[2] || Number(match[2]) <= 65535) && !/[\\\s\u0000-\u001f\u007f]/.test(href)
}
function localLink(href: string) {
  const drive = /^[a-z]:(?:[\\/]|%5c)/i.test(href)
  return (drive || /^(?:file:\/\/)?\/(?!\/)/i.test(href) && !href.includes('\\')) && !/[\s\u0000-\u001f\u007f]/.test(href)
}
md.validateLink = href => isWebLink(href) || localLink(href)
type Token = ReturnType<typeof md.parse>[number]

export type Span = {
  text: string
  bold?: boolean
  italic?: boolean
  strike?: boolean
  local?: string
  href?: string
  code?: boolean
  image?: boolean
}
type Alignment = 'left' | 'center' | 'right'
export type ListItem = { parts: Block[]; checked?: boolean }
export type Block =
  | { kind: 'text'; spans: Span[]; heading?: number }
  | { kind: 'quote'; parts: Block[] }
  | { kind: 'code'; text: string; language: string; growing?: boolean }
  | { kind: 'list'; start?: number; items: ListItem[] }
  | { kind: 'table'; rows: Span[][][]; align: Alignment[] }
  | { kind: 'rule' }
  | { kind: 'browser'; title:string }
  | { kind: 'visual'; title?:string; uri?:string }
  | { kind: 'pending' }

type Node = { token: Token; children: Node[]; growing?: boolean }
const plain = (text: string): Block => ({ kind: 'text', spans: [{ text }] })

function tree(tokens: Token[], incomplete: boolean, cutLine: boolean) {
  const root: Node[] = []
  const stack = [root]
  let tail: Node | undefined
  let cost = 0
  for (const token of tokens) {
    cost += 1 + (token.children?.length ?? 0)
    if (cost > 2600 || token.level >= 16) throw Error('complex message')
    if (token.nesting === -1) {
      stack.pop()
      continue
    }
    const node: Node = { token, children: [] }
    stack[stack.length - 1].push(node)
    if (token.nesting === 1) stack.push(node.children)
    else tail = node
  }
  // markdown-it also returns a fence token when the input ends mid-block.
  // Its line map includes a real closing delimiter only when the block spans
  // the body lines plus two. This also works inside blockquotes and lists.
  if (incomplete && tail) {
    const t = tail.token
    if (t.type === 'code_block') tail.growing = true
    if (t.type === 'fence') {
      const closed = !cutLine && t.map && t.content.endsWith('\n') &&
        t.map[1] - t.map[0] === t.content.split('\n').length + 1
      if (!closed) tail.growing = true
    }
  }
  return root
}

// Look for explicit http(s) URLs only in plain text. Replacing Chinese
// punctuation with spaces keeps match offsets exact without eating the
// next sentence or modifying punctuation inside Markdown destinations.
function appendPlain(spans: Span[], run: Span, growing?: string) {
  const text = run.text
  if (!/https?:\/\//i.test(text)) {
    spans.push(run)
    return
  }
  const scan = text.replace(/[。，、；：！？（）【】《》「」『』“”‘’…]/g, ' ')
  let from = 0
  for (const hit of md.linkify.match(scan) ?? []) {
    const { index, lastIndex, raw } = hit
    if (lastIndex === text.length && growing?.endsWith(raw)) continue
    // An unfinished Markdown destination or an HTML attribute is not a bare URL.
    if (text.slice(Math.max(0, index - 2), index) === '](' || /[<"'=]/.test(text[index - 1] ?? '')) continue
    const href = md.normalizeLink(raw)
    if (!isWebLink(href)) continue
    if (index > from) spans.push({ ...run, text: text.slice(from, index) })
    spans.push({ ...run, text: raw, href })
    from = lastIndex
  }
  if (from < text.length) spans.push(from ? { ...run, text: text.slice(from) } : run)
}

function inline(token?: Token, growing?: string): Span[] {
  const spans: Span[] = []
  let bold = 0,
    italic = 0,
    strike = 0
  let href: string | undefined
  for (const t of token?.children ?? []) {
    switch (t.type) {
      case 'strong_open':
      case 'strong_close':
        bold += t.nesting
        continue
      case 'em_open':
      case 'em_close':
        italic += t.nesting
        continue
      case 's_open':
      case 's_close':
        strike += t.nesting
        continue
      case 'link_open':
        href = t.attrGet('href') ?? undefined
        continue
      case 'link_close':
        href = undefined
        continue
      case 'softbreak':
      case 'hardbreak':
        spans.push({ text: '\n' })
        continue
    }
    if (!t.content && t.type !== 'image') continue
    const run: Span = { text: t.content }
    if (bold) run.bold = true
    if (italic) run.italic = true
    if (strike) run.strike = true
    if (href && isWebLink(href)) run.href = href
    if (t.type === 'code_inline') run.code = true
    if (href && localLink(href)) run.local=href
    if (t.type === 'image') {
      run.image = true
      const dest=t.attrGet('src')
      if(dest && localLink(dest) && !href)run.local=dest
    }
    if (!href && t.type === 'text') appendPlain(spans, run, growing)
    else spans.push(run)
  }
  return spans
}
function alignment(cell: Node): Alignment {
  switch (cell.token.attrGet('style')) {
    case 'text-align:center':
      return 'center'
    case 'text-align:right':
      return 'right'
    default:
      return 'left'
  }
}
function table(node: Node, growing?: string): Block {
  const rows = node.children.flatMap((section) => section.children)
  const cols = rows[0]?.children ?? []
  if (!cols.length || cols.length > 24 || rows.length > 120) throw Error('large table')
  return {
    kind: 'table',
    align: cols.map(alignment),
    rows: rows.map((row) => row.children.map((cell) => inline(cell.children[0]?.token, growing))),
  }
}

// CommonMark treats a result on the next unindented line as a lazy continuation
// of the last bullet. Detach only a terminal bare number, leaving indented values,
// nested lists, emphasis, fenced code and the original clipboard text intact.
function separateResult(items: ListItem[], lastLine: string) {
  if (!/^[+-]?\d+(?:\.\d+)?$/.test(lastLine)) return
  const tail = items.at(-1)?.parts.at(-1)
  if (tail?.kind !== 'text' || tail.heading || tail.spans.length < 3) return
  const value = tail.spans.at(-1)
  if (
    value?.text !== lastLine ||
    tail.spans.at(-2)?.text !== '\n' ||
    value.code ||
    value.href ||
    value.image
  )
    return
  tail.spans.splice(-2)
  return plain(lastLine)
}

const visualStart='\ue200visualize\ue202'
function codexBlock(text:string, streaming:boolean):Block|undefined {
  if(!text || /[\r\n]/.test(text))return
  const heads=['::browser-complete{', visualStart,'::codex-inline-vis{','::codex-live-vis{']
  if(streaming && heads.some(h=>text.startsWith(h)||h.startsWith(text)))return {kind:'pending'}
  try{
    const match=/^::browser-complete\{title=("(?:[^"\\\r\n]|\\.)*")\}$/.exec(text)
    if(match){
      const title=String(JSON.parse(match[1])).trim()
      if(title && title.length<=512 && !/[\x00-\x1f]/.test(title))return {kind:'browser',title}
    }
    if(text.startsWith(visualStart)&&text.endsWith('\ue201')){
      const info=JSON.parse(text.slice(visualStart.length,-1))
      if(info?.type==='live'&&info.path===null)return {kind:'visual'}
      if(typeof info?.path==='string' && info.path.startsWith('/') && info.path.endsWith('.html'))
        return {kind:'visual',uri:info.path,title:typeof info.title==='string'?info.title:undefined}
    }
    const tag=/^::codex-(?:inline|live)-vis\{(?:(?:file|path)="([^"]+\.html)"(?: title="([^"]*)")?(?: mode="wide")?)?\}$/.exec(text)
    if(tag)return {kind:'visual',uri:tag[1],title:tag[2]}
  }catch{}
}
function blocks(nodes: Node[], lastLine?: string, growing?: string, codex=false): Block[] {
  const output: Block[] = []
  for (const node of nodes) {
    const { token, children } = node
    switch (token.type) {
      case 'heading_open':
      case 'paragraph_open': {
        const raw=children[0]?.token.content
        if(codex && token.tag==='p' && token.level===0 && raw) {
          const card=codexBlock(raw,!!growing?.endsWith(raw))
          if(card){output.push(card);break}
        }
        const spans = inline(children[0]?.token, growing)
        if (spans.length)
          output.push({
            kind: 'text',
            spans,
            ...(token.tag === 'p' ? {} : { heading: Number(token.tag.slice(1)) }),
          })
        break
      }
      case 'blockquote_open':
        output.push({ kind: 'quote', parts: blocks(children, undefined, growing) })
        break
      case 'hr':
        output.push({ kind: 'rule' })
        break
      case 'table_open':
        output.push(table(node, growing))
        break
      case 'fence':
      case 'code_block': {
        const label = token.info.trim().split(/\s+/, 1)[0]
        output.push({
          kind: 'code',
          text: token.content.endsWith('\n') ? token.content.slice(0, -1) : token.content,
          language: label.length <= 26 ? label : '',
          ...(node.growing && { growing: true }),
        })
        break
      }
      case 'ordered_list_open':
      case 'bullet_list_open': {
        const items: ListItem[] = children.map((item) => {
          const parts = blocks(item.children, undefined, growing)
          const first = parts[0]
          const raw = item.children[0]?.children[0]?.token.content ?? ''
          const task = /^\[([ xX])\][ \t]+/.exec(raw)
          if (task && first?.kind === 'text' && first.spans[0]?.text.startsWith(task[0])) {
            first.spans[0].text = first.spans[0].text.slice(task[0].length)
            return { parts, checked: task[1] !== ' ' }
          }
          return { parts }
        })
        output.push({
          kind: 'list',
          items,
          ...(token.tag === 'ol' ? { start: Number(token.attrGet('start') ?? 1) } : {}),
        })
        if (lastLine && node === nodes.at(-1)) {
          const result = separateResult(items, lastLine)
          if (result) output.push(result)
        }
        break
      }
      default:
        if (token.content) output.push(plain(token.content))
    }
  }
  return output
}

export function parseAssistant(source: string, streaming = false, agent?: string, truncated = false): Block[] {
  if (!source) return []
  // Keep the message readable without creating thousands of native views.
  if (source.length > 65536) return [plain(source)]
  try {
    const trimmed = source.trimEnd()
    const lastLine = trimmed.slice(trimmed.lastIndexOf('\n') + 1)
    // A clipped line may look like a closing fence just before its suffix.
    const nodes = tree(md.parse(source, {}), streaming || truncated, truncated && !/[\r\n]$/.test(source))
    const result = blocks(nodes, lastLine, streaming ? source : undefined, agent === 'codex')
    return result.length ? result : [plain(source)]
  } catch {
    return [plain(source)]
  }
}
