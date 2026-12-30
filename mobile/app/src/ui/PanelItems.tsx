import { useEffect, useMemo, useRef, useState } from 'react'
import {
  FlatList, Keyboard, KeyboardAvoidingView, Linking, Modal, ScrollView, StyleSheet, Text, TextInput, View,
} from 'react-native'
import { useSafeAreaInsets } from 'react-native-safe-area-context'
import type { Client, Room } from '../data/client'
import { isWebLink } from '../data/markdown'
import { isChat, type PanelItem, type PanelKind } from '../data/panel'
import { useCopy } from '../i18n'
import { CopyFeedback } from './chatInteraction'
import { Action, Card, Divider, Dot, Heading, Icon, Press, u, usePalette, type Glyph } from './design'
import { chatAccessLabel, filterItems, groupTitle, running, statusCounts, statusName } from './panelPresentation'

const symbols: Record<PanelKind, Glyph> = {
  side: 'chatCircle', parent: 'chatCircle', child: 'sessions', fork: 'sessions', agent: 'spark',
  pr: 'checkOpen', worktree: 'folder', branch: 'slash', source: 'globe', artifact: 'file',
  task: 'checkOpen', goal: 'inbox', environment: 'laptop', skill: 'bolt', terminal: 'clock',
}
// Keep repository links distinct from a completed task or a slash command.
function ItemIcon({ item, color }: { item: PanelItem; color: string }) {
  if (item.kind !== 'branch' && item.kind !== 'pr') {
    const icon = item.kind === 'source' && !item.url ? item.detail === 'MCP' ? 'gear' : 'file' : symbols[item.kind]
    return <Icon icon={icon} size={16} color={color} />
  }
  const node = { position: 'absolute', width: 5, height: 5, borderWidth: 1.4, borderRadius: 3, borderColor: color } as const
  const branch = item.kind === 'branch'
  return (
    <View style={{ width: 16, height: 16 }}>
      <View style={[node, { top: 0, left: 1 }]} />
      <View style={[node, { bottom: 0, left: 1 }]} />
      <View style={{ position: 'absolute', left: 2.8, top: 4, height: 8, width: 1.4, backgroundColor: color }} />
      <View style={[node, { top: branch ? 0 : 11, left: 10 }]} />
      <View style={{
        position: 'absolute', borderColor: color, borderRightWidth: 1.4,
        ...(branch ? { top: 4, left: 4, width: 9, height: 5, borderBottomWidth: 1.4, borderBottomRightRadius: 4 }
          : { top: 2, left: 8, width: 5, height: 10, borderTopWidth: 1.4, borderTopRightRadius: 4 }),
      }} />
      {!branch && <View style={{
        position: 'absolute', top: 1, left: 8, width: 4, height: 4,
        borderColor: color, borderTopWidth: 1.4, borderLeftWidth: 1.4, transform: [{ rotate: '-45deg' }],
      }} />}
    </View>
  )
}
type Choose = (item: PanelItem) => void

function ItemRow({ agent, item, choose }: { agent: string; item: PanelItem; choose: Choose }) {
  const p = usePalette(), t = useCopy()
  const chat = isChat(item.kind)
  const access = chat && chatAccessLabel(agent, item)
  const status = item.status || item.kind === 'pr' || item.kind === 'agent' ? statusName(item.status) : undefined
  const info = [
    status, item.branch !== item.title && item.branch,
    access && t(access),
    !chat && item.detail,
  ].filter(Boolean).join(' · ')
  return (
    <Press style={s.row} onPress={() => choose(item)}>
      {chat ? <Dot size={6} color={running(item) ? p.live : p.muted} /> :
        <ItemIcon item={item} color={running(item) ? p.live : p.sub} />}
      <View style={u.fill}>
        <Text numberOfLines={2} style={[s.label, { color: p.text }]}>{item.title}</Text>
        {!!info && <Text numberOfLines={1} style={[u.small, { color: p.sub }]}>{info}</Text>}
      </View>
      <Icon icon="chevR" color={p.muted} size={13} />
    </Press>
  )
}

