import { memo, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react'
import {
  Animated, Easing, FlatList, Modal, Pressable, StyleSheet, Text, View, useWindowDimensions,
} from 'react-native'
import { useSafeAreaInsets } from 'react-native-safe-area-context'
import { useStore } from 'zustand'
import type { Client, Room } from '../data/client'
import type { ChangedFile, ChangePage, ChangeScope, SessionContext } from '../data/telemetry'
import { useCopy } from '../i18n.ts'
import { Card, Icon, Press, dockShadow, u, usePalette } from './design'
import type { useChatDrawers } from './useChatDrawers'
import {
  changePages, changeTotals, contextUsage, diffItems, fileCount, type DiffItem,
} from './diffPresentation'

export { changeBranch, hasChanges } from './diffPresentation'
export type OpenChanges = (path?: string, scope?: ChangeScope) => void
type Props = { c: Client; r: Room }
type Trigger = Props & { open: OpenChanges }
type SheetProps = Props & { scope?: ChangeScope; path?: string; close: () => void }
type Palette = ReturnType<typeof usePalette>
type Copy = ReturnType<typeof useCopy>

function colors(p: Palette) {
  return p.dark
    ? { add: '#6EE7B7', addBg: 'rgba(52,211,153,0.12)', del: '#FCA5A5', delBg: 'rgba(248,113,113,0.12)' }
    : { add: '#15803D', addBg: '#ECFDF3', del: '#B91C1C', delBg: '#FEF2F2' }
}

function title(page: ChangePage, t: Copy) {
  const n = fileCount(page)
  return n === '1' ? t('changes.oneFile') : t('changes.files', { n })
}

function Counts({ add, del, size }: Pick<ChangedFile, 'add' | 'del'> & { size: number }) {
  const ink = colors(usePalette())
  const style = { ...s.stats, fontSize: size }
  return (
    <>
      {!!add && <Text style={[style, { color: ink.add }]}>+{add}</Text>}
      {!!del && <Text style={[style, { color: ink.del }]}>-{del}</Text>}
    </>
  )
}

type DrawerStatus = Pick<ReturnType<typeof useChatDrawers>, 'subscribe' | 'snapshot'>
const noDrawer: DrawerStatus = { subscribe: () => () => {}, snapshot: () => undefined }

export function ChangesPill({ c, r, open, drawer = noDrawer }: Trigger & { drawer?: DrawerStatus }) {
  useStore(c.store, state => state.transcript?.changes)
  const side = useSyncExternalStore(drawer.subscribe, drawer.snapshot)
  const p = usePalette(), t = useCopy()
  const { pill } = changePages(r)
  const totals = useMemo(() => pill && changeTotals(pill), [pill])
  if (!pill || side) return null
  return (
    <Pressable
      accessibilityRole="button"
      hitSlop={5}
      onPress={() => open(undefined, pill.scope)}
      style={({ pressed }) => [
        dockShadow(p), s.pill, { backgroundColor: p.surface, borderColor: p.border },
        pressed && { transform: [{ scale: 0.96 }] },
      ]}
    >
      <Text numberOfLines={1} style={[s.pillLabel, { color: p.text }]}>{title(pill, t)}</Text>
      <Counts {...totals} size={13} />
    </Pressable>
  )
}

function ContextCard({ context }: { context?: SessionContext }) {
  const t = useCopy(), p = usePalette()
  const usage = contextUsage(context)
  if (!usage) return null
  const { used, limit, percent } = usage
  const bar = percent !== undefined && percent >= 88 ? p.danger
    : percent !== undefined && percent >= 70 ? p.warn : p.info
  return (
    <Card style={{ ...s.card, paddingVertical: 12, paddingHorizontal: 13, gap: 7, borderColor: p.border }}>
      <View style={{ ...u.line, flexWrap: 'wrap', justifyContent: 'space-between' }}>
        <Text style={[s.label, { color: p.muted }]}>
          {t(limit ? 'changes.contextUsage' : 'changes.contextUsed')}
        </Text>
        <Text style={[s.stats, { color: percent !== undefined && percent >= 70 ? bar : p.text }]}>
          {limit ? used + ' / ' + limit + ' (' + percent + '%)' : used + ' tokens'}
        </Text>
      </View>
      {percent !== undefined && (
        <View
          accessibilityRole="progressbar"
          accessibilityLabel={t('changes.contextUsage')}
          accessibilityValue={{ min: 0, max: 100, now: percent }}
          style={[s.track, { backgroundColor: p.dark ? '#262630' : '#EEEEF3' }]}
        >
          <View style={{ height: '100%', width: `${percent}%`, backgroundColor: bar, borderRadius: 4 }} />
        </View>
      )}
      {percent !== undefined && percent >= 75 && (
        <Text style={{ color: p.caution, fontSize: 11 }}>{t('changes.contextWarning')}</Text>
      )}
    </Card>
  )
}

function Badge({ kind }: { kind: string }) {
  const p = usePalette(), ink = colors(p)
  const swatch = {
    add: ['A', ink.add, ink.addBg],
    update: ['M', p.info, p.infoBg],
    delete: ['D', ink.del, ink.delBg],
    rename: ['R', p.dark ? '#C084FC' : '#7C3AED', p.dark ? 'rgba(192,132,252,0.14)' : 'rgba(124,58,237,0.1)'],
  }[kind]
  if (!swatch) return null
  return (
    <View style={[s.badge, { backgroundColor: swatch[2] }]}>
      <Text style={[s.mono, { color: swatch[1], fontSize: 10.5, fontWeight: '700' }]}>{swatch[0]}</Text>
    </View>
  )
}

function SoftButton({ text, onPress, disabled }: { text: string; onPress: () => void; disabled?: boolean }) {
  const p = usePalette()
  return (
    <Press compact hitSlop={2} disabled={disabled} style={{ ...s.button, backgroundColor: p.inset }} onPress={onPress}>
      <Text style={{ color: p.text, fontSize: 12.5, fontWeight: '600' }}>{text}</Text>
    </Press>
  )
}

export function DetailsTelemetry({ c, r, open }: Trigger) {
  useStore(c.store, state => state.transcript?.context)
  useStore(c.store, state => state.transcript?.changes)
  const p = usePalette(), t = useCopy()
  const { overview } = changePages(r)
  const heading = overview?.scope === 'branch' ? t('changes.branchOverview')
    : overview?.scope === 'workspace' ? t('changes.workspace') : t('changes.turnOverview')
  return (
    <>
      <ContextCard context={r.context} />
      {overview && (
        <View style={{ gap: 7 }}>
          <View style={{ ...u.line, gap: 5, paddingHorizontal: 2 }}>
            <Text style={[s.label, u.fill, { fontWeight: '600', color: p.muted }]}>
              {heading} ({fileCount(overview)})
            </Text>
            <Counts {...changeTotals(overview)} size={11} />
          </View>
          <Card style={{ ...s.card, borderColor: p.border }}>
            {overview.files.map((file, i) => (
              <Press
                compact
                hitSlop={0}
                key={file.path}
                label={file.path}
                onPress={() => open(file.path, overview.scope)}
                style={{ ...s.preview, borderTopColor: p.sep, borderTopWidth: i ? 1 : 0 }}
              >
                <Badge kind={file.kind} />
                <View style={u.fill}>
                  <Text numberOfLines={1} ellipsizeMode="middle" style={[s.filename, { color: p.text }]}>
                    {file.path.split('/').at(-1)}
                  </Text>
                  <Text numberOfLines={1} ellipsizeMode="head" style={[s.mono, { color: p.muted, fontSize: 10 }]}>
                    {file.path}
                  </Text>
                </View>
                <View style={{ ...u.line, gap: 4 }}>
                  <Counts add={file.add} del={file.del} size={10.5} />
                  <Icon icon="chevR" color={p.muted} size={12} />
                </View>
              </Press>
            ))}
          </Card>
          <SoftButton text={t('changes.viewAll')} onPress={() => open(undefined, overview.scope)} />
        </View>
      )}
    </>
  )
}

function FileHeader({ file, expanded, toggle }: {
  file: ChangedFile; expanded: boolean; toggle: () => void
}) {
  const p = usePalette(), t = useCopy()
  return (
    <Pressable
      accessibilityRole={file.diff ? 'button' : 'header'}
      accessibilityState={file.diff ? { expanded } : undefined}
      disabled={!file.diff}
      onPress={toggle}
      style={({ pressed }) => [
        s.header, { backgroundColor: pressed ? p.code : p.surface, borderColor: p.sep },
      ]}
    >
      {file.diff
        ? <Icon icon={expanded ? 'chevD' : 'chevR'} size={13} color={p.muted} />
        : <View style={{ width: 13 }} />}
      <Text numberOfLines={1} ellipsizeMode="head" style={[s.path, { color: p.text }]}>{file.path}</Text>
      <View style={{ ...u.line, gap: 5 }}>
        <Counts add={file.add} del={file.del} size={12} />
        {!file.diff && (
          <Text style={{ color: p.muted, fontSize: 10.5 }}>
            {t(file.diff === undefined || file.truncated ? 'changes.listOnly' : 'changes.noText')}
          </Text>
        )}
      </View>
    </Pressable>
  )
}

function DiffRow({ row, t }: { row: Exclude<DiffItem, { type: 'header' }>; t: Copy }) {
  const p = usePalette()
  if (row.type === 'gap') {
    return (
      <View style={[s.gap, { backgroundColor: p.inset }]}>
        <Text style={{ color: p.sub, fontSize: 11.5 }}>
          {row.count === 1 ? t('changes.unchangedLine') : t('changes.unchangedLines', { count: row.count })}
        </Text>
      </View>
    )
  }
  if (row.type === 'truncated') {
    return (
      <Text style={[s.truncated, { backgroundColor: p.warnBg, color: p.caution, borderColor: p.sep }]}>
        {t('changes.truncated')}
      </Text>
    )
  }
  const ink = colors(p), add = row.type === 'add', del = row.type === 'del'
  const color = add ? ink.add : del ? ink.del : p.text
  return (
    <View style={[s.row, {
      backgroundColor: add ? ink.addBg : del ? ink.delBg : p.surface,
      borderLeftColor: add ? p.live : del ? p.danger : 'transparent',
    }]}>
      <Text style={[s.gutter, { color: add || del ? color : p.muted }]}>{row.number}</Text>
      <Text selectable style={[s.code, { color }]}>{row.text}</Text>
    </View>
  )
}

// Let React Native measure wrapped lines. Re-anchor on layout while the
// initial window is being measured, then yield immediately to the reader.
const DiffList = memo(function DiffList({ c, r, page, path }: Props & { page: ChangePage; path?: string }) {
  const t = useCopy()
  const [folds, setFolds] = useState<Partial<Record<ChangeScope, Set<string>>>>({})
  const collapsed = folds[page.scope]
  const { items, headers } = useMemo(() => diffItems(page.files, collapsed), [page.files, collapsed])
  const list = useRef<FlatList<DiffItem>>(null)
  const focus = useRef(!!path)
  const target = path ? headers[page.files.findIndex(file => file.path === path)] : undefined
  // Always measure a screenful *before* a distant target. Starting at a
  // short last file can otherwise leave the leading virtual spacer at zero
  // until the first scroll event, with no content tall enough to scroll.
  const { height } = useWindowDimensions()
  const screen = Math.ceil(height / 20) + 1
  useLayoutEffect(() => {
    if (!target || !focus.current) return
    const frame = requestAnimationFrame(() => {
      if (focus.current) list.current?.scrollToIndex({ index: target, animated: false })
    })
    return () => cancelAnimationFrame(frame)
  }, [target, page.scope])
  const [loading, setLoading] = useState(false), [retry, setRetry] = useState<string>()
  const busy = useRef(false)
  const more = async () => {
    if (!page.next || busy.current) return
    focus.current = false
    busy.current = true
    setLoading(true)
    try {
      await c.loadChanges(r, page.scope, true)
      setRetry(r.changes?.[page.scope]?.next === page.next ? page.next : undefined)
    } catch {
      setRetry(page.next)
    } finally {
      busy.current = false
      setLoading(false)
    }
  }
  function toggle(path: string, index: number) {
    focus.current = false
    // A sticky header can be thousands of lines above the visible offset.
    // Return to its real position before removing its body.
    list.current?.scrollToIndex({ index, animated: false })
    setFolds(previous => {
      const next = new Set(previous[page.scope])
      if (next.has(path)) next.delete(path)
      else next.add(path)
      return { ...previous, [page.scope]: next }
    })
  }
  return (
    <FlatList
      key={page.scope}
      ref={list}
      data={items}
      style={u.fill}
      contentContainerStyle={{ paddingBottom: 32 }}
      showsVerticalScrollIndicator={false}
      stickyHeaderIndices={headers}
      removeClippedSubviews={false}
      keyExtractor={(item, i) => item.type === 'header' ? 'file/' + item.file.path : 'row/' + i}
      initialNumToRender={target ? screen * 2 : screen}
      maxToRenderPerBatch={30}
      windowSize={5}
      initialScrollIndex={target ? Math.max(0, target - screen) : 0}
      onContentSizeChange={() => {
        if (target && focus.current) list.current?.scrollToIndex({ index: target, animated: false })
      }}
      onScrollToIndexFailed={({ index, averageItemLength }) => {
        list.current?.scrollToOffset({ offset: averageItemLength * index, animated: false })
      }}
      onScrollBeginDrag={() => { focus.current = false }}
      renderItem={({ item, index }) => item.type === 'header'
        ? <FileHeader file={item.file} expanded={item.expanded} toggle={() => toggle(item.file.path, index)} />
        : <DiffRow row={item} t={t} />}
      ListFooterComponent={page.next ? (
        <View style={{ paddingHorizontal: 14, paddingTop: 12 }}>
          <SoftButton
            text={t(loading ? 'chat.loading' : retry === page.next ? 'changes.retry' : 'changes.more')}
            disabled={loading || !c.online}
            onPress={() => void more()}
          />
        </View>
      ) : undefined}
    />
  )
})

export function ChangesSheet({ c, r, scope, path, close }: SheetProps) {
  useStore(c.store, state => state.transcript?.changes)
  const t = useCopy(), p = usePalette(), safe = useSafeAreaInsets()
  const { height } = useWindowDimensions()
  const progress = useRef(new Animated.Value(0)).current
  const pages = changePages(r)
  const [selected, select] = useState({ scope: scope ?? (path ? pages.overview : pages.pill)?.scope, path })
  const page = (selected.scope && pages[selected.scope]) || pages.pill
  const tabs = pages.turn && pages.branch && page?.scope !== 'workspace' ? [pages.turn, pages.branch] : []
  useEffect(() => {
    if (!page) close()
  }, [page, close])
  useEffect(() => {
    const animation = Animated.timing(progress, {
      toValue: 1, duration: 310, easing: Easing.bezier(0.22, 1, 0.36, 1), useNativeDriver: true,
    })
    animation.start()
    return () => animation.stop()
  }, [progress])
  if (!page) return null
  const subtitle = page.scope === 'workspace' ? t('changes.workspace') : page.scope === 'branch' ? page.branch : undefined
  return (
    <Modal transparent statusBarTranslucent navigationBarTranslucent onRequestClose={close}>
      <View style={{ flex: 1, justifyContent: 'flex-end' }}>
        <Pressable style={StyleSheet.absoluteFill} accessible={false} onPress={close}>
          <Animated.View style={{ flex: 1, backgroundColor: p.fog, opacity: progress }} />
        </Pressable>
        <Animated.View
          accessibilityViewIsModal
          onAccessibilityEscape={close}
          style={[s.sheet, {
            backgroundColor: p.surface, borderColor: p.border, paddingBottom: safe.bottom,
            maxHeight: height - safe.top - 8, paddingLeft: safe.left, paddingRight: safe.right,
            transform: [{ translateY: progress.interpolate({ inputRange: [0, 1], outputRange: [height, 0] }) }],
          }]}
        >
          <View style={[s.handle, { backgroundColor: p.borderStrong }]} />
          <View style={s.top}>
            <View style={{ width: 30 }} />
            <View style={[u.fill, u.center]}>
              <Text accessibilityRole="header" style={[u.h2, { textAlign: 'center', color: p.text }]}>
                {title(page, t)}
              </Text>
              {!!subtitle && (
                <Text
                  numberOfLines={1}
                  accessibilityLabel={page.scope === 'branch' ? t('changes.branch') + ' ' + subtitle : subtitle}
                  style={[s.mono, { fontSize: 11, color: p.muted }]}
                >
                  {subtitle}
                </Text>
              )}
            </View>
            <Press
              compact hitSlop={8} label={t('common.close')} onPress={close}
              style={{ ...s.close, backgroundColor: p.inset }}
            >
              <Icon icon="close" color={p.sub} size={14} />
            </Press>
          </View>
          {!!tabs.length && (
            <View style={[s.tabs, { backgroundColor: p.inset }]}>
              {tabs.map(tab => {
                const active = page.scope === tab.scope
                return (
                  <Press
                    key={tab.scope}
                    compact hitSlop={0} selected={active} onPress={() => select({ scope: tab.scope, path: undefined })}
                    style={{ ...s.tab, backgroundColor: active ? p.surface : 'transparent' }}
                  >
                    <Text style={{ fontSize: 12.5, color: active ? p.text : p.sub, fontWeight: active ? '600' : '500' }}>
                      {t(tab.scope === 'turn' ? 'changes.turn' : 'changes.fullBranch')} ({fileCount(tab)})
                    </Text>
                  </Press>
                )
              })}
            </View>
          )}
          <DiffList
            key={JSON.stringify([r.key, r.turn])}
            c={c} r={r} page={page}
            path={page.scope === selected.scope ? selected.path : undefined}
          />
        </Animated.View>
      </View>
    </Modal>
  )
}

const s = StyleSheet.create({
  mono: { fontFamily: u.mono.fontFamily },
  stats: { fontFamily: u.mono.fontFamily, fontSize: 12, fontWeight: '600', fontVariant: ['tabular-nums'] },
  pill: {
    ...u.line, alignSelf: 'center', position: 'absolute', bottom: 10, maxWidth: '72%',
    paddingHorizontal: 15, paddingVertical: 7, gap: 9, borderRadius: 99, borderWidth: 1,
  },
  pillLabel: { flexShrink: 1, fontSize: 13, lineHeight: 18, fontWeight: '500', fontVariant: ['tabular-nums'] },
  label: { fontSize: 12, fontWeight: '500' },
  card: { borderWidth: 1, borderRadius: 15 },
  track: { height: 6, borderRadius: 4, overflow: 'hidden' },
  preview: { ...u.line, paddingVertical: 9, paddingHorizontal: 11 },
  badge: { ...u.center, width: 18, height: 18, borderRadius: 5 },
  filename: { fontSize: 11.5, fontWeight: '500', fontFamily: u.mono.fontFamily },
  button: { ...u.center, paddingHorizontal: 12, paddingVertical: 8, minHeight: 36, borderRadius: 11 },
  sheet: {
    height: '89%', width: '100%', borderTopLeftRadius: 26, borderTopRightRadius: 26,
    borderTopWidth: 1, overflow: 'hidden',
  },
  handle: { width: 38, height: 4, borderRadius: 4, alignSelf: 'center', marginTop: 9, marginBottom: 4 },
  top: { ...u.line, paddingTop: 4, paddingBottom: 10, paddingHorizontal: 14 },
  close: { ...u.center, width: 30, height: 30, borderRadius: 15 },
  tabs: { ...u.line, gap: 3, padding: 3, borderRadius: 11, marginHorizontal: 14, marginBottom: 10 },
  tab: { ...u.center, ...u.fill, minHeight: 30, borderRadius: 8.5 },
  header: { ...u.line, borderTopWidth: 1, paddingVertical: 11, paddingHorizontal: 14 },
  path: { ...u.fill, fontWeight: '600', fontSize: 12.5 },
  gap: { marginVertical: 6, marginHorizontal: 10, paddingVertical: 5, paddingHorizontal: 10, borderRadius: 8 },
  truncated: { paddingHorizontal: 12, paddingVertical: 6, borderTopWidth: 1, fontSize: 11.5 },
  row: { flexDirection: 'row', minHeight: 21, borderLeftWidth: 3, paddingVertical: 1 },
  gutter: {
    minWidth: 31, textAlign: 'right', paddingRight: 7, fontFamily: u.mono.fontFamily, fontSize: 11,
    lineHeight: 19, fontVariant: ['tabular-nums'],
  },
  code: { ...u.fill, ...u.mono, paddingLeft: 6, paddingRight: 12, fontSize: 12, lineHeight: 19 },
})
