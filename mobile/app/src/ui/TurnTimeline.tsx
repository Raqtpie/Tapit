import { Component, memo, useCallback, useEffect, useState, type ReactNode } from 'react'
import { AccessibilityInfo, ActivityIndicator, Animated, FlatList, StyleSheet, Text, View } from 'react-native'
import { Syntax } from './CodeSpans'
import { fileLanguage } from '../data/syntax'
import type { TurnStep } from '../data/telemetry'
import type { Entry } from '../data/session'
import { useCopy } from '../i18n'
import { Dot, Icon, Press, u, usePalette } from './design'
import { activeStep, presentStep, timelineSummary, visibleSteps, type TimelinePhase } from './timelinePresentation'

import type { Client, Room } from '../data/client'
import type { FileTarget } from '../data/replyFiles'
import { AssistantMarkdown } from './AssistantMarkdown'
import { thumbnailSize, UploadedImage } from './Attachments'
import { activityRows, timelineIdentity, viewFiles, type ActivityRow, type ViewFile } from './turnActivity'

type ActivityContext = {
  c: Client; r: Room; choices: Map<string, boolean>
  open: (file: FileTarget) => void; exclude: () => void
}
export type TimelineActivity = { activity?: ActivityContext; entries?: readonly Entry[]; currentTurn?: string }
type Steps = { steps?: readonly TurnStep[] }
type Props = Steps & TimelineActivity & { phase?: TimelinePhase; reply?: Entry; onInspect?: () => void }
type StepProps = TurnStep & { expanded: boolean; toggle: (id: string, open: boolean) => void }

// A broken activity item must leave the answer and composer usable. Remount
// on a new turn instead of retrying the same failing tree on every poll.
class ActivityBoundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false }
  static getDerivedStateFromError() {
    return { failed: true }
  }
  render() {
    return this.state.failed ? <ActivityUnavailable /> : this.props.children
  }
}

function ActivityUnavailable() {
  const t = useCopy()
  const p = usePalette()
  return <Text style={[u.note, { color: p.muted }]}>{t('timeline.unavailable')}</Text>
}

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

function Viewed({ activity, files, count }: { activity: ActivityContext; files: ViewFile[]; count: number }) {
  const p = usePalette()
  const t = useCopy()
  const originals = files.map(f => f.original)
  const missing = Math.max(0, count - files.length)
  return <View style={{ gap: 7, alignSelf: 'stretch' }}>
    <View style={[u.line, { gap: 7 }]}>
      <Icon icon="image" size={14} color={p.muted} />
      <Text style={[styles.label, { color: p.muted }]}>{t('timeline.viewed', { count })}</Text>
      {!!missing && <Text style={[styles.label, { color: p.muted, flexShrink: 1 }]}>{t('timeline.missingImages', { count: missing })}</Text>}
    </View>
    {/* A horizontal list inside a transcript cell can otherwise grow to the
        entire vertical scroll extent on Android, pushing later rows offscreen. */}
    {!!files.length && <FlatList
      style={{ height: thumbnailSize.height, flexGrow: 0, flexShrink: 0 }}
      horizontal data={files} initialNumToRender={5} windowSize={3} maxToRenderPerBatch={5}
      showsHorizontalScrollIndicator={false} contentContainerStyle={{ gap: 7 }}
      keyExtractor={(file, i) => file.original.id + '-' + i}
      renderItem={({item, index}) => {
        const label = t('timeline.openImage', { index: index + 1, count: files.length })
        const open = () => activity.open({ uri: item.original.uri, ref: item.original, gallery: originals, index })
        return item.preview
          ? <UploadedImage c={activity.c} r={activity.r} {...item.preview} thumbnail={label} open={open} />
          : <Press compact label={label} onPress={open} style={{ ...u.center, ...thumbnailSize, borderRadius: 9, backgroundColor: p.inset }}>
              <Icon icon="image" size={20} color={p.muted} />
            </Press>
      }}
    />}
  </View>
}

export function ActivityImages({ activity, entries }: { activity: ActivityContext; entries: readonly Entry[] }) {
  return <Viewed activity={activity} files={entries.flatMap(viewFiles)}
    count={entries.reduce((total, e) => total + (e.process?.viewed ?? 0), 0)} />
}

function BriefStep({ row, expanded, toggle }: {
  row: Extract<ActivityRow, {type: 'summary'}>; expanded: boolean; toggle: StepProps['toggle']
}) {
  const p = usePalette()
  const t = useCopy()
  const {step, count, actions} = row
  const {label, duration} = presentStep(step, t)
  const command = step.tool === 'command'
  const named = command && (actions.size > 1 || !actions.has(''))
  const expandable = named && count > 1
  const title = count === 1 ? label : command
    ? t('timeline.commands', { count }) : t('timeline.repeated', { action: label, count })
  const text = command ? title + ' · ' + t(named ? 'timeline.brief' : 'timeline.unsynced') : title
  const content = <>
    <StepIcon step={step} color={p.muted} />
    <Text numberOfLines={2} style={[styles.label, u.fill, {color: p.muted}]}>{text}</Text>
    {count === 1 && duration && step.duration_ms !== 0 ? <Text style={[styles.duration, {color: p.muted}]}>{duration}</Text> : null}
    {expandable && <Icon icon="chevR" size={13} color={p.muted} rotate={expanded ? 90 : 0} />}
  </>
  if (!expandable) return <View style={styles.row}>{content}</View>
  return <View>
    <Press compact hitSlop={4} label={text} expanded={expanded} style={styles.row}
      onPress={() => toggle(step.step_id, !expanded)}>{content}</Press>
    {expanded && <View style={[styles.detail, {backgroundColor: p.surface, borderColor: p.border}]}>
      {Array.from(actions, ([action, n]) => <Text key={action} style={[styles.label, {color:p.sub}]}>
        {action ? t('timeline.repeated', {action, count:n}) : t('timeline.unnamed', {count:n})}
      </Text>)}
      <Text style={[styles.prose, {color:p.muted}]}>{t('timeline.summaryOnly')}</Text>
    </View>}
  </View>
}