export function PanelGroup({ agent, items, choose, browse }: {
  agent: string; items: PanelItem[]; choose: Choose; browse: (kind: PanelKind) => void
}) {
  const p = usePalette(), t = useCopy()
  const [expanded, setExpanded] = useState(false)
  const kind = items[0].kind
  const title = groupTitle(kind, agent)
  const worker = kind === 'agent' || (kind === 'terminal' && items.length > 2)
  const chat = isChat(kind)
  const limit = chat ? 6 : 2
  const toggle = chat && items.length <= 18
  const statuses = worker ? statusCounts(items).map(([name, n]) => name + ' ' + n).join(' · ') : ''
  const attached = agent === 'cc' && kind === 'child' && items.some(x => x.status === 'attached')
  const active = items.find(running) ?? items[0]
  return (
    <View style={s.section}>
      <View style={u.line}>
        <Text accessibilityRole="header" style={[s.heading, u.fill, { color: p.text }]}>{title}</Text>
        <Text style={[u.small, { color: p.sub, fontVariant: ['tabular-nums'] }]}>{items.length}</Text>
      </View>
      {attached && <Text style={[u.small, { color: p.caution }]}>{t('panel.relayHint')}</Text>}
      <Card style={{ borderColor: p.border, borderWidth: 1 }}>
        {worker ? (
          <Press style={s.row} onPress={() => browse(kind)}>
            <View style={[s.badge, { backgroundColor: p.inset }]}>
              <Icon icon={symbols[kind]} size={15} color={p.sub} />
            </View>
            <View style={u.fill}>
              <Text numberOfLines={2} style={[s.label, { color: p.text }]}>{statuses}</Text>
              <Text numberOfLines={1} style={[u.small, { color: p.sub }]}>{active.title}</Text>
            </View>
            <Icon icon="chevR" color={p.muted} size={13} />
          </Press>
        ) : <>
          {items.slice(0, toggle && expanded ? undefined : limit).map((item, i) => (
            <View key={item.id}>
              {i > 0 && <Divider />}
              <ItemRow agent={agent} item={item} choose={choose} />
            </View>
          ))}
          {items.length > limit && <>
            <Divider />
            <Press style={u.line} expanded={toggle ? expanded : undefined}
              onPress={() => toggle ? setExpanded(!expanded) : browse(kind)}>
              <Text style={[s.label, { color: p.info }]}>
                {!toggle ? t('panel.viewAll') : expanded ? t('panel.collapse') : t('panel.more', { n: items.length - limit })}
              </Text>
              <Icon icon={toggle ? 'chevD' : 'chevR'} rotate={toggle && expanded ? 180 : 0} color={p.info} size={12} />
            </Press>
          </>}
        </>}
      </Card>
    </View>
  )
}

function ItemList({ agent, items, title, choose }: { agent: string; items: PanelItem[]; title: string; choose: Choose }) {
  const p = usePalette(), t = useCopy()
  const [query, search] = useState('')
  const [status, setStatus] = useState<string>()
  const list = useRef<FlatList<PanelItem>>(null)
  useEffect(() => { list.current?.scrollToOffset({ offset: 0, animated: false }) }, [query, status])
  const statuses = statusCounts(items)
  const rows = filterItems(items, query, status)
  const placeholder = t('panel.search', { section: title })
  return <>
    <View style={[s.search, { backgroundColor: p.inset }]}>
      <TextInput value={query} onChangeText={search} placeholder={placeholder} accessibilityLabel={placeholder}
        autoCapitalize="none" autoCorrect={false} maxLength={512} returnKeyType="search"
        placeholderTextColor={p.sub} style={[s.field, { color: p.text }]} />
      {!!query && <Press label={t('panel.clear')} style={u.center} onPress={() => search('')}>
        <Icon icon="close" size={14} color={p.sub} />
      </Press>}
    </View>
    {statuses.length > 1 && <View>
      <ScrollView horizontal showsHorizontalScrollIndicator={false} keyboardShouldPersistTaps="handled"
        contentContainerStyle={{ paddingHorizontal: 14, gap: 5 }}>
        {([[undefined, items.length], ...statuses] as const).map(([name, count]) => (
          <Press key={name === undefined ? 'all' : 'state:' + name} selected={status === name}
            onPress={() => setStatus(name)} style={u.center}>
            <View style={[s.filter, { backgroundColor: status === name ? p.text : p.inset }]}>
              <Text numberOfLines={1} style={[u.small, { color: status === name ? p.canvas : p.sub }]}>
                {name ?? t('panel.all')} {count}
              </Text>
            </View>
          </Press>
        ))}
      </ScrollView>
    </View>}
    <FlatList
      ref={list} data={rows} keyExtractor={x => x.id}
      keyboardShouldPersistTaps="handled" keyboardDismissMode="on-drag"
      contentContainerStyle={s.content} initialNumToRender={14}
      renderItem={({ item }) => <View style={{ backgroundColor: p.surface }}><ItemRow agent={agent} item={item} choose={choose} /></View>}
      ItemSeparatorComponent={Divider}
      ListEmptyComponent={<Text style={[u.note, { color: p.sub, textAlign: 'center' }]}>{t('filter.empty')}</Text>}
    />
  </>
}

