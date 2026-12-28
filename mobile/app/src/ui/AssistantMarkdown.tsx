import { memo, useEffect, useMemo, useState } from 'react'
import { Linking, Platform, Pressable, ScrollView, StyleSheet, Text, View, useWindowDimensions } from 'react-native'
import { isWebLink, parseAssistant, type Block, type Span } from '../data/markdown'
import { useCopy } from '../i18n'
import { Syntax } from './CodeSpans'
import { CopyFeedback, LinkTap } from './chatInteraction'
import { Icon, u, usePalette } from './design'

type Options = {
  file?: (uri: string) => void
  visual?: (uri: string, title?: string) => React.ReactNode
  copyCode: (text: string) => Promise<unknown>
  exclude: () => void
  imageLabel: string
  tap: LinkTap
  open: (href: string) => void
}
type TableBlock = Extract<Block, { kind: 'table' }>
type ListBlock = Extract<Block, { kind: 'list' }>

function Spans({ runs, opts }: { runs: Span[]; opts: Options }) {
  const p = usePalette()
  // Android draws the background of a nested Text span over the selection.
  // A translucent tint keeps the highlight visible across inline code.
  const codeTint = Platform.OS === 'android' ? p.text + (p.dark ? '1A' : '08') : p.inset
  return runs.map((run, i) => {
    const href = run.href ?? (opts.file ? run.local : undefined)
    if (!run.bold && !run.italic && !run.strike && !href && !run.code && !run.image) return run.text
    return (
      <Text
        key={href ? i + ':' + href : i}
        accessibilityRole={href ? 'link' : undefined}
        onPress={href ? () => { if (opts.tap.accept()) { if(run.local) opts.file?.(run.local); else opts.open(href) } } : undefined}
        onLongPress={href ? opts.tap.cancel : undefined}
        style={[
          run.bold && s.strong,
          run.italic && s.italic,
          run.code && { fontFamily: u.mono.fontFamily, fontSize: u.mono.fontSize, backgroundColor: codeTint, color: p.dark ? '#CBD5FF' : '#354B74' },
          run.image && { color: p.muted },
          href && { color: p.info, textDecorationLine: 'underline' },
          run.strike && { textDecorationLine: href ? 'underline line-through' : 'line-through' },
        ]}
      >
        {run.local && <Icon icon={run.image ? 'image' : 'file'} color={href?p.info:p.muted} size={14} />}
        {run.image ? '〔' + (run.text || opts.imageLabel) + '〕' : run.text}
      </Text>
    )
  })
}

function DataTable({ block, opts }: { block: TableBlock; opts: Options }) {
  const p = usePalette()
  const { width, fontScale } = useWindowDimensions()
  const cellWidth = Math.min(
    220,
    Math.max(
      102 * Math.min(fontScale, 1.5),
      Math.floor((Math.min(width, 720) - 36) / block.align.length),
    ),
  )
  return (
    <View
      style={[s.table, { backgroundColor: p.surface, borderColor: p.border }]}
      onTouchStart={opts.exclude}
    >
      <ScrollView horizontal nestedScrollEnabled style={s.horizontal} showsHorizontalScrollIndicator>
        <View>
          {block.rows.map((row, i) => (
            <View
              key={i}
              style={[
                s.row,
                {
                  backgroundColor: i === 0 ? p.inset : undefined,
                  borderTopWidth: i ? StyleSheet.hairlineWidth : 0,
                  borderColor: p.border,
                },
              ]}
            >
              {row.map((runs, j) => (
                <View
                  key={j}
                  style={{
                    padding: 9,
                    width: cellWidth,
                    borderLeftWidth: j ? StyleSheet.hairlineWidth : 0,
                    borderColor: p.border,
                  }}
                >
                  <Text
                    selectable
                    style={[s.cell, { textAlign: block.align[j], color: p.text }, !i && s.strong]}
                  >
                    <Spans runs={runs} opts={opts} />
                  </Text>
                </View>
              ))}
            </View>
          ))}
        </View>
      </ScrollView>
    </View>
  )
}

function CopyCode({ text, write }: { text: string; write: Options['copyCode'] }) {
  const p = usePalette()
  const t = useCopy()
  const feedback = useMemo(() => new CopyFeedback(), [])
  const [copied, setCopied] = useState(false)
  useEffect(() => {
    setCopied(false)
    return feedback.cancel
  }, [feedback, text])
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={t('chat.message.copyCode')}
      onPress={() => void feedback.copy(() => write(text), setCopied)}
      style={({ pressed }) => [s.copy, pressed && { backgroundColor: p.inset }]}
    >
      <Icon icon={copied ? 'check' : 'copy'} color={copied ? p.live : p.muted} size={15} />
    </Pressable>
  )
}

