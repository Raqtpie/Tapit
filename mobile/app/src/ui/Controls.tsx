import { useStore } from 'zustand'
import { useCopy, uiLocale } from '../i18n.ts'
import { changeBranch, DetailsTelemetry, type OpenChanges } from './Diff'
import { ProjectList } from './ProjectList'
import type { DrawerBack } from './ChatDrawerHost'
import { SessionPanel } from './SessionPanel'
import type { FileTarget } from '../data/replyFiles'
import { permissionDetails } from './Permissions'
import { parseSlash } from '../data/slashCommands'
import { clockLabel } from '../data/messageTime'
import { modelInfo, modelLabel } from './modelPresentation'
import { latestAssistant } from './conversationPreview'
import React, { useEffect, useRef, useState } from 'react'
import {
  Animated,
  Easing,
  KeyboardAvoidingView,
  Modal,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  View,
  useWindowDimensions,
} from 'react-native'
import { useSafeAreaInsets } from 'react-native-safe-area-context'
import type { Client, Room, Queued, Entry } from '../data/client'
import {
  Action,
  AgentIcon,
  Card,
  Divider,
  Dot,
  Icon,
  Press,
  popShadow,
  titleOf,
  u,
  usePalette,
} from './design'

type Props = { c: Client; r: Room; close: () => void }
export type Jump = 'home' | 'devices' | 'pending' | 'settings'
export function Float({
  bottom,
  children,
  close,
  dialog = false,
}: {
  bottom: number
  children: React.ReactNode
  close: () => void
  dialog?: boolean
}) {
  const p = usePalette(),
    safe = useSafeAreaInsets(),
    { height } = useWindowDimensions()
  const pos = useRef(new Animated.Value(0)).current
  useEffect(() => {
    Animated.timing(pos, {
      toValue: 1,
      duration: 210,
      easing: Easing.bezier(0.22, 1.12, 0.36, 1),
      useNativeDriver: true,
    }).start()
  }, [pos])
  const y = Math.min(height * 0.55, bottom + safe.bottom + 24)
  return (
    <Modal statusBarTranslucent transparent onRequestClose={dialog ? () => {} : close}>
      <View style={dialog ? [u.fill, u.center] : u.fill}>
        <Pressable
          onPress={dialog ? undefined : close}
          accessible={false}
          style={[StyleSheet.absoluteFill, { backgroundColor: p.fog }]}
        />
        <Animated.View
          accessibilityViewIsModal
          style={{
            position: dialog ? 'relative' : 'absolute',
            bottom: dialog ? 0 : y,
            width: '100%',
            maxWidth: dialog ? 410 : 720,
            alignSelf: 'center',
            paddingHorizontal: 14,
            maxHeight: height - (dialog ? safe.bottom : y) - safe.top - 24,
            opacity: pos,
            transform: [
              { translateY: pos.interpolate({ inputRange: [0, 1], outputRange: [12, 0] }) },
              { scale: pos.interpolate({ inputRange: [0, 1], outputRange: [0.96, 1] }) },
            ],
          }}
        >
          <ScrollView
            style={[
              popShadow(p),
              {
                borderRadius: 24,
                backgroundColor: p.surface,
                borderWidth: 1,
                borderColor: p.border,
              },
            ]}
            contentContainerStyle={{ padding: 15, gap: 11 }}
            keyboardShouldPersistTaps="handled"
          >
            {children}
          </ScrollView>
        </Animated.View>
      </View>
    </Modal>
  )
}
export function Drawer({
  c,
  r,
  close,
  left,
  back,
  showDetails,
  openFile,
  width,
  progress,
  jump,
  openChanges,
  stop,
}: {
  openChanges: OpenChanges
  left: boolean
  back: DrawerBack
  showDetails?: boolean
  openFile: (file: FileTarget) => void
  width: number
  progress: Animated.Value
  jump: (v: Jump) => void
  stop: () => void
} & Props) {
  useStore(c.store, (s) => s.workspace)
  const t = useCopy()
  const p = usePalette()
  const [name, select] = useState(r.agent),
    [only, filter] = useState(false)
  const g = c.group(name)
  const tx = React.useMemo(() => progress.interpolate({ inputRange: [0, 1], outputRange: [left ? -width : width, 0] }), [progress, left, width])
  const fog = React.useMemo(() => progress.interpolate({ inputRange: [0, 1], outputRange: [0, 0.92] }), [progress])
  const pending = c.all.filter((x) => x.phase === 'pending').length
  useEffect(() => {
    if (left && c.online) return c.management.watchDrawer(r, name)
  }, [c, r, left, name, c.online, left && r.phase])
  const multiAgents = c.groups.length > 1
  return (
    <View style={StyleSheet.absoluteFill} accessibilityViewIsModal>
      <Animated.View
        style={[
          StyleSheet.absoluteFill,
          {
            backgroundColor: p.fog,
            opacity: fog,
          },
        ]}
      >
        <Pressable
          accessibilityRole="button"
          accessibilityLabel={t('drawer.closeA11y')}
          onPress={close}
          style={StyleSheet.absoluteFill}
        />
      </Animated.View>
      <Animated.View
        style={{
          width,
          paddingTop: 8,
          paddingBottom: 14,
          height: '100%',
          alignSelf: left ? 'flex-start' : 'flex-end',
          transform: [{ translateX: tx }],
          backgroundColor: p.sidebar,
          borderRightWidth: left ? StyleSheet.hairlineWidth : 0,
          borderLeftWidth: left ? 0 : StyleSheet.hairlineWidth,
          borderColor: p.border,
        }}
      >
        {left ? (
          <>
            <View style={{ paddingHorizontal: 12, gap: 9, paddingBottom: 10 }}>
              <View style={{ ...u.line, backgroundColor: p.inset, borderRadius: 12, padding: 3, gap: 3 }}>
                {c.groups.map((a) => (
                  <Press
                    compact
                    hitSlop={4}
                    key={a.name}
                    label={titleOf(a.name)}
                    selected={name === a.name}
                    onPress={() => select(a.name)}
                    style={{
                      ...u.line,
                      justifyContent: 'center',
                      flex: multiAgents ? (a.name === 'codex' ? 0.86 : 1.12) : 1,
                      height: 30,
                      gap: 4,
                      borderRadius: 9,
                      paddingHorizontal: 5,
                      backgroundColor: a === g ? p.surface : 'transparent',
                    }}
                  >
                    <AgentIcon agent={a.name} size={13} />
                    <Text
                      style={{
                        fontWeight: a === g ? '600' : '500',
                        color: a === g ? p.text : p.sub,
                        fontSize: 11,
                        flexShrink: 1,
                      }}
                      numberOfLines={1}
                      adjustsFontSizeToFit
                    >
                      {titleOf(a.name)}
                    </Text>
                  </Press>
                ))}
              </View>
              <View style={{ ...u.line, gap: 6 }}>
                {(['home', 'pending'] as const).map((key) => {
                  const warnTint = key === 'pending' && pending > 0
                  return (
                    <Press
                      compact
                      hitSlop={4}
                      key={key}
                      style={{
                        ...u.line,
                        ...u.fill,
                        height: 34,
                        borderRadius: 10,
                        paddingHorizontal: 10,
                        justifyContent: 'flex-start',
                        backgroundColor: warnTint ? p.warnBg : p.surface,
                        borderWidth: 1,
                        borderColor: warnTint ? 'transparent' : p.border,
                      }}
                      onPress={() => {
                        close()
                        jump(key)
                      }}
                    >
                      <Icon
                        icon={key === 'home' ? 'home' : 'shield'}
                        size={14}
                        color={warnTint ? p.warn : p.sub}
                      />
                      <Text
                        style={{
                          ...u.fill,
                          fontSize: 12.5,
                          fontWeight: warnTint ? '600' : '500',
                          color: warnTint ? p.warn : p.text,
                        }}
                      >
                        {key === 'home' ? t('nav.home') : t('home.card.pending')}
                      </Text>
                      {key === 'pending' && (
                        <Text
                          style={{
                            color: warnTint ? p.warn : p.muted,
                            fontSize: 12,
                            fontWeight: '600',
                            fontVariant: ['tabular-nums'],
                          }}
                        >
                          {c.actionsKnown ? pending : '—'}
                        </Text>
                      )}
                    </Press>
                  )
                })}
              </View>
            </View>
            <Divider />
            <ScrollView
              contentContainerStyle={{ paddingTop: 8, paddingHorizontal: 12, paddingBottom: 24, gap: 14 }}
            >
              {g && <ProjectList c={c} g={g} close={close} activeOnly={only} generalOnly />}
              <View style={{ gap: 8 }}>
                <View
                  style={{ ...u.line, paddingLeft: 6, paddingRight: 4, justifyContent: 'space-between' }}
                >
                  <Text style={{ fontSize: 12.5, fontWeight: '500', color: p.muted }}>
                    {t('drawer.details.project')}
                  </Text>
                  <Press
                    compact
                    hitSlop={8}
                    label={t('drawer.filterActiveA11y')}
                    selected={only}
                    onPress={() => filter(!only)}
                    style={{
                      ...u.center,
                      width: 24,
                      height: 24,
                      borderRadius: 6,
                      backgroundColor: only ? p.inset : 'transparent',
                    }}
                  >
                    <Icon icon="sliders" size={15} color={only ? p.text : p.muted} />
                  </Press>
                </View>
                {g && <ProjectList c={c} g={g} close={close} activeOnly={only} />}
              </View>
            </ScrollView>
            <Divider />
            <View style={{ ...u.line, paddingHorizontal: 12, paddingTop: 10, paddingBottom: 4 }}>
              <Press
                compact
                hitSlop={6}
                style={{ ...u.line, ...u.fill, paddingVertical: 4, paddingHorizontal: 4 }}
                onPress={() => {
                  close()
                  jump('devices')
                }}
              >
                <Icon icon="laptop" color={p.muted} size={15} />
                <Text numberOfLines={1} style={[u.small, u.fill, { color: p.muted }]}>
                  {c.current?.name}
                </Text>
                <Dot color={c.online ? p.live : p.warn} />
                <Text style={[u.small, { color: p.muted, fontVariant: ['tabular-nums'] }]}>
                  {c.online ? (c.latency ? c.latency + 'ms' : t('device.online')) : t('status.offline')}
                </Text>
              </Press>
              <Press
                compact
                hitSlop={8}
                style={{
                  ...u.center,
                  width: 28,
                  height: 28,
                  borderRadius: 8,
                  backgroundColor: p.inset,
                }}
                label={t('nav.settings')}
                onPress={() => {
                  close()
                  jump('settings')
                }}
              >
                <Icon icon="gear" size={15} color={p.sub} />
              </Press>
            </View>
          </>
        ) : (
          <SessionPanel key={r.key} c={c} r={r} close={close} back={back}
            openFile={openFile} openChanges={openChanges} showDetails={showDetails}>
            <SessionDetails c={c} r={r} close={close} openChanges={openChanges} stop={stop} />
          </SessionPanel>
        )}
      </Animated.View>
    </View>
  )
}