function ItemDetails({ c, r, item, choose }: {
  c: Client; r: Room; item: PanelItem; choose: Choose
}) {
  const t = useCopy(), p = usePalette()
  const [failed, setFailed] = useState(false)
  const [copied, setCopied] = useState(false)
  const feedback = useMemo(() => new CopyFeedback(), [])
  useEffect(() => feedback.cancel, [feedback])
  const { url, kind, status, branch, title, detail } = item
  const current = () => c.active === r && c.panel.snapshot(r)?.panel?.items.includes(item)
  const open = async () => {
    if (!url || !isWebLink(url) || !current()) return
    setFailed(false)
    try { await Linking.openURL(url) } catch { setFailed(true) }
  }
  const copy = () => {
    if (url && current()) void feedback.copy(() => c.copy(url), setCopied)
  }
  return (
    <ScrollView contentContainerStyle={[s.content, { gap: 13 }]}>
      <View style={u.line}>
        <ItemIcon item={item} color={p.sub} />
        <Text style={[u.note, u.fill, { color: p.sub }]}>
          {[status && statusName(status), kind === 'agent' && t('panel.readOnly')].filter(Boolean).join(' · ') ||
            groupTitle(kind, r.agent)}
        </Text>
      </View>
      <Text selectable style={[u.h2, { color: p.text, lineHeight: 23 }]}>{title}</Text>
      {!!detail && <Text selectable style={[u.font, { color: p.sub }]}>{detail}</Text>}
      {!!branch && branch !== title && <Card style={s.link}>
        <Text style={[u.small, { color: p.sub }]}>{t('changes.branch')}</Text>
        <Text selectable style={[u.mono, { color: p.text }]}>{branch}</Text>
      </Card>}
      {isChat(kind) && !item.can_open && <Text style={[u.note, { color: p.sub }]}>{t('panel.noChat')}</Text>}
      {kind === 'agent' && item.can_open &&
        <Action text={t('panel.history')} onPress={() => choose(item)} />}
      {kind === 'worktree' && <Text style={[u.note, { color: p.sub }]}>{t('panel.worktreeHint')}</Text>}
      {kind === 'pr' && (!status || ['mentioned', 'unknown', 'event', 'merged-event'].includes(status)) &&
        <Text style={[u.note, { color: p.sub }]}>{t('panel.prHint')}</Text>}
      {!!url && <>
        <Card style={s.link}>
          <Text selectable style={[u.mono, { color: p.sub }]}>{url}</Text>
        </Card>
        <Action icon="globe" text={t('panel.link')} onPress={() => void open()} />
        <Action icon={copied ? 'check' : 'copy'} kind="soft" text={t(copied ? 'task.copied' : 'panel.copyLink')} onPress={copy} />
        {failed && <Text accessibilityLiveRegion="polite" style={[u.note, { color: p.danger }]}>{t('chat.message.openFailed')}</Text>}
      </>}
    </ScrollView>
  )
}

// Keep the list mounted while inspecting a result. A native modal owns the
// keyboard and back button, leaving both the chat and summary scroll intact.
export function PanelBrowser({ c, r, items, initial, onClose, open }: {
  c: Client; r: Room; items: PanelItem[]; initial?: PanelItem; onClose: () => void; open: Choose
}) {
  const safe = useSafeAreaInsets(), p = usePalette()
  const [item, setItem] = useState(initial)
  const title = groupTitle(items[0].kind, r.agent)
  const back = () => item && !initial ? setItem(undefined) : onClose()
  const choose = (row: PanelItem) => {
    Keyboard.dismiss()
    if (row.can_open && isChat(row.kind)) open(row)
    else setItem(row)
  }
  return (
    <Modal animationType="slide" statusBarTranslucent onRequestClose={back}>
      <View style={[u.fill, { paddingTop: safe.top, paddingBottom: safe.bottom, backgroundColor: p.canvas }]}>
        <KeyboardAvoidingView behavior="padding" style={s.page}>
          <Heading title={item ? title : title + ' · ' + items.length} back={back} closeRight={item && !initial ? onClose : undefined} />
          <View style={u.fill}>
            {!initial && <View style={u.fill} pointerEvents={item ? 'none' : 'auto'}
              accessibilityElementsHidden={!!item} importantForAccessibility={item ? 'no-hide-descendants' : 'auto'}>
              <ItemList agent={r.agent} items={items} title={title} choose={choose} />
            </View>}
            {item && <View style={[StyleSheet.absoluteFill, { backgroundColor: p.canvas }]}>
              <ItemDetails c={c} r={r} item={item} choose={open} />
            </View>}
          </View>
        </KeyboardAvoidingView>
      </View>
    </Modal>
  )
}

const s = StyleSheet.create({
  section: { gap: 7 },
  heading: { fontSize: 13, fontWeight: '600', marginLeft: 2 },
  row: { ...u.line, minHeight: 48, paddingHorizontal: 12, paddingVertical: 10, gap: 9 },
  label: { fontSize: 13, lineHeight: 19, fontWeight: '500' },
  badge: { ...u.center, width: 32, height: 32, borderRadius: 10 },
  page: { flex: 1, width: '100%', maxWidth: 660, alignSelf: 'center' },
  content: { padding: 15, gap: 0, paddingBottom: 30 },
  search: { ...u.line, borderRadius: 13, marginHorizontal: 15, marginTop: 12, paddingLeft: 12 },
  field: { ...u.fill, minHeight: 44, fontSize: 14 },
  filter: { paddingHorizontal: 13, paddingVertical: 6, borderRadius: 18, maxWidth: 220 },
  link: { gap: 4, padding: 14, marginVertical: 8 },
})
