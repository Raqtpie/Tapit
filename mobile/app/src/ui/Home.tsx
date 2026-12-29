import { useEffect, useState } from 'react'
import { LayoutAnimation, RefreshControl, ScrollView, Text, View } from 'react-native'
import { useStore } from 'zustand'
import { t, useCopy } from '../i18n.ts'
import type { Client } from '../data/client'
import { desktopStartHint } from '../data/startRecovery'
import { AgentIcon, BottomFade, Card, Connection, Dot, Hint, Icon, Press, dockShadow, titleOf, u, usePalette } from './design'
import { Devices } from './Devices'
import { Overview } from './Overview'
import { ProjectList } from './ProjectList'
import { filtered, type Filter } from './sessionFilters'

export { FilterList } from './FilterList'
export { Settings, type Mode } from './Settings'
export type { Filter } from './sessionFilters'

export type Tab = 'home' | 'sessions' | 'devices'
type Props = { c: Client; setTab: (key: Tab) => void; pair: () => void; settings: () => void }
const tabs = () =>
  [
    ['home', t('nav.home'), 'home'],
    ['sessions', t('nav.sessions'), 'sessions'],
    ['devices', t('nav.devices'), 'laptop'],
  ] as const

function Top({ c, tab, setTab, pair, settings }: Props & { tab: Tab }) {
  const t = useCopy()
  const p = usePalette()
  return (
    <View style={{ ...u.line, gap: 6, minHeight: 48, paddingTop: 4, paddingHorizontal: 2 }}>
      <Text style={[u.title, u.fill, { color: p.text }]}>
        {tab === 'home' ? '' : tabs().find((t) => t[0] === tab)?.[1]}
      </Text>
      {tab === 'devices' ? (
        <Press
          compact
          hitSlop={7}
          onPress={pair}
          style={{
            ...u.line,
            gap: 4,
            height: 30,
            paddingHorizontal: 10,
            backgroundColor: p.surface,
            borderColor: p.border,
            borderRadius: 15,
            borderWidth: 1,
          }}
          label={t('home.addDevice')}
        >
          <Icon icon="plus" size={14} color={p.text} />
          <Text style={{ color: p.text, fontSize: 12, fontWeight: '600' }}>{t('home.addDevice')}</Text>
        </Press>
      ) : (
        <Press
          compact
          hitSlop={7}
          label={t('home.switchComputerA11y', { name: c.current?.name ?? '' })}
          onPress={() => setTab('devices')}
          style={{ maxWidth: '58%' }}
        >
          <View
            style={[
              u.line,
              {
                height: 30,
                gap: 6,
                borderRadius: 15,
                paddingHorizontal: 10,
                backgroundColor: p.surface,
                borderColor: p.border,
                borderWidth: 1,
              },
            ]}
          >
            <Dot color={c.online ? p.live : p.warn} />
            <Text
              numberOfLines={1}
              style={{ color: p.sub, fontWeight: '600', fontSize: 12, flexShrink: 1 }}
            >
              {c.current?.name}
            </Text>
          </View>
        </Press>
      )}
      <Press compact hitSlop={7} label={t('nav.settings')} onPress={settings}>
        <View
          style={{
            ...u.center,
            width: 30,
            height: 30,
            borderRadius: 15,
            borderWidth: 1,
            borderColor: p.border,
            backgroundColor: p.surface,
          }}
        >
          <Icon icon="gear" color={p.sub} size={15} />
        </View>
      </Press>
    </View>
  )
}

