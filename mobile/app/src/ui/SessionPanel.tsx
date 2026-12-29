import { useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore, type ComponentRef, type ReactNode } from 'react'
import { ActivityIndicator, ScrollView, StyleSheet, Text, View } from 'react-native'
import type { Client, Room } from '../data/client'
import { isChat, type PanelItem, type PanelKind } from '../data/panel'
import type { FileTarget } from '../data/replyFiles'
import { uiLocale, useCopy } from '../i18n'
import type { DrawerBack } from './ChatDrawerHost'
import type { OpenChanges } from './Diff'
import { changePages, changeTotals, fileCount } from './diffPresentation'
import { AgentIcon, Card, Divider, Dot, Icon, Press, stateText, statusColor, titleOf, u, usePalette } from './design'
import { PanelBrowser, PanelGroup } from './PanelItems'
import { PhonePulls } from './PhonePulls'
import { deliveries, panelGroups, sectionLabels, sections, type Section } from './panelPresentation'
import { Plan } from './TurnProgress'

type Props = {
  c: Client; r: Room; close: () => void; back: DrawerBack
  showDetails?: boolean; children: ReactNode
  openChanges: OpenChanges; openFile: (file: FileTarget) => void
}

function Outputs({ c, r, openFile }: Pick<Props, 'c' | 'r' | 'openFile'>) {
  const t = useCopy(), p = usePalette()
  const [all, expand] = useState(false)
  const files = useMemo(() => deliveries(r.history), [r.history])
  if (!files.length) return null
  const readable = () => c.active === r && c.capability(r, 'session.file.read') && c.capability(r, 'session.file.stream')
  return (
    <View style={{ gap: 7 }}>
      <Text accessibilityRole="header" style={[s.heading, { color: p.text }]}>{t('panel.outputs')}</Text>
      <Card style={{ borderWidth: 1, borderColor: p.border }}>
        {files.slice(0, all ? undefined : 3).map(({ name, ref }, i) => (
          <View key={ref.id}>
            {i > 0 && <Divider />}
            <Press style={s.row} disabled={!readable()} onPress={() => {
              if (readable() && r.history.some(e => e.role === 'assistant' && e.files?.includes(ref)))
                openFile({ uri: ref.uri, ref })
            }}>
              <Icon icon={/\.(png|jpe?g|webp|gif)$/i.test(name) ? 'image' : 'file'} size={16} color={p.info} />
              <Text numberOfLines={2} ellipsizeMode="middle" style={[u.fill, u.note, { color: p.text }]}>{name}</Text>
              <Icon icon="chevR" size={12} color={p.muted} />
            </Press>
          </View>
        ))}
        {files.length > 3 && <>
          <Divider />
          <Press style={u.center} expanded={all} onPress={() => expand(!all)}>
            <Text style={[u.note, { color: p.info }]}>{t(all ? 'panel.collapse' : 'panel.viewAll')}</Text>
          </Press>
        </>}
      </Card>
    </View>
  )
}

function Changes({ r, openChanges }: Pick<Props, 'r' | 'openChanges'>) {
  const t = useCopy(), p = usePalette()
  const { pill } = changePages(r)
  if (!pill) return null
  const count = fileCount(pill)
  const { add, del } = changeTotals(pill)
  return (
    <View style={{ gap: 7 }}>
      <Text accessibilityRole="header" style={[s.heading, { color: p.text }]}>{t('panel.changes')}</Text>
      <Card style={{ borderWidth: 1, borderColor: p.border }}>
        <Press style={s.row} onPress={() => openChanges(undefined, pill.scope)}>
          <Icon icon="file" color={p.sub} size={16} />
          <View style={u.fill}>
            <Text style={[u.note, { color: p.text }]}>{count === '1' ? t('changes.oneFile') : t('changes.files', { n: count })}</Text>
            <Text style={[u.small, { color: p.sub }]}>
              {t(pill.scope === 'turn' ? 'changes.turn' : pill.scope === 'branch' ? 'changes.fullBranch' : 'changes.workspace')}
            </Text>
          </View>
          {add !== undefined && <Text style={[s.stat, { color: p.live }]}>+{add}</Text>}
          {del !== undefined && <Text style={[s.stat, { color: p.danger }]}>−{del}</Text>}
          <Icon icon="chevR" color={p.muted} size={12} />
        </Press>
      </Card>
    </View>
  )
}

type Browser = { items: PanelItem[]; item?: PanelItem }

