import { LinearGradient } from 'expo-linear-gradient'
import { t, useCopy } from '../i18n.ts'
import { permissionIcons } from './permissionIcons'
import React, { createContext, useContext, useEffect, useRef } from 'react'
import {
  Animated,
  Easing,
  Image,
  KeyboardAvoidingView,
  Modal,
  Platform,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  View,
  useWindowDimensions,
  type Insets,
  type ViewStyle,
} from 'react-native'
import { useSafeAreaInsets } from 'react-native-safe-area-context'
import { names, phaseCopyKey, isLiveApproval, type Client, type Room } from '../data/client'

export const light = {
  dark: false,
  canvas: '#F4F5F7',
  canvasRgb: '244, 245, 247',
  surface: '#FFFFFF',
  inset: '#ECEEF2',
  bubble: '#EAECEF',
  code: '#F6F7F9',
  sidebar: '#FAFAFC',
  sidebarActive: 'rgba(0,0,0,0.075)',
  text: '#111113',
  sub: '#52525C',
  muted: '#8A8A94',
  sep: 'rgba(60,60,67,0.10)',
  border: 'rgba(0,0,0,0.08)',
  borderStrong: 'rgba(0,0,0,0.17)',
  fog: 'rgba(0,0,0,0.26)',
  live: '#16A34A',
  liveBg: 'rgba(22,163,74,0.10)',
  info: '#2563EB',
  infoBg: 'rgba(37,99,235,0.10)',
  warn: '#D97706',
  warnBg: 'rgba(217,119,6,0.12)',
  caution: '#9A4A12',
  cautionBg: 'rgba(154,74,18,0.08)',
  danger: '#DC2626',
  dangerBg: '#FEF2F2',
  purple: '#665dff',
}
export const dark: typeof light = {
  dark: true,
  canvas: '#0A0A0D',
  canvasRgb: '10, 10, 13',
  surface: '#16161B',
  inset: '#23232B',
  bubble: '#25252E',
  code: '#111116',
  sidebar: '#111116',
  sidebarActive: 'rgba(255,255,255,0.10)',
  text: '#F5F5F7',
  sub: '#A2A2AE',
  muted: '#767684',
  sep: 'rgba(255,255,255,0.09)',
  border: 'rgba(255,255,255,0.10)',
  borderStrong: 'rgba(255,255,255,0.20)',
  fog: 'rgba(0,0,0,0.56)',
  live: '#34D399',
  liveBg: 'rgba(52,211,153,0.14)',
  info: '#60A5FA',
  infoBg: 'rgba(96,165,250,0.14)',
  warn: '#FBBF24',
  warnBg: 'rgba(251,191,36,0.14)',
  caution: '#F59E0B',
  cautionBg: 'rgba(245,158,11,0.13)',
  danger: '#F87171',
  dangerBg: 'rgba(248,113,113,0.14)',
  purple: '#958bff',
}
export const Theme = createContext(light)
export const usePalette = () => useContext(Theme)
export function dockShadow(p: typeof light): ViewStyle {
  return {
    shadowColor: '#000000',
    shadowRadius: p.dark ? 16 : 12,
    shadowOpacity: p.dark ? 0.44 : 0.07,
    shadowOffset: { width: 0, height: p.dark ? 6 : 4 },
    elevation: p.dark ? 4 : 2,
  }
}
export function popShadow(p: typeof light): ViewStyle {
  return {
    shadowColor: '#0F172A',
    shadowRadius: p.dark ? 22 : 18,
    shadowOpacity: p.dark ? 0.56 : 0.14,
    shadowOffset: { width: 0, height: 8 },
    elevation: p.dark ? 8 : 5,
  }
}
export function BottomFade({ height = 92 }: { height?: number }) {
  const p = usePalette()
  const rgb = p.canvasRgb
  return (
    <LinearGradient
      colors={[`rgba(${rgb}, 0)`, `rgba(${rgb}, 0.90)`, `rgba(${rgb}, 1)`]}
      locations={[0, 0.58, 1]}
      pointerEvents="none"
      accessible={false}
      style={{ position: 'absolute', left: 0, right: 0, bottom: 0, height }}
    />
  )
}
const images = {
  ...permissionIcons,
  copy: require('../../assets/copy.png'),
  pencil: require('../../assets/pencil.png'),
  globe: require('../../assets/globe.png'),
  camera: require('../../assets/camera.png'),
  file: require('../../assets/file.png'),
  image: require('../../assets/image.png'),
  sliders: require('../../assets/sliders.png'),
  reset: require('../../assets/reset.png'),
  slash: require('../../assets/slash.png'),
  checkOpen: require('../../assets/checkOpen.png'),
  more: require('../../assets/more.png'),
  clock: require('../../assets/clock.png'),
  side: require('../../assets/side.png'),

  home: require('../../assets/home.png'),
  sessions: require('../../assets/sessions.png'),
  laptop: require('../../assets/laptop.png'),
  folder: require('../../assets/folder.png'),
  chatCircle: require('../../assets/chatCircle.png'),
  spark: require('../../assets/spark.png'),
  inbox: require('../../assets/inbox.png'),
  fastOutline: require('../../assets/fastOutline.png'),
  fastSolid: require('../../assets/fastSolid.png'),
  bolt: require('../../assets/bolt.png'),
  gear: require('../../assets/gear.png'),
  shield: require('../../assets/shield.png'),
  chevR: require('../../assets/chevR.png'),
  chevD: require('../../assets/chevD.png'),
  plus: require('../../assets/plus.png'),
  up: require('../../assets/up.png'),
  close: require('../../assets/close.png'),
  check: require('../../assets/check.png'),
  scan: require('../../assets/scan.png'),
}
export type Glyph = keyof typeof images
export function Icon({
  icon,
  size = 17,
  color,
  rotate = 0,
}: {
  icon: Glyph
  size?: number
  color?: string
  rotate?: number
}) {
  const p = usePalette()
  return (
    <Image
      accessible={false}
      source={images[icon]}
      style={{
        width: size,
        height: size,
        tintColor: color ?? p.text,
        transform: [{ rotate: `${rotate}deg` }],
      }}
    />
  )
}
export function AgentIcon({ agent, size = 18 }: { agent: string; size?: number }) {
  const p = usePalette()
  const icon =
    agent === 'codex'
      ? p.dark
        ? require('../../assets/codexDark.png')
        : require('../../assets/codexLight.png')
      : agent === 'cc'
        ? require('../../assets/claude.png')
        : agent === 'agy'
          ? require('../../assets/agy.png')
          : null
  return icon ? (
    <Image source={icon} accessible={false} style={{ width: size, height: size, borderRadius: 4 }} />
  ) : (
    <Icon icon="spark" size={size} />
  )
}
export const u = StyleSheet.create({
  fill: { flex: 1, minWidth: 0 },
  line: { flexDirection: 'row', alignItems: 'center', gap: 8 },
  center: { alignItems: 'center', justifyContent: 'center' },
  card: { borderRadius: 16, overflow: 'hidden' },
  row: { flexDirection: 'row', alignItems: 'center', minHeight: 46, paddingHorizontal: 14, gap: 10 },
  title: { fontWeight: '700', fontSize: 29, letterSpacing: -0.9 },
  h2: { fontWeight: '600', fontSize: 16, letterSpacing: -0.15 },
  font: { fontSize: 14, lineHeight: 21 },
  note: { fontSize: 13, lineHeight: 20 },
  small: { fontSize: 12, lineHeight: 17 },
  subhead: { marginLeft: 5, fontWeight: '600', fontSize: 13 },
  mono: { fontFamily: Platform.OS === 'ios' ? 'Menlo' : 'monospace', fontSize: 13, lineHeight: 21 },
  shadow: {
    shadowColor: '#0f172a',
    shadowRadius: 12,
    shadowOpacity: 0.09,
    shadowOffset: { width: 0, height: 4 },
    elevation: 2,
  },
  press: { opacity: 0.48 },
  dot: { width: 7, height: 7, borderRadius: 8 },
  ic: { width: 32, height: 32, borderRadius: 16, alignItems: 'center', justifyContent: 'center' },
  header: {
    paddingHorizontal: 10,
    minHeight: 50,
    alignItems: 'center',
    flexDirection: 'row',
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
})
export function Press({
  children,
  onPress,
  onLongPress,
  label,
  disabled,
  style,
  testID,
  selected,
  expanded,
  compact = false,
  hitSlop,
}: {
  children: React.ReactNode
  onPress: () => void
  onLongPress?: () => void
  label?: string
  disabled?: boolean
  style?: ViewStyle
  testID?: string
  selected?: boolean
  expanded?: boolean
  compact?: boolean
  hitSlop?: number | Insets
}) {
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={label}
      testID={testID}
      accessibilityState={{ disabled: !!disabled, selected, expanded }}
      disabled={disabled}
      hitSlop={hitSlop ?? (compact ? 6 : undefined)}
      onPress={onPress}
      onLongPress={onLongPress}
      delayLongPress={470}
      accessibilityActions={onLongPress ? [{ name: 'longpress', label: t('session.menu') }] : undefined}
      onAccessibilityAction={onLongPress ? e => { if (e.nativeEvent.actionName === 'longpress') onLongPress() } : undefined}
      style={({ pressed }) => [compact ? s.compact : s.min, style, pressed && u.press, disabled && s.off]}
    >
      {children}
    </Pressable>
  )
}
const s = StyleSheet.create({
  min: { minHeight: 44, minWidth: 44, justifyContent: 'center' },
  compact: { justifyContent: 'center' },
  off: { opacity: 0.42 },
})
export function Toggle({
  value,
  disabled,
  label,
  onChange,
}: {
  value: boolean
  disabled?: boolean
  label: string
  onChange: (next: boolean) => void
}) {
  const p = usePalette()
  const anim = useRef(new Animated.Value(value ? 1 : 0)).current
  useEffect(() => {
    Animated.timing(anim, {
      toValue: value ? 1 : 0,
      duration: 210,
      easing: Easing.bezier(0.22, 1.15, 0.36, 1),
      useNativeDriver: true,
    }).start()
  }, [value, anim])
  return (
    <Pressable
      accessibilityRole="switch"
      accessibilityLabel={label}
      accessibilityState={{ checked: value, disabled: !!disabled }}
      disabled={disabled}
      hitSlop={8}
      onPress={() => onChange(!value)}
      style={{
        width: 44,
        height: 26,
        borderRadius: 13,
        padding: 2,
        backgroundColor: value ? p.live : disabled ? (p.dark ? '#37373E' : '#E5E5EA') : p.borderStrong,
        flexShrink: 0,
        justifyContent: 'center',
      }}
    >
      <Animated.View
        style={{
          width: 22,
          height: 22,
          borderRadius: 11,
          backgroundColor: '#FFFFFF',
          boxShadow: disabled ? undefined : '0px 1px 4px rgba(0,0,0,0.22)',
          transform: [
            {
              translateX: anim.interpolate({
                inputRange: [0, 1],
                outputRange: [0, 18],
              }),
            },
          ],
        }}
      />
    </Pressable>
  )
}
export function Action({
  text,
  onPress,
  kind = 'main',
  disabled,
  icon,
  style,
}: {
  text: string
  onPress: () => void
  kind?: 'main' | 'soft' | 'danger' | 'dangerSolid' | 'bare'
  disabled?: boolean
  icon?: Glyph
  style?: ViewStyle
}) {
  const p = usePalette()
  const color =
    kind === 'main'
      ? p.canvas
      : kind === 'dangerSolid'
        ? '#FFFFFF'
        : kind === 'danger'
          ? p.danger
          : p.text
  return (
    <Press
      compact
      hitSlop={4}
      onPress={onPress}
      disabled={disabled}
      label={text}
      style={{
        ...u.line,
        justifyContent: 'center',
        borderRadius: 12,
        minHeight: 42,
        paddingHorizontal: 14,
        paddingVertical: 9,
        backgroundColor:
          kind === 'main'
            ? p.text
            : kind === 'bare'
              ? 'transparent'
              : kind === 'dangerSolid'
                ? p.danger
                : kind === 'danger'
                  ? p.dangerBg
                  : p.inset,
        ...style,
      }}
    >
      {icon && <Icon icon={icon} color={color} size={18} />}
      <Text style={{ fontSize: 14, fontWeight: '600', color, textAlign: 'center', flexShrink: 1 }}>
        {text}
      </Text>
    </Press>
  )
}
// Keep opacity on the painted leaf. A wrapper can flatten and remount as a
// session changes state, losing its native parent on Android Fabric (RN #60018).
export function Dot({ color, size = 7, dimmed }: { color: string; size?: number; dimmed?: boolean }) {
  return (
    <View style={{ width: size, height: size, borderRadius: size, backgroundColor: color, opacity: dimmed ? 0.45 : 1 }} />
  )
}
export function Card({ children, style }: { children: React.ReactNode; style?: ViewStyle }) {
  return <View style={[u.card, { backgroundColor: usePalette().surface }, style]}>{children}</View>
}
export function Divider() {
  return <View style={{ height: StyleSheet.hairlineWidth, backgroundColor: usePalette().sep }} />
}
export function Hint({
  title,
  text,
  action,
  onPress,
  danger = false,
}: {
  title?: string
  text: string
  action?: string
  onPress?: () => void
  danger?: boolean
}) {
  const p = usePalette()
  return (
    <View
      style={[
        u.line,
        {
          borderRadius: 15,
          paddingHorizontal: 12,
          paddingVertical: 10,
          backgroundColor: danger ? p.dangerBg : p.warnBg,
        },
      ]}
    >
      <Text
        accessibilityLiveRegion="polite"
        style={[u.note, u.fill, { color: danger ? p.danger : p.caution }]}
      >
        {!!title && <Text style={{ fontWeight: '600' }}>{title}{'\n'}</Text>}{text}
      </Text>
      {action && onPress && (
        <Press
          compact
          hitSlop={6}
          onPress={onPress}
          label={action}
          style={{
            backgroundColor: p.surface,
            borderRadius: 20,
            minHeight: 30,
            paddingHorizontal: 11,
            paddingVertical: 4,
          }}
        >
          <Text style={{ fontSize: 12, color: p.text, fontWeight: '600' }}>{action}</Text>
        </Press>
      )}
    </View>
  )
}
export function Connection({ client: c }: { client: Client }) {
  const t = useCopy()
  if (c.online || !c.current) return null
  return c.status === 'offline' ? (
    <Hint
      text={c.issue || t('connection.offlineFallback')}
      action={t('connection.reconnect')}
      onPress={() => void c.connect()}
    />
  ) : (
    <Hint text={c.status === 'syncing' ? t('connection.syncing') : t('connection.connecting')} />
  )
}
export function Sheet({
  title,
  children,
  close,
}: {
  title: string
  children: React.ReactNode
  close: () => void
}) {
  const t = useCopy()
  const p = usePalette(),
    safe = useSafeAreaInsets(),
    { height } = useWindowDimensions()
  return (
    <Modal statusBarTranslucent transparent animationType="fade" visible onRequestClose={close}>
      <KeyboardAvoidingView behavior="padding"
        style={{ flex: 1, backgroundColor: p.fog, justifyContent: 'flex-end' }}>
        <Pressable onPress={close} accessible={false} style={StyleSheet.absoluteFill} />
        <View
          accessibilityViewIsModal
          style={{
            backgroundColor: p.surface,
            borderTopLeftRadius: 26,
            borderTopRightRadius: 26,
            paddingBottom: safe.bottom + 15,
            maxHeight: height - safe.top - 16,
            alignSelf: 'center',
            width: '100%',
            maxWidth: 600,
          }}
        >
          <View
            style={[u.line, { paddingLeft: 20, paddingRight: 12, paddingTop: 14, paddingBottom: 8 }]}
          >
            <Text style={[u.h2, u.fill, { color: p.text }]}>{title}</Text>
            <Press compact hitSlop={8} style={u.ic} label={t('common.close')} onPress={close}>
              <View style={{ ...u.center, width: 26, height: 26, borderRadius: 13, backgroundColor: p.inset }}>
                <Icon icon="close" color={p.sub} size={14} />
              </View>
            </Press>
          </View>
          <ScrollView
            keyboardShouldPersistTaps="handled"
            contentContainerStyle={{ paddingHorizontal: 18, paddingBottom: 12, gap: 12 }}
          >
            {children}
          </ScrollView>
        </View>
      </KeyboardAvoidingView>
    </Modal>
  )
}
export function Heading({
  title,
  back,
  borderless = false,
  closeRight,
}: {
  title: string
  back?: () => void
  borderless?: boolean
  closeRight?: () => void
}) {
  const t = useCopy()
  const p = usePalette()
  return (
    <View
      style={[
        u.header,
        {
          borderBottomColor: borderless ? 'transparent' : p.sep,
          borderBottomWidth: borderless ? 0 : StyleSheet.hairlineWidth,
        },
      ]}
    >
      {back ? (
        <Press compact hitSlop={8} onPress={back} label={t('common.back')} style={u.ic}>
          <Icon icon="chevR" rotate={180} color={p.sub} />
        </Press>
      ) : (
        <View style={{ width: 32 }} />
      )}
      <Text numberOfLines={1} style={[u.h2, u.fill, { fontSize: 15.5, textAlign: 'center', color: p.text }]}>
        {title}
      </Text>
      {closeRight ? (
        <Press compact hitSlop={8} onPress={closeRight} label={t('common.close')} style={u.ic}>
          <Icon icon="close" color={p.sub} size={17} />
        </Press>
      ) : (
        <View style={{ width: 32 }} />
      )}
    </View>
  )
}
export function statusColor(r: Room, c: Client, p: typeof light) {
  return !c.online || r.phase === 'unknown'
    ? p.muted
    : r.phase === 'pending'
      ? p.warn
      : ['waiting', 'running'].includes(r.phase)
        ? p.live
        : r.phase === 'failed'
          ? p.danger
          : c.unread(r)
            ? p.info
            : p.muted
}
export function stateText(r: Room, c: Client) {
  if (!c.online) return t('status.offline')
  if (r.uncertain) return t('status.unconfirmed')
  if (r.phase === 'pending' && r.pending && !isLiveApproval(r.pending))
    return t('approval.expired')
  return r.phase === 'completed' && c.unread(r) ? t('status.unread') : t(phaseCopyKey[r.phase])
}
export const titleOf = (g: string) => names[g] ?? g
