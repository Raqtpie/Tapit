import { memo, useCallback, useEffect, useState } from 'react'
import { AccessibilityInfo, ActivityIndicator, Animated, StyleSheet, Text, View } from 'react-native'
import { Syntax } from './CodeSpans'
import { fileLanguage } from '../data/syntax'
import type { TurnStep } from '../data/telemetry'
import { useCopy } from '../i18n'
import { Dot, Icon, Press, u, usePalette } from './design'
import { activeStep, presentStep, timelineTitle, visibleSteps } from './timelinePresentation'

type Steps = { steps?: readonly TurnStep[] }
type Props = Steps & { completion?: string; running: boolean; onInspect?: () => void }
type StepProps = TurnStep & { expanded: boolean; toggle: (id: string, open: boolean) => void }

function StepIcon({ step, color }: { step: TurnStep; color: string }) {
  const p = usePalette()
  if (step.status === 'running') {
    return (
      <View style={[styles.icon, u.center]}>
        <ActivityIndicator color={p.live} size="small" style={{ transform: [{ scale: 0.62 }] }} />
      </View>
    )
  }
  if (step.tool === 'search') {
    return (
      <View style={styles.icon}>
        <View style={[styles.lens, { borderColor: color }]} />
        <View style={[styles.handle, { backgroundColor: color }]} />
      </View>
    )
  }
  if (step.tool === 'command') {
    return (
      <View style={[styles.terminal, { borderColor: color }]}>
        <Icon icon="chevR" size={8} color={color} />
        <View style={[styles.cursor, { backgroundColor: color }]} />
      </View>
    )
  }
  const icon = step.type === 'summary' ? 'spark'
    : step.tool === 'web' ? 'globe'
      : step.tool === 'agent' ? 'sessions'
        : step.tool === 'other' ? 'bolt' : 'file'
  return <Icon icon={icon} color={color} size={13} />
}

// Snapshot reads replace the array. Memoize individual primitive fields so
// an updated tool doesn't re-render every previous step during streaming.
const StepRow = memo(function StepRow({ expanded, toggle, ...step }: StepProps) {
  const p = usePalette()
  const t = useCopy()
  const { label, command, detail, duration, truncated } = presentStep(step, t)
  const hasDetail = !!command || !!detail
  const read = step.tool === 'read'
  const code = read || step.tool === 'command'
  const failed = step.status === 'failed'
  const color = failed ? p.danger : step.status === 'running' ? p.sub : p.muted
  const row = (
    <>
      <StepIcon step={step} color={color} />
      <Text
        numberOfLines={read && hasDetail && expanded ? undefined : 1}
        ellipsizeMode={read ? 'middle' : 'tail'}
        style={[u.fill, styles.label, { color }]}
      >
        {label}
      </Text>
      {!!duration && <Text style={[styles.duration, { color: p.muted }]}>{duration}</Text>}
      {hasDetail && <Icon icon="chevR" size={13} color={p.muted} rotate={expanded ? 90 : 0} />}
    </>
  )
  if (!hasDetail) return <View style={styles.row}>{row}</View>
  return (
    <View>
      <Press
        compact
        hitSlop={4}
        style={styles.row}
        label={[label, duration].filter(Boolean).join(' · ')}
        expanded={expanded}
        onPress={() => toggle(step.step_id, !expanded)}
      >
        {row}
      </Press>
      {expanded && (
        <View style={[styles.detail, { backgroundColor: p.surface, borderColor: p.border }]}>
          {!!command && (
            <Text selectable style={[styles.code, { color: p.text }]} textBreakStrategy="simple">
              $ <Syntax text={command} language="bash" />
            </Text>
          )}
          {!!detail && (
            <Text
              selectable
              style={[code ? styles.code : styles.prose, { color: failed ? p.danger : p.sub }]}
              textBreakStrategy="simple"
            >
              {read && step.output && !failed
                ? <Syntax text={detail} language={fileLanguage(step.summary ?? '')} />
                : detail}
            </Text>
          )}
          {truncated && <Text style={[styles.prose, { color: p.muted }]}>{t('timeline.truncated')}</Text>}
        </View>
      )}
    </View>
  )
})

function Timeline({ steps, completion, running, onInspect }: Props & { steps: readonly TurnStep[] }) {
  const p = usePalette()
  const t = useCopy()
  // Show progress while it arrives, keeping the user's explicit choice
  // through snapshot replacements. A different turn gets its own state.
  const [choice, setChoice] = useState<boolean>()
  const [openSteps, setOpenSteps] = useState(() => new Set<string>())
  const toggle = useCallback((id: string, open: boolean) => {
    if (open) onInspect?.()
    setChoice(true)
    setOpenSteps((prior) => {
      const next = new Set(prior)
      if (open) next.add(id)
      else next.delete(id)
      return next
    })
  }, [onInspect])
  const expanded = choice ?? running
  const label = timelineTitle(steps, t)
  const summary = [label, completion].filter(Boolean).join(' · ')
  return (
    <View style={styles.timeline}>
      <Press
        compact
        style={styles.trigger}
        label={t('timeline.toggle', { summary })}
        expanded={expanded}
        onPress={() => {
          if (!expanded) onInspect?.()
          setChoice(!expanded)
        }}
      >
        <Text style={[styles.label, { flexShrink: 1, color: p.muted }]} numberOfLines={1}>
          {label}
        </Text>
        {!!completion && (
          <Text style={[styles.label, { flexShrink: 1, color: p.muted }]} numberOfLines={1}>· {completion}</Text>
        )}
        <Icon icon="chevR" size={13} color={p.muted} rotate={expanded ? 90 : 0} />
      </Press>
      {expanded && (
        <View style={[styles.tree, { borderLeftColor: p.sep }]}>
          {steps.map((step) => (
            <StepRow
              key={step.step_id}
              {...step}
              expanded={openSteps.has(step.step_id)}
              toggle={toggle}
            />
          ))}
        </View>
      )}
    </View>
  )
}