function CodeBlock({ block, opts }: { block: Extract<Block, { kind: 'code' }>; opts: Options }) {
  const p = usePalette()
  const button = block.growing || !block.text
    ? <View style={s.copy} />
    : <CopyCode text={block.text} write={opts.copyCode} />
  return (
    <View onTouchStart={opts.exclude} style={[s.code, { backgroundColor: p.surface, borderColor: p.border }]}>
      {!!block.language && (
        <View style={u.line}>
          <Text numberOfLines={1} style={[u.fill, s.language, { color: p.muted }]}>
            {block.language}
          </Text>
          {button}
        </View>
      )}
      <View style={s.row}>
        <ScrollView horizontal nestedScrollEnabled showsHorizontalScrollIndicator style={u.fill}>
          <Text selectable style={[u.mono, s.source, { color: p.text }, !block.language && s.bare]}>
            <Syntax text={block.text} language={block.language} growing={block.growing} />
          </Text>
        </ScrollView>
        {!block.language && button}
      </View>
    </View>
  )
}

function List({ block, opts, depth }: { block: ListBlock; opts: Options; depth: number }) {
  const p = usePalette()
  const ordered = block.start !== undefined
  const digits = String((block.start ?? 1) + block.items.length - 1).length
  const markerWidth = ordered ? Math.max(18, 9 * (digits + 1)) : 12
  return (
    <View style={s.list}>
      {block.items.map((item, index) => {
        const task = item.checked !== undefined
        return (
          <View key={index} style={[s.row, { gap: 6 }]}>
            {(ordered || !task) && (
              <Text
                style={[
                  s.marker,
                  { minWidth: markerWidth, textAlign: ordered ? 'right' : 'center', color: p.sub },
                ]}
              >
                {ordered ? String(block.start! + index) + '.' : ['•', '◦', '▪'][depth % 3]}
              </Text>
            )}
            {task && (
              <View
                accessibilityRole="checkbox"
                accessibilityState={{ checked: item.checked, disabled: true }}
                accessible
                style={[
                  s.task,
                  {
                    borderColor: item.checked ? p.live : p.muted,
                    backgroundColor: item.checked ? p.liveBg : undefined,
                  },
                ]}
              >
                {item.checked && <Icon icon="check" size={11} color={p.live} />}
              </View>
            )}
            <View style={u.fill}>
              <Blocks blocks={item.parts} depth={depth + 1} opts={opts} />
            </View>
          </View>
        )
      })}
    </View>
  )
}