function Tree({ c }: { c: Client }) {
  const t = useCopy()
  const p = usePalette()
  return (
    <>
      {!c.groups.length && c.online && (
        <Hint
          text={t('sessions.noAgents')}
          action={t('common.refresh')}
          onPress={() => void c.refresh()}
        />
      )}
      {c.groups.map((g) => {
        const open = c.expanded('agent', g.name)
        const startHint = open && desktopStartHint(g, c.online)
        return (
          <View key={g.name} style={{ gap: 7 }}>
            <View style={{ ...u.line, justifyContent: 'space-between', paddingHorizontal: 4 }}>
              <Press
                compact
                hitSlop={6}
                style={{ ...u.line, gap: 6, minHeight: 24 }}
                expanded={open}
                label={t('sessions.agentProjectsA11y', { agent: titleOf(g.name) })}
                onPress={() => {
                  LayoutAnimation.configureNext(LayoutAnimation.Presets.easeInEaseOut)
                  c.toggleGroup('agent', g.name)
                }}
              >
                <AgentIcon agent={g.name} size={16} />
                <Text style={{ fontSize: 13, fontWeight: '600', color: p.sub }}>{titleOf(g.name)}</Text>
              </Press>
              <Text style={[u.small, { color: p.muted, fontVariant: ['tabular-nums'] }]}>
                {g.partial ? '—' : g.sessions.length}
              </Text>
            </View>
            {startHint && (
              <Hint
                text={t(startHint)}
                action={t('common.refresh')}
                onPress={() => void c.refresh()}
              />
            )}
            {open && (
              <Card>
                <ProjectList c={c} g={g} />
              </Card>
            )}
            {g.partial && (
              <Hint
                text={t('sessions.partialProjects')}
                action={t('common.retry')}
                onPress={() => void c.refresh()}
              />
            )}
          </View>
        )
      })}
    </>
  )
}

export function Dashboard(props: Props & { tab: Tab; filter: (f: Filter) => void; covered: boolean }) {
  useStore(props.c.store, (s) => props.covered ? null : s.workspace)
  const t = useCopy()
  const { c, tab, setTab } = props,
    p = usePalette()
  const [refreshing, setRefreshing] = useState(false)
  useEffect(() => {
    if (!props.covered && tab === 'sessions' && c.online) return c.management.watchSessions()
    if (!props.covered && tab === 'devices' && c.online) void c.refreshDevices()
  }, [c, props.covered, tab, c.online, c.current?.device])
  return (
    <View style={u.fill}>
      <ScrollView
        key={tab + '-' + c.current?.device}
        showsVerticalScrollIndicator={false}
        contentContainerStyle={{
          flexGrow: 1,
          paddingTop: 6,
          paddingHorizontal: 16,
          paddingBottom: tab === 'sessions' ? 104 : 98,
          gap: tab === 'home' ? 2 : 16,
        }}
        refreshControl={
          <RefreshControl
            refreshing={refreshing}
            tintColor={p.muted}
            onRefresh={() => {
              setRefreshing(true)
              void c.refresh().finally(() => setRefreshing(false))
            }}
          />
        }
      >
        <Top {...props} />
        <Connection client={c} />
        {!!c.notice && (
          <Hint
            text={c.notice}
            action={t('common.ok')}
            onPress={() => c.clearNotice()}
          />
        )}
        {tab === 'home' ? (
          <Overview c={c} filter={props.filter} />
        ) : tab === 'sessions' ? (
          <Tree c={c} />
        ) : (
          <Devices c={c} onSelected={() => setTab('home')} />
        )}
      </ScrollView>
      <BottomFade height={92} />
      <View
        style={[
          u.line,
          dockShadow(p),
          {
            position: 'absolute',
            bottom: 16,
            left: 18,
            right: 18,
            height: 54,
            padding: 4,
            gap: 4,
            borderRadius: 99,
            backgroundColor: p.surface,
            borderWidth: 1,
            borderColor: p.border,
          },
        ]}
      >
        {tabs().map(([key, label, icon]) => (
          <Press
            compact
            key={key}
            label={label}
            selected={key === tab}
            style={{
              ...u.fill,
              ...u.line,
              justifyContent: 'center',
              height: 44,
              borderRadius: 99,
              gap: 6,
              backgroundColor: tab === key ? p.inset : 'transparent',
            }}
            onPress={() => setTab(key)}
          >
            <Icon icon={icon} color={tab === key ? p.text : p.muted} size={16} />
            <Text
              style={{
                color: tab === key ? p.text : p.muted,
                fontSize: 13,
                fontWeight: tab === key ? '600' : '500',
              }}
            >
              {label}
            </Text>
            {key === 'home' && tab !== 'home' && filtered(c, 'pending').length > 0 && (
              <Dot color={p.warn} size={6} />
            )}
          </Press>
        ))}
      </View>
    </View>
  )
}