// A list and an item page share one modal. Detail and summary stay in the
// drawer so the original swipe-to-dismiss gesture and chat position survive.
export function SessionPanel({ c, r, close, back, showDetails, children, openChanges, openFile }: Props) {
  const p = usePalette(), t = useCopy()
  const [inspecting, inspect] = useState(false)
  const [browser, browse] = useState<Browser>()
  const [failed, setFailed] = useState(false)
  const scroll = useRef<ComponentRef<typeof ScrollView>>(null)
  const offsets = useRef<Partial<Record<Section, number>>>({})
  const [active, select] = useState<Section>('overview')
  const jumped = useRef(false)
  const snapshot = useSyncExternalStore(c.subscribe, () => c.panel.snapshot(r))
  const summary = !showDetails && c.panel.available(r)
  const details = !summary || inspecting
  useEffect(() => {
    if (summary && !snapshot) void c.panel.read(r)
  }, [c, r, summary, snapshot])
  useEffect(() => () => c.panel.clear(r), [c, r])
  useLayoutEffect(() => {
    if (!inspecting || !summary) return
    back.current = () => inspect(false)
    return () => { back.current = undefined }
  }, [back, inspecting, summary])

  const panel = snapshot?.panel
  useEffect(() => {
    if (browser && !panel?.items.includes(browser.items[0])) browse(undefined)
  }, [panel, browser])
  const end = r.history.at(-1)
  const last = r.phase === 'completed' && end?.role === 'assistant' ? end.progress : undefined
  const plan = r.currentPlan?.turn === r.turn ? r.currentPlan.items : last?.plan
  const brief = last?.recap || r.steps?.findLast(x => x.type === 'summary' && x.turn_id === r.turn)?.summary
  const groups = useMemo(() => panelGroups(panel?.items ?? [], plan), [panel, plan])
  const tabs = (Object.keys(sections) as Section[]).filter(key =>
    key === 'overview' || key === 'code' || sections[key].some(kind => groups.has(kind)))
  const loading = snapshot?.status === 'loading'
  const refresh = () => {
    setFailed(false)
    select('overview')
    jumped.current = false
    void c.panel.read(r)
  }
  const open = (item: PanelItem) => {
    if (c.openRelatedSession(item, r)) close()
    else {
      browse(undefined)
      setFailed(true)
      scroll.current?.scrollTo({ y: 0 })
    }
  }
  const choose = (item: PanelItem) => {
    if (item.can_open && isChat(item.kind)) open(item)
    else browse({ items: [item], item })
  }
  const show = (kind: PanelKind) => {
    const items = groups.get(kind)
    if (items) browse({ items })
  }
  const go = (key: Section) => {
    jumped.current = true
    select(key)
    scroll.current?.scrollTo({ y: key === 'overview' ? 0 : offsets.current[key] ?? 0 })
  }
  const note = failed ? t('panel.unavailable') : snapshot?.status === 'error' ? t('panel.failed')
    : panel?.incomplete ? t('panel.incomplete') : panel && !panel.items.length ? t('panel.empty') : undefined

  return <>
    <View style={s.head}>
      {summary && inspecting && <Press style={u.center} label={t('common.back')} onPress={() => inspect(false)}>
        <Icon icon="chevR" rotate={180} color={p.sub} size={16} />
      </Press>}
      <Text accessibilityRole="header" numberOfLines={1}
        style={[u.h2, u.fill, { color: p.text, paddingLeft: summary && inspecting ? 0 : 12 }]}>
        {t(details ? 'chat.details' : 'panel.title')}
      </Text>
      {!details && <>
        <Press style={u.center} disabled={loading} label={t('common.refresh')} onPress={refresh}>
          {loading ? <ActivityIndicator size="small" color={p.sub} /> : <Icon icon="reset" color={p.sub} size={17} />}
        </Press>
        <Press style={u.center} label={t('chat.details')} onPress={() => inspect(true)}>
          <View style={[s.info, { borderColor: p.sub }]}>
            <Text style={[s.i, { color: p.sub }]}>i</Text>
          </View>
        </Press>
      </>}
      <Press style={u.center} label={t('common.close')} onPress={close}>
        <Icon icon="close" color={p.sub} size={15} />
      </Press>
    </View>
    <Divider />
    <View style={u.fill}>
      {summary && <View style={u.fill} pointerEvents={details ? 'none' : 'auto'}
        importantForAccessibility={details ? 'no-hide-descendants' : 'auto'} accessibilityElementsHidden={details}>
        {tabs.length > 1 && <>
          <View style={s.tabs}>
            {tabs.map(key => (
              <Press compact hitSlop={0} key={key} selected={active === key} onPress={() => go(key)} style={s.tab}>
                <Text numberOfLines={1} adjustsFontSizeToFit style={[s.tabName, {
                  color: active === key ? p.text : p.sub, borderBottomColor: active === key ? p.text : 'transparent',
                }]}>{t(sectionLabels[key])}</Text>
              </Press>
            ))}
          </View>
          <Divider />
        </>}
        <ScrollView ref={scroll} contentContainerStyle={s.content} scrollEventThrottle={50}
          onScrollBeginDrag={() => { jumped.current = false }}
          onScroll={({ nativeEvent: e }) => {
            if (jumped.current) return
            const y = e.contentOffset.y, bottom = e.contentSize.height - e.layoutMeasurement.height
            const key = bottom > 0 && y >= bottom - 1 ? tabs.at(-1) :
              tabs.findLast(k => (offsets.current[k] ?? Infinity) <= y + 2)
            if (key && key !== active) select(key)
          }}>
          {tabs.map(key => (
            <View key={key} style={s.section} onLayout={e => { offsets.current[key] = e.nativeEvent.layout.y }}>
              {key === 'overview' && <>
                <View style={{ gap: 6 }}>
                  <View style={u.line}>
                    <Dot color={statusColor(r, c, p)} size={6} />
                    <Text numberOfLines={1} style={[u.small, { color: p.sub, maxWidth: '50%' }]}>{stateText(r, c)}</Text>
                    <AgentIcon agent={r.agent} size={13} />
                    <Text numberOfLines={1} style={[u.small, u.fill, { color: p.sub }]}>{titleOf(r.agent)}</Text>
                  </View>
                  <Text selectable numberOfLines={brief ? 5 : 2} style={[u.font, { color: p.text }]}>
                    {brief || r.title || t('chat.untitled')}
                  </Text>
                  {!!note && <Text accessibilityLiveRegion="polite" style={[u.small, {
                    color: failed || snapshot?.status === 'error' || panel?.incomplete ? p.caution : p.sub,
                  }]}>{note}</Text>}
                </View>
                {!!plan?.length && <Card style={{ paddingHorizontal: 12, paddingVertical: 4, borderWidth: 1, borderColor: p.border }}>
                  <Plan items={plan} />
                </Card>}
                <Outputs c={c} r={r} openFile={openFile} />
              </>}
              {sections[key].map(kind => {
                const items = groups.get(kind)
                return items && <PanelGroup key={kind} agent={r.agent} items={items} choose={choose} browse={show} />
              })}
              {key === 'code' && <>
                <Changes r={r} openChanges={openChanges} />
                <PhonePulls key={r.key} c={c} r={r} />
              </>}
            </View>
          ))}
        </ScrollView>
        {browser && panel?.items.includes(browser.items[0]) &&
          <PanelBrowser key={uiLocale()} c={c} r={r} items={browser.items} initial={browser.item}
            onClose={() => browse(undefined)} open={open} />}
      </View>}
      {details && <View style={[StyleSheet.absoluteFill, { backgroundColor: p.sidebar }]}>{children}</View>}
    </View>
  </>
}

const s = StyleSheet.create({
  head: { ...u.line, gap: 0, paddingHorizontal: 4, paddingBottom: 4 },
  info: { ...u.center, width: 17, height: 17, borderRadius: 9, borderWidth: 1.4 },
  i: { fontWeight: '700', fontSize: 12, lineHeight: 14, includeFontPadding: false },
  tabs: { flexDirection: 'row', paddingHorizontal: 6 },
  tab: { ...u.fill, ...u.center, minHeight: 44 },
  tabName: { ...u.small, fontWeight: '600', paddingHorizontal: 3, paddingVertical: 10, borderBottomWidth: 2 },
  content: { paddingHorizontal: 14, paddingBottom: 24 },
  section: { gap: 18, paddingTop: 18 },
  heading: { fontSize: 13, fontWeight: '600', marginLeft: 2 },
  row: { ...u.line, gap: 7, paddingHorizontal: 11, paddingVertical: 10 },
  stat: { fontSize: 12, fontWeight: '600', fontVariant: ['tabular-nums'], flexShrink: 1 },
})