function Blocks({ blocks, depth, opts }: { blocks: Block[]; depth: number; opts: Options }) {
  const t = useCopy()
  const p = usePalette()
  return (
    <View
      style={[s.column, { gap: depth ? 6 : 11 }]}
      onTouchStart={depth ? undefined : ({ nativeEvent: e }) => opts.tap.begin(e.pageX, e.pageY, e.touches.length)}
      onTouchMove={depth ? undefined : ({ nativeEvent: e }) => opts.tap.move(e.pageX, e.pageY, e.touches.length)}
      onTouchCancel={depth ? undefined : opts.tap.cancel}
    >
      {blocks.map((block, i) => {
        switch (block.kind) {
          case 'pending': return null
          case 'browser':
            return <View key={i} style={[u.line,{paddingVertical:4}]}>
              <Icon icon="globe" size={15} color={p.muted} />
              <Text selectable style={[u.fill,{fontSize:13,color:p.sub}]}>{block.title}</Text>
            </View>
          case 'visual': {
            const card = block.uri && opts.visual?.(block.uri, block.title)
            if (card) return <View key={i}>{card}</View>
            const enabled = !!(block.uri && opts.file)
            return <Pressable key={i} disabled={!enabled} accessibilityRole={enabled?'button':undefined}
              onPress={() => block.uri && opts.file?.(block.uri)}
              style={[u.line,{padding:14,borderRadius:15,backgroundColor:p.surface,borderWidth:StyleSheet.hairlineWidth,borderColor:p.border}]}>
              <Icon icon="image" color={enabled?p.info:p.muted} />
              <View style={[u.fill,{gap:3}]}>
                <Text style={{fontSize:15,fontWeight:'600',color:p.text}}>{block.title || t('files.visual')}</Text>
                <Text style={[u.small,{color:p.muted}]} numberOfLines={1}>{enabled ? block.uri?.split('/').at(-1) : t('files.desktop')}</Text>
              </View>
              {enabled && <Icon icon="chevR" color={p.muted}/>}
            </Pressable>
          }
          case 'text': {
            const size = block.heading ? ([0, 20, 18, 16, 15.5, 15, 14.5][block.heading] ?? 15) : 14.5
            return (
              <Text
                key={i}
                selectable
                accessibilityRole={block.heading ? 'header' : undefined}
                style={[
                  { fontSize: size, lineHeight: Math.round(size * 1.61), color: p.text },
                  block.heading ? s.heading : undefined,
                ]}
              >
                <Spans runs={block.spans} opts={opts} />
              </Text>
            )
          }
          case 'list':
            return <List key={i} block={block} depth={depth} opts={opts} />
          case 'quote':
            return (
              <View key={i} style={[s.quote, { borderLeftColor: p.muted }]}>
                <Blocks blocks={block.parts} depth={depth + 1} opts={opts} />
              </View>
            )
          case 'code':
            return <CodeBlock key={i} block={block} opts={opts} />
          case 'table':
            return <DataTable key={i} opts={opts} block={block} />
          case 'rule':
            return (
              <View
                key={i}
                style={{ height: StyleSheet.hairlineWidth, backgroundColor: p.border, marginVertical: 5 }}
              />
            )
        }
      })}
    </View>
  )
}

// Stream deltas and stored replies share this renderer. The whole-message
// copy action remains separate from the per-block code actions.
export const AssistantMarkdown = memo(function AssistantMarkdown({
  source,
  exclude,
  copyCode,
  imageLabel,
  streaming = false, truncated = false, agent, file, visual,
}: Pick<Options, 'exclude' | 'copyCode' | 'imageLabel' | 'file' | 'visual'> & {
  source: string; streaming?: boolean; truncated?: boolean; agent?: string
}) {
  const blocks = useMemo(
    () => parseAssistant(source, streaming, agent, truncated),
    [source, streaming, agent, truncated],
  )
  const tap = useMemo(() => new LinkTap(), [])
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    if (!failed) return
    const timer = setTimeout(() => setFailed(false), 3000)
    return () => clearTimeout(timer)
  }, [failed])
  const open = async (href: string) => {
    if (!isWebLink(href)) return
    try {
      setFailed(false)
      await Linking.openURL(href)
    } catch {
      setFailed(true)
    }
  }
  return <>
    <Blocks blocks={blocks} depth={0} opts={{ exclude, imageLabel, copyCode, tap, open, file, visual }} />
    {failed && <LinkError />}
  </>
})

function LinkError() {
  const t = useCopy()
  const p = usePalette()
  return <Text accessibilityLiveRegion="polite" style={[u.small, { color: p.warn }]}>{t('chat.message.openFailed')}</Text>
}

const s = StyleSheet.create({
  column: { minWidth: 0, width: '100%' },
  list: { gap: 6, minWidth: 0 },
  row: { flexDirection: 'row', minWidth: 0 },
  marker: { fontSize: 14.5, lineHeight: 23, fontVariant: ['tabular-nums'] },
  task: { ...u.center, width: 15, height: 15, borderWidth: 1.25, borderRadius: 4, marginTop: 4 },
  heading: { fontWeight: '600', letterSpacing: -0.22 },
  strong: { fontWeight: '700' },
  italic: { fontStyle: 'italic' },
  quote: { paddingLeft: 12, borderLeftWidth: 3, marginVertical: 2 },
  code: { borderWidth: StyleSheet.hairlineWidth, borderRadius: 13, overflow: 'hidden' },
  language: { fontSize: 11.5, fontWeight: '500', marginHorizontal: 12 },
  copy: { ...u.center, width: 40, height: 40, borderRadius: 12 },
  source: { paddingHorizontal: 12, paddingBottom: 11 },
  bare: { paddingTop: 10, paddingRight: 4 },
  table: { borderWidth: StyleSheet.hairlineWidth, borderRadius: 11, overflow: 'hidden' },
  horizontal: { maxWidth: '100%', flexGrow: 0 },
  cell: { fontSize: 13.5, lineHeight: 20 },
})