function SessionDetails({ c, r, close, stop, openChanges }: Props & {
  stop: () => void
  openChanges: OpenChanges
}) {
  const p = usePalette(), t = useCopy()
  const m = modelInfo(c, r, p.dark)
  const ccDesktop = r.agent === 'cc' && !!r.id && !c.isCLI(r)
  const inherited = (r.agent === 'agy' || ccDesktop) && r.pick ? c.hostModel(r) : undefined
  useEffect(() => {
    void c.permissions.read(r)
    if (r.agent === 'agy' || ccDesktop) void c.modelSettings.read(r)
  }, [c, r, ccDesktop])
  const desktopModel = inherited && c.availableModels(r).find(x => x.id === inherited.model)
  const reported = latestAssistant(r.history, 'model')?.model
  const reportedModel = c.availableModels(r).find(x => x.id === reported)
  const details = [
    [t('drawer.details.device'), c.current?.name],
    [t('drawer.details.agent'), titleOf(r.agent)],
    [t('drawer.details.project'), c.projectName(r)],
    ...(changeBranch(r) ? [[t('changes.branch'), changeBranch(r)]] : []),
    [t('drawer.details.selection'), m.label],
    ...(inherited ? [[
      t(ccDesktop ? 'drawer.details.desktopSelection' : r.id && c.thread(r)?.steps !== 0 ? 'drawer.details.submittedModel' : 'drawer.details.startDefault'),
      modelLabel(desktopModel?.name || inherited.model, inherited.effort) +
        (ccDesktop && !inherited.effort && desktopModel?.efforts.length ? ' · ' + t('model.default') : ''),
    ]] : []),
    [t('drawer.details.reportedModel'), r.agent === 'codex' ? '—' : reportedModel?.name || reported],
    ...permissionDetails(c, r),
  ]
  return (
    <ScrollView contentContainerStyle={{ padding: 14, gap: 12 }}>
      <Card style={{ padding: 13, gap: 10, borderColor: p.border, borderWidth: 1 }}>
        {details.map(([k, v]) => (
          <View key={k} style={u.line}>
            <Text style={[u.small, { color: p.muted }]}>{k}</Text>
            <Text
              selectable
              style={[u.small, u.fill, { fontWeight: '500', textAlign: 'right', color: p.text }]}
            >
              {v || '—'}
            </Text>
          </View>
        ))}
      </Card>
      <DetailsTelemetry c={c} r={r} open={openChanges} />
      {(!!r.id || c.worktree.supported(r)) && (
        <Action
          text={t(r.id ? 'common.resync' : 'common.refresh')}
          kind="soft"
          style={{ minHeight: 38, borderRadius: 11 }}
          onPress={() => {
            close()
            void c.refresh()
          }}
        />
      )}
      {c.canStopRelated(r) ? (
        <Action
          text={t('drawer.details.stopWithRelated')}
          kind="danger"
          style={{ minHeight: 38, borderRadius: 11 }}
          onPress={stop}
        />
      ) : null}
    </ScrollView>
  )
}

