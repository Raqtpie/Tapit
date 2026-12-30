import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Animated, Image, Easing, LayoutAnimation, PanResponder, StyleSheet, Text, View } from 'react-native'
import { useCopy } from '../i18n'
import type { Client, Model, Room } from '../data/client'
import { effortPoint, effortTrack, holdDuration } from './effortTrack'
import { effortPreset } from '../data/modelSettings'
import { displayRoute, effortTone, level, modelInfo } from './modelPresentation'
import { Action, Card, Icon, Press, u, usePalette } from './design'

type Props = { c: Client; r: Room; close: () => void }

function Rail({
  c,
  r,
  m,
  initial,
  onSelect,
  preview,
}: {
  c: Client
  r: Room
  m: Model
  initial: number
  onSelect: (i: number) => void
  preview: (i?: number) => void
}) {
  const t = useCopy()
  const p = usePalette(),
    pos = useRef(new Animated.Value(initial)).current
  const [width, setWidth] = useState(0)
  const [liveIdx, setLiveIdx] = useState(initial)
  const dragging = useRef(false)
  const current = useRef(initial)
  const track = effortTrack(r.agent, m.efforts, width)
  const { max, last, gap, travel, hasInfinity } = track
  const charge = useRef(new Animated.Value(0)).current
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const latest = useRef({ track, initial, onSelect, preview })
  useLayoutEffect(() => {
    latest.current = { track, initial, onSelect, preview }
  })
  useEffect(() => () => {
    clearTimeout(timer.current)
    charge.stopAnimation()
  }, [charge])
  const responder = useMemo(() => {
    let startX = 0, fromInfinity = false, moved = false, locked = false
    const cancelCharge = () => {
      if (timer.current) clearTimeout(timer.current)
      timer.current = undefined
      charge.setValue(0)
    }
    const show = (step: number) => {
      if (step !== current.current) {
        c.haptic()
        current.current = step
        setLiveIdx(step)
        latest.current.preview(step)
      }
    }
    const settle = (step: number, commit: boolean) => {
      dragging.current = false
      cancelCharge()
      show(step)
      Animated.spring(pos, { toValue: step, useNativeDriver: false, friction: 10, tension: 220 }).start()
      latest.current.preview()
      if (commit) latest.current.onSelect(step)
    }
    const move = (x: number) => {
      const { track } = latest.current
      moved ||= Math.abs(startX - x) > 5
      if (fromInfinity && !moved) return
      const hit = effortPoint(track, x, locked)
      locked = track.hasInfinity && hit.tier === track.max
      show(hit.tier)
      pos.setValue(hit.index)
      if (!hit.charge) return cancelCharge()
      if (timer.current) return
      Animated.timing(charge, { toValue: 1, duration: holdDuration, useNativeDriver: false, easing: Easing.linear }).start()
      timer.current = setTimeout(() => {
        timer.current = undefined
        if (!dragging.current) return
        locked = true
        show(track.max)
        Animated.spring(pos, { toValue: track.max, useNativeDriver: false, friction: 9, tension: 260 }).start()
      }, holdDuration)
    }
    return PanResponder.create({
      onStartShouldSetPanResponder: () => !c.modelSettings.changing(r),
      onMoveShouldSetPanResponder: () => !c.modelSettings.changing(r),
      onPanResponderTerminationRequest: () => false,
      onPanResponderGrant: (ev) => {
        const { track, initial } = latest.current
        dragging.current = true
        startX = ev.nativeEvent.locationX
        fromInfinity = track.hasInfinity && startX > track.ultra + 24
        locked = track.hasInfinity && initial === track.max
        moved = false
        move(startX)
      },
      onPanResponderMove: (_, g) => move(startX + g.dx),
      onPanResponderRelease: (_, g) => {
        const { track, initial } = latest.current
        move(startX + g.dx)
        const step = fromInfinity && !moved ? (initial === track.max ? track.last : track.max) : current.current
        settle(step, true)
      },
      onPanResponderTerminate: () => settle(latest.current.initial, false),
    })
  }, [c, r, pos, charge])
  const submitting = c.modelSettings.changing(r)
  useEffect(() => {
    if (dragging.current || submitting || initial === current.current) return
    current.current = initial
    setLiveIdx(initial)
    Animated.timing(pos, {
      toValue: initial,
      duration: 320,
      easing: Easing.bezier(0.22, 1, 0.36, 1),
      useNativeDriver: false,
    }).start()
  }, [initial, pos, submitting, liveIdx])
  const dx = pos.interpolate({
    inputRange: hasInfinity ? [0, last, max] : [0, max],
    outputRange: hasInfinity ? [0, travel, travel + gap] : [0, travel],
    extrapolate: 'clamp',
  })
  const persistent = hasInfinity && liveIdx === max
  const activeEffort = m.efforts[liveIdx] ?? ''
  const startColor = effortTone(r.agent, 0, p.dark, m.efforts[0] ?? '')
  const color = effortTone(r.agent, liveIdx / last, p.dark, activeEffort)
  const gradient = persistent ? 'linear-gradient(105deg, #241059, #4C1D95, #6B3FA0)' : 'linear-gradient(105deg, ' + startColor + ', ' + color + ')'
  const glimmer = useRef(new Animated.Value(0)).current
  useEffect(() => {
    const animation = Animated.loop(
      Animated.sequence([
        Animated.timing(glimmer, { toValue: 1, duration: 2000, useNativeDriver: true }),
        Animated.timing(glimmer, { toValue: 0, duration: 1700, useNativeDriver: true }),
      ]),
    )
    animation.start()
    return () => animation.stop()
  }, [glimmer])
  return (
    <View
      accessible
      accessibilityRole="adjustable"
      accessibilityLabel={t('model.effort')}
      accessibilityValue={{ min: 0, max, now: liveIdx, text: level(activeEffort) }}
      accessibilityActions={[{ name: 'increment' }, { name: 'decrement' }]}
      onAccessibilityAction={(e) => {
        const n = Math.min(
          max,
          Math.max(0, current.current + (e.nativeEvent.actionName === 'increment' ? 1 : -1)),
        )
        current.current = n
        setLiveIdx(n)
        Animated.timing(pos, {
          toValue: n,
          duration: 220,
          easing: Easing.bezier(0.22, 1, 0.36, 1),
          useNativeDriver: false,
        }).start()
        onSelect(n)
      }}
      onLayout={(e) => setWidth(e.nativeEvent.layout.width)}
      {...responder.panHandlers}
      style={{ height: 42, justifyContent: 'center', marginTop: 2 }}
    >
      <View
        pointerEvents="none"
        style={{
          height: 36,
          borderRadius: 18,
          backgroundColor: 'transparent',
          justifyContent: 'center',
        }}
      >
        <View style={{ position: 'absolute', left: 0, right: gap, height: 36, borderRadius: 18,
          backgroundColor: p.dark ? '#262630' : '#EEEEF3' }} />
        <Animated.View
          style={{
            position: 'absolute',
            width: Animated.add(dx, 38),
            height: 36,
            left: 0,
            borderRadius: 18,
            backgroundColor: color,
            experimental_backgroundImage: gradient,
            overflow: 'hidden',
          }}
        >
          <Animated.View
            style={{
              ...StyleSheet.absoluteFill,
              opacity: glimmer.interpolate({ inputRange: [0, 1], outputRange: [0.55, 1] }),
              transform: [
                { translateX: glimmer.interpolate({ inputRange: [0, 1], outputRange: [0, 7] }) },
              ],
            }}
          >
            {Array.from({ length: 48 }, (_, i) => (
              <View
                key={i}
                style={{
                  position: 'absolute',
                  left: ((((i + 3) * 109.3) % 67) / 67) * width,
                  top: 3 + ((((i + 1) * 53.6) % 23) / 23) * 29,
                  width: i % 5 ? 1.5 : 2.1,
                  height: i % 5 ? 1.5 : 2.1,
                  borderRadius: 1.5,
                  backgroundColor: 'white',
                  opacity: i % 3 ? 0.42 : 0.82,
                }}
              />
            ))}
          </Animated.View>
        </Animated.View>
        <View style={{ ...u.line, marginLeft: 17, marginRight: gap + 17, opacity: persistent ? 0 : 1, justifyContent: 'space-between' }}>
          {m.efforts.slice(0, last + 1).map((v, i) => (
            <View
              key={v}
              style={{
                width: 4,
                height: 4,
                borderRadius: 2,
                backgroundColor: i < liveIdx ? 'rgba(255,255,255,0.45)' : p.borderStrong,
              }}
            />
          ))}
        </View>
        <Animated.View
          style={{
            position: 'absolute',
            left: 0,
            transform: [{ translateX: dx }],
            height: 38,
            width: 38,
            borderRadius: 19,
            backgroundColor: p.dark ? '#F8F8FA' : '#FFFFFF',
            borderColor: p.dark ? 'rgba(255,255,255,0.16)' : 'rgba(15,23,42,0.11)',
            borderWidth: 1,
            shadowColor: '#0F172A',
            shadowRadius: 5,
            shadowOpacity: p.dark ? 0.42 : 0.14,
            shadowOffset: { width: 0, height: 2 },
            elevation: 3,
          }}
        />
        {hasInfinity && (
          <View style={{ ...u.center, position: 'absolute', right: 0, width: 38, height: 38, borderRadius: 19, elevation: 4, zIndex: 4, backgroundColor: p.dark ? '#F8F8FA' : '#FFFFFF', borderWidth: 1, borderColor: p.border }}>
            <Image source={require('../../assets/infinity.png')} resizeMode="contain"
              style={{ width: 20, height: 12, tintColor: persistent ? '#4C1D95' : '#6B6B76' }} />
            <Animated.View style={{ position: 'absolute', left: 8, width: charge.interpolate({ inputRange: [0, 1], outputRange: [0, 20] }), overflow: 'hidden' }}>
              <Image source={require('../../assets/infinity.png')} resizeMode="contain"
                style={{ width: 20, height: 12, tintColor: '#4C1D95' }} />
            </Animated.View>
          </View>
        )}
      </View>
    </View>
  )
}
export function Models({ c, r, close }: Props) {
  useEffect(() => { void c.refreshModels(r) }, [c, r])
  const t = useCopy()
  const p = usePalette(),
    all = c.availableModels(r),
    selected = modelInfo(c, r, p.dark)
  const labelCounts = new Map<string, number>()
  if (r.agent === 'cc') for (const model of all) {
    labelCounts.set(model.name, (labelCounts.get(model.name) ?? 0) + 1)
  }
  const [preview, setPreview] = useState<number>()
  const [choose, setChoose] = useState(false)
  const slideAnim = useRef(new Animated.Value(0)).current
  const resetSpin = useRef(new Animated.Value(0)).current
  const switchTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  useEffect(() => () => { if (switchTimer.current) clearTimeout(switchTimer.current) }, [])

  // A pending desktop confirmation must not select a different model in
  // the effort pane. Draft choices and confirmed settings share one source.
  const m = selected.model ?? all[0]
  if (!m) return <Action text={t('common.back')} onPress={close} />
  const currentEffortId = effortPreset(m.efforts ?? [], selected.model?.id === m.id ? selected.effort : undefined)
  const cli = c.isCLI(r)
  const defaultLabel = t(cli ? 'model.cliDefaults' : 'model.desktopDefaults')
  // Reset only clears an unsent override. Inherited settings and shared
  // Desktop settings that have already been applied have nothing to reset.
  const canReset = !!r.pick && !r.action && !c.permissions.changing(r) && !c.modelSettings.changing(r)
  const i = Math.max(0, m.efforts?.indexOf(currentEffortId) ?? 0)
  const hero = preview ?? i
  const frac = m.efforts.length > 1 ? hero / Math.max(1, effortTrack(r.agent, m.efforts, 0).last) : 1
  const color = effortTone(r.agent, frac, p.dark, m.efforts[hero] ?? currentEffortId)
  const cornerBtn = { ...u.center, width: 28, height: 28, borderRadius: 14, backgroundColor: p.inset }

  const transitionPane = (nextChoose: boolean) => {
    LayoutAnimation.configureNext(LayoutAnimation.Presets.easeInEaseOut)
    slideAnim.setValue(nextChoose ? 18 : -18)
    setChoose(nextChoose)
    Animated.timing(slideAnim, {
      toValue: 0,
      duration: 220,
      easing: Easing.bezier(0.22, 1, 0.36, 1),
      useNativeDriver: true,
    }).start()
  }

  const handleReset = () => {
    if (!canReset || !r.pick || c.active !== r) return
    if (switchTimer.current) clearTimeout(switchTimer.current)
    resetSpin.setValue(0)
    Animated.timing(resetSpin, {
      toValue: 1,
      duration: 420,
      easing: Easing.bezier(0.22, 1, 0.36, 1),
      useNativeDriver: true,
    }).start()
    c.haptic()
    void c.choose(r)
  }

  const set = (model: Model, effort: string) => {
    void c.choose(r, { model: model.id, effort })
  }

  const noSelection = (cli || r.agent === 'cc') && !selected.model
  const showModelList = choose || noSelection || m.efforts.length < 2
  if (showModelList)
    return (
      <Animated.View style={{ gap: 11, transform: [{ translateX: slideAnim }] }}>
        <View style={[u.line, { paddingHorizontal: 2 }]}>
          <Press
            compact
            hitSlop={8}
            label={t('common.back')}
            style={u.ic}
            onPress={() => {
              if (noSelection || m.efforts.length < 2) close()
              else transitionPane(false)
            }}
          >
            <View style={cornerBtn}>
              <Icon icon="chevR" size={13} rotate={180} color={p.sub} />
            </View>
          </Press>
          <Text style={[u.h2, u.fill, { color: p.text, fontSize: 15, textAlign: 'center' }]}>
            {t('model.select')}
          </Text>
          <Press compact hitSlop={8} label={t('common.close')} style={u.ic} onPress={close}>
            <View style={cornerBtn}>
              <Icon icon="close" size={13} color={p.sub} />
            </View>
          </Press>
        </View>
        <Card style={{ backgroundColor: p.code, padding: 5, gap: 2 }}>
          {all.map((model) => {
            const route = displayRoute(r.agent, model.id, model.name)
            const duplicate = (labelCounts.get(model.name) ?? 0) > 1 && model.name !== model.id
            const subtitle = duplicate ? [route.provider, model.id].filter(Boolean).join(' · ') : route.provider
            const isSel = model.id === selected.model?.id
            return (
              <Press
                compact
                style={{
                  ...u.line,
                  justifyContent: 'space-between',
                  paddingHorizontal: 11,
                  paddingVertical: 9,
                  borderRadius: 12,
                  backgroundColor: isSel ? p.surface : 'transparent',
                }}
                key={model.id}
                label={duplicate ? model.name + ' · ' + model.id : model.name}
                selected={isSel}
                onPress={() => {
                  const e = model.efforts ?? []
                  set(model, effortPreset(e, selected.effort))
                  if (switchTimer.current) clearTimeout(switchTimer.current)
                  switchTimer.current = setTimeout(() => {
                    if (e.length >= 2) transitionPane(false)
                    else close()
                  }, 120)
                }}
              >
                <View style={{ ...u.fill, gap: 1 }}>
                  <Text
                    numberOfLines={1}
                    style={{
                      fontSize: 14,
                      lineHeight: 19,
                      color: isSel ? p.text : p.sub,
                      fontWeight: isSel ? '600' : '400',
                    }}
                  >
                    {route.name}
                  </Text>
                  {!!subtitle && <Text style={{ fontSize: 11.5, color: p.muted }}>{subtitle}</Text>}
                </View>
                {isSel && (
                  <View
                    style={{
                      ...u.center,
                      width: 18,
                      height: 18,
                      borderRadius: 9,
                      backgroundColor: color,
                    }}
                  >
                    <Icon icon="check" size={11} color="#FFFFFF" />
                  </View>
                )}
              </Press>
            )
          })}
          {(!!selected.model || !!r.pick) && (
            <Press
              compact
              style={{ paddingHorizontal: 11, paddingVertical: 8, borderRadius: 10 }}
              disabled={!canReset}
              onPress={() => {
                if (!canReset || !r.pick || c.active !== r) return
                handleReset()
                close()
              }}
              label={defaultLabel}
            >
              <Text style={[u.small, { color: p.muted }]}>{defaultLabel}</Text>
            </Press>
          )}
        </Card>
      </Animated.View>
    )

  const fastPick = c.selectedModel(r) ?? { model: m.id, effort: currentEffortId }
  const fast = c.fastEnabled(r, fastPick)
  const warnQuota = m.efforts.length >= 3 && frac >= 0.72
  return (
    <Animated.View style={{ gap: 11, transform: [{ translateX: slideAnim }] }}>
      <View style={{ ...u.line, alignItems: 'flex-start' }}>
        {c.canFast(r, fastPick) ? (
          <Press compact hitSlop={6} label={t('model.fast')} selected={fast}
            disabled={!!r.action || !!r.uncertain || c.permissions.changing(r) || c.modelSettings.changing(r)}
            style={{ ...u.center, width: 32, height: 32, borderRadius: 10,
              backgroundColor: fast ? (p.dark ? 'rgba(56,189,248,0.16)' : p.inset) : 'transparent' }}
            onPress={() => {
              c.haptic()
              void c.chooseFast(r, !fast, fastPick)
            }}>
            <Icon icon={fast ? 'fastSolid' : 'fastOutline'} size={18}
              color={fast ? (p.dark ? '#38BDF8' : '#0070F3') : p.muted} />
          </Press>
        ) : <View style={{ width: 32 }} />}
        <View style={{ ...u.fill, alignItems: 'center', gap: 2 }}>
          <Text style={{ fontSize: 19, lineHeight: 24, fontWeight: '500', letterSpacing: -0.3, color }}>
            {cli && !selected.effort ? t('model.default') : level(m.efforts[hero]) || t('model.default')}
          </Text>
          {m.efforts[hero] !== 'persistent' && <Press
            compact
            hitSlop={6}
            label={t('model.select')}
            style={{ ...u.line, gap: 4, minHeight: 26, paddingHorizontal: 8, borderRadius: 99 }}
            onPress={() => transitionPane(true)}
          >
            <Text style={{ fontSize: 13.5, fontWeight: '500', color: p.sub, flexShrink: 1 }} numberOfLines={1}>
              {r.agent === 'codex' ? displayRoute(r.agent, m.id, m.name).name : m.name}
            </Text>
            <Icon icon="chevR" size={12} color={p.muted} />
          </Press>}
          {warnQuota || fast ? (
            <Text style={{ fontSize: 12, color: p.muted, marginTop: 1, textAlign: 'center' }}>{fast ? t('model.fastUsage') : t('model.higherUsage')}</Text>
          ) : !selected.model || (r.agent === 'cc' && !selected.effort) ? (
            <Text style={{ fontSize: 12, color: p.muted, marginTop: 1 }}>{t('model.dragHint')}</Text>
          ) : null}
        </View>
        <Press compact hitSlop={8} style={u.ic} disabled={!canReset}
          label={t(cli ? 'model.resetCliA11y' : 'model.resetA11y')} onPress={handleReset}>
          <Animated.View
            style={{
              transform: [
                {
                  rotate: resetSpin.interpolate({
                    inputRange: [0, 1],
                    outputRange: ['0deg', '-360deg'],
                  }),
                },
              ],
            }}
          >
            <Icon icon="reset" size={17} color={p.muted} />
          </Animated.View>
        </Press>
      </View>
      {m.efforts.length > 1 && c.capability(r, 'message.effort') && (
        <Rail key={m.id + ':' + m.efforts.join(',')} preview={setPreview} c={c} r={r} m={m} initial={i} onSelect={(n) => set(m, m.efforts[n])} />
      )}
    </Animated.View>
  )
}