const dotSize = 5

function TimelineLabel({ text, phase, expanded }: { text: string; phase?: TimelinePhase; expanded?: boolean }) {
  const p = usePalette()
  const color = phase === 'failed' ? p.danger : phase === 'cancelled' ? p.warn : p.muted
  return (
    <>
      <View style={styles.marker}>
        {phase === 'running' ? <Pulse color={p.live} /> : <Dot color={color} size={dotSize} />}
      </View>
      <Text style={[styles.label, { flexShrink: 1, color: p.muted }]} numberOfLines={2}>
        {text}
      </Text>
      {expanded !== undefined && <Icon icon="chevR" size={13} color={p.muted} rotate={expanded ? 90 : 0} />}
    </>
  )
}

function Timeline({ rows, phase, summary, onInspect, activity, identity }: Props & { rows: ActivityRow[]; summary: string; identity: string }) {
  const p = usePalette()
  const t = useCopy()
  // Show progress while it arrives, keeping the user's explicit choice
  // through snapshot replacements. A different turn gets its own state.
  const [choice, choose] = useState<boolean | undefined>(() => activity?.choices.get(identity))
  const choices = activity?.choices
  const setChoice = useCallback((open: boolean) => {
    choices?.set(identity, open)
    choose(open)
  }, [choices, identity])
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
  }, [onInspect, setChoice])
  const expanded = choice ?? (phase !== 'completed')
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
        <TimelineLabel text={summary} phase={phase} expanded={expanded} />
      </Press>
      {expanded && (
        <View style={[styles.tree, { borderLeftColor: p.sep }]}>
          {rows.map((row, index) => {
            if (row.type === 'step') return <StepRow key={row.step.step_id} {...row.step}
              expanded={openSteps.has(row.step.step_id)} toggle={toggle} />
            if (row.type === 'summary') return <BriefStep key={row.step.step_id} row={row} expanded={openSteps.has(row.step.step_id)} toggle={toggle} />
            if (!activity) return null
            if (row.type === 'images') return <Viewed key={'images-' + index} activity={activity} files={row.files} count={row.count} />
            return <View key={'note-' + row.entry.step} style={{ paddingVertical: 4 }}>
              <AssistantMarkdown source={row.entry.text} truncated={row.entry.truncated} agent={activity.r.agent}
                exclude={activity.exclude} copyCode={text => activity.c.copy(text)} imageLabel={t('chat.message.image')} />
            </View>
          })}
        </View>
      )}
    </View>
  )
}

export const TurnTimeline = memo(function TurnTimeline(props: Props) {
  return (
    <ActivityBoundary key={props.currentTurn ?? props.reply?.step}>
      <TimelineContent {...props} />
    </ActivityBoundary>
  )
})

function TimelineContent({ steps, phase, reply, onInspect, activity, entries, currentTurn }: Props) {
  const t = useCopy()
  const rows = visibleSteps(steps, phase === 'running') ?? []
  const details = activityRows(rows, entries)
  const images = details.reduce((sum, row) => row.type === 'images' ? sum + row.count : sum, 0)
  const commands = rows.filter(row => row.tool === 'command' && row.status === 'completed').length
  const counts = images && !activeStep(rows) ? [
    commands ? t('timeline.commandCount', { count: commands }) : '',
    t('timeline.imageCount', { count: images }),
  ].filter(Boolean).join(' · ') : undefined
  const summary = timelineSummary(phase, rows, t, reply, counts)
  if (!details.length) {
    return summary ? (
      <View style={[styles.timeline, styles.trigger]}>
        <TimelineLabel text={summary} phase={phase} />
      </View>
    ) : null
  }
  const identity = timelineIdentity({ roomKey: activity?.r.key, currentTurn, entries }, reply, rows[0])
  return (
    <Timeline
      key={identity}
      identity={identity}
      activity={activity}
      rows={details}
      summary={summary || t('timeline.activity')}
      phase={phase}
      onInspect={onInspect}
    />
  )
}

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
    <View style={styles.pulse}>
      <Animated.View
        style={[styles.pulse, {
          position: 'absolute',
          backgroundColor: color,
          opacity: pulse.interpolate({ inputRange: [0, 0.1, 0.65, 1], outputRange: [0, 0.4, 0, 0] }),
          transform: [{ scale: pulse.interpolate({ inputRange: [0, 1], outputRange: [1, 3.2] }) }],
        }]}
      />
      <Dot color={color} size={dotSize} />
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
        <Pulse color={p.live} />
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
  marker: { ...u.center, width: 13, height: 13 },
  pulse: { width: dotSize, height: dotSize, borderRadius: dotSize },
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