export function Queue({ c, r, edit }: { c: Client; r: Room; edit: (item: Queued) => void }) {
  const { turn, version } = r
  const queue = useStore(c.store, (s) => s.queue)
  const { removeQueued } = useStore(c.store, (s) => s.actions)
  const t = useCopy()
  const p = usePalette(),
    [fold, setFold] = useState(false)
  if (!queue?.items.length) return null
  return (
    <View style={{ borderBottomColor: p.sep, borderBottomWidth: StyleSheet.hairlineWidth, paddingBottom: 6, marginBottom: 2 }}>
      <View style={{ ...u.line, gap: 4 }}>
        <Press
          compact
          hitSlop={6}
          style={{ ...u.line, ...u.fill, minHeight: 28, gap: 6, justifyContent: 'flex-start' }}
          onPress={() => setFold(!fold)}
        >
          <Icon icon="clock" size={13} color={p.muted} />
          <Text style={{ fontSize: 12, fontWeight: '600', color: p.sub }}>
            {queue.paused
              ? t('queue.pausedCount', { count: queue.items.length })
              : t('queue.queuedCount', { count: queue.items.length })}
          </Text>
          <Text numberOfLines={1} style={{ fontSize: 11.5, flex: 1, color: p.muted }}>
            {queue.paused
              ? (r.phase === 'pending' || r.phase === 'running') && t('queue.pausedHint')
              : t('queue.orderHint')}
          </Text>
          <Icon icon="chevD" size={12} color={p.muted} rotate={fold ? -90 : 0} />
        </Press>
        {queue.paused && (
          <Press
            compact
            hitSlop={6}
            label={t('queue.resume')}
            disabled={!c.canPost(r)}
            onPress={() => void c.advance(r)}
            style={{ paddingHorizontal: 4, minHeight: 28 }}
          >
            <Text style={{ fontSize: 12, fontWeight: '600', color: p.info }}>{t('queue.resume')}</Text>
          </Press>
        )}
      </View>
      {!fold && (
        <ScrollView keyboardShouldPersistTaps="handled" style={{ maxHeight: 114 }}>
          {queue.items.map((item, i) => (
            <View key={i} style={{ ...u.line, minHeight: 34, gap: 6 }}>
              <Text style={{ color: p.muted, fontSize: 12, width: 14, textAlign: 'center', fontVariant: ['tabular-nums'] }}>
                {i + 1}
              </Text>
              <Press compact hitSlop={4} style={{ ...u.fill, paddingVertical: 5 }} onPress={() => edit(item)}>
                <Text style={{ fontSize: 13, lineHeight: 18, color: p.text }} numberOfLines={1}>
                  {item.attachments?.length ? item.attachments.map(f => f.name).join(', ') + ' · ' : ''}{item.text}
                </Text>
              </Press>
              <Press
                compact
                hitSlop={8}
                label={t('queue.editA11y', { index: i + 1 })}
                style={{ ...u.center, width: 28, height: 28 }}
                onPress={() => edit(item)}
              >
                <Icon icon="pencil" size={14} color={p.muted} />
              </Press>
              {c.canSteer(r, item) && (
                <Press compact hitSlop={3} label={t('queue.steerA11y', { index: i + 1 })}
                  style={{ ...u.center, width: 28, height: 28 }} onPress={() => void c.steer(r, item, turn, version)}>
                  <Icon icon="up" rotate={90} size={16} color={p.sub} />
                </Press>
              )}
              <Press
                compact
                hitSlop={8}
                label={t('queue.removeA11y', { index: i + 1 })}
                style={{ ...u.center, width: 28, height: 28 }}
                onPress={() => removeQueued(r, item)}
              >
                <Icon icon="close" size={14} color={p.muted} />
              </Press>
            </View>
          ))}
        </ScrollView>
      )}
    </View>
  )
}
export function MessageEditor({ c, r, item, close }: Props & { item: Queued | Entry }) {
  const { editQueued } = useStore(c.store, (s) => s.actions)
  useStore(c.store, (s) => s.queue)
  const t = useCopy()
  const p = usePalette()
  const [value, change] = useState(item.text)
  const [literal, keep] = useState<{ item: Queued; value: string; version: number }>()
  const [height, measure] = useState(100)
  const safe = useSafeAreaInsets()
  const history = 'role' in item
  const stamp = history ? clockLabel(item.sent_at_ms, uiLocale()) : ''
  const title = history ? t('editor.titleMessage') : t('editor.titleQueued')
  const { version } = r
  const command = !history && !!parseSlash(value)
  const needsChoice = command && (literal?.item !== item || literal.value !== value || literal.version !== version)
  const action = needsChoice ? t('slash.keep') : !history
    ? t('editor.save')
    : r.draft
      ? t('editor.appendDraft')
      : t('editor.useDraft')
  const apply = () => {
    if (history) {
      if (!c.fillDraft(r, value)) return
    } else if (needsChoice) {
      keep({ item, value, version })
      return
    } else if (!editQueued(r, item, value, literal)) return
    close()
  }
  return (
    <Modal transparent onRequestClose={close} animationType="fade" statusBarTranslucent>
      <KeyboardAvoidingView
        style={{
          flex: 1,
          justifyContent: 'flex-end',
          backgroundColor: p.fog,
          paddingTop: safe.top + 10,
          paddingHorizontal: 14,
        }}
        behavior="padding"
      >
        <Pressable accessible={false} onPress={close} style={StyleSheet.absoluteFill} />
        <View
          style={[
            u.card,
            popShadow(p),
            {
              backgroundColor: p.surface,
              borderRadius: 24,
              borderWidth: 1,
              borderColor: p.border,
              marginBottom: Math.max(16, safe.bottom),
              flexShrink: 1,
              width: '100%',
              maxWidth: 580,
              alignSelf: 'center',
            },
          ]}
        >
          <ScrollView
            keyboardShouldPersistTaps="handled"
            contentContainerStyle={{ padding: 16, gap: 13 }}
          >
            <View style={u.line}>
              <Text style={[u.h2, u.fill, { color: p.text }]}>{title}</Text>
              {!!stamp && (
                <Text style={{ fontSize: 12, color: p.muted, fontVariant: ['tabular-nums'] }}>{stamp}</Text>
              )}
            </View>
            <TextInput
              autoFocus
              value={value}
              accessibilityLabel={t('editor.inputA11y')}
              onChangeText={next => { keep(undefined); change(next) }}
              multiline
              textAlignVertical="top"
              onContentSizeChange={(e) => measure(Math.round(e.nativeEvent.contentSize.height))}
              style={{
                color: p.text,
                fontSize: 15,
                lineHeight: 23,
                backgroundColor: p.code,
                borderColor: p.border,
                borderWidth: StyleSheet.hairlineWidth,
                borderRadius: 14,
                padding: 12,
                height: Math.max(100, Math.min(height, 230)),
              }}
            />
            {command && <Text style={[u.note, { color: p.sub }]}>{t('slash.queue')}</Text>}
            {history && (
              <Text style={{ fontSize: 12.5, lineHeight: 19, color: p.sub }}>
                {r.draft ? t('editor.appendHint') : t('editor.fillHint')}
              </Text>
            )}
            <View style={{ ...u.line, gap: 9 }}>
              <Action text={t('common.cancel')} kind="soft" style={{ flex: 1, borderRadius: 14 }} onPress={close} />
              <Action
                text={action}
                style={{ flex: 1.55, borderRadius: 14 }}
                disabled={!value.trim() || (history ? !!r.action : !r.queue.includes(item) || (command && !r.paused))}
                onPress={apply}
              />
            </View>
          </ScrollView>
        </View>
      </KeyboardAvoidingView>
    </Modal>
  )
}