export const TurnTimeline = memo(function TurnTimeline({ steps, completion, running, onInspect }: Props) {
  const p = usePalette()
  const rows = visibleSteps(steps, running)
  if (!rows?.length) {
    return completion
      ? <Text style={[styles.label, { color: p.muted, marginBottom: 4 }]}>{completion}</Text>
      : null
  }
  return (
    <Timeline
      key={JSON.stringify([rows[0].session_id, rows[0].turn_id])}
      steps={rows}
      completion={completion}
      running={running}
      onInspect={onInspect}
    />
  )
})

function Pulse({ color }: { color: string }) {
  const [pulse] = useState(() => new Animated.Value(0))
  useEffect(() => {
    const loop = Animated.loop(Animated.timing(pulse, {
      toValue: 1, duration: 2000, useNativeDriver: true, isInteraction: false,
    }))
    let pending = true
    const update = (reduced: boolean) => {
      pending = false
      loop.stop()
      loop.reset()
      if (!reduced) loop.start()
    }
    const sub = AccessibilityInfo.addEventListener('reduceMotionChanged', update)
    void AccessibilityInfo.isReduceMotionEnabled().then((reduced) => {
      if (pending) update(reduced)
    }, () => {})
    return () => {
      pending = false
      sub.remove()
      loop.stop()
    }
  }, [pulse])
  return (
    <View style={u.dot}>
      <Animated.View
        style={[u.dot, {
          position: 'absolute',
          backgroundColor: color,
          opacity: pulse.interpolate({ inputRange: [0, 0.1, 0.65, 1], outputRange: [0, 0.4, 0, 0] }),
          transform: [{ scale: pulse.interpolate({ inputRange: [0, 1], outputRange: [1, 3.2] }) }],
        }]}
      />
      <Dot color={color} />
    </View>
  )
}

export const LiveStep = memo(function LiveStep({ steps, fallback }: Steps & { fallback: string }) {
  const t = useCopy()
  const p = usePalette()
  const current = activeStep(steps)
  if (!current) {
    return (
      <>
        <Dot color={p.live} />
        <Text style={[u.note, u.fill, { color: p.sub }]}>{fallback}</Text>
      </>
    )
  }
  const { label } = presentStep(current, t)
  return (
    <View style={[styles.live, { backgroundColor: p.surface, borderColor: p.border }]}>
      <Pulse color={p.live} />
      <Text accessibilityLiveRegion="polite" numberOfLines={1} style={[styles.liveLabel, { color: p.sub }]}>
        {label}
      </Text>
    </View>
  )
})

const styles = StyleSheet.create({
  timeline: { alignSelf: 'stretch', marginBottom: 4 },
  trigger: { ...u.line, justifyContent: 'flex-start', minHeight: 22, gap: 5 },
  label: { fontSize: 12.5, lineHeight: 18, fontVariant: ['tabular-nums'] },
  tree: { marginTop: 8, marginLeft: 6, paddingLeft: 12, borderLeftWidth: 1.5, gap: 7 },
  row: { ...u.line, gap: 7 },
  duration: { opacity: 0.85, fontSize: 11, fontVariant: ['tabular-nums'] },
  detail: {
    marginTop: 6, paddingVertical: 8, paddingHorizontal: 11, gap: 3, maxWidth: '100%',
    borderRadius: 13, borderWidth: 1,
    shadowColor: '#000', shadowOpacity: 0.03, shadowOffset: { width: 0, height: 1 }, shadowRadius: 3,
  },
  code: { fontFamily: u.mono.fontFamily, fontSize: 11, lineHeight: 17 },
  prose: { fontSize: 12, lineHeight: 19 },
  live: {
    ...u.fill, ...u.line, paddingVertical: 8, paddingHorizontal: 12, borderRadius: 13, borderWidth: 1,
    shadowColor: '#000', shadowOpacity: 0.03, shadowOffset: { width: 0, height: 1 }, shadowRadius: 3,
  },
  liveLabel: { ...u.fill, ...u.mono, fontSize: 12, lineHeight: 18 },
  icon: { width: 13, height: 13 },
  lens: { width: 9, height: 9, borderWidth: 1, borderRadius: 5, top: 1, left: 1 },
  handle: { width: 5, height: 1, left: 8, top: 1, transform: [{ rotate: '45deg' }] },
  terminal: { width: 13, height: 11, borderRadius: 3, borderWidth: 1, justifyContent: 'center' },
  cursor: { width: 3, height: 1, position: 'absolute', right: 1, bottom: 2 },
})
