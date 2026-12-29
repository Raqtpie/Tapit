import { useCallback, useEffect, useMemo, useState } from 'react'
import { Pressable, StyleSheet, Text, View } from 'react-native'
import { useCopy, uiLocale } from '../i18n.ts'
import type { Client, Entry, Room } from '../data/client'
import { clockLabel } from '../data/messageTime'
import { fileTarget, type FileTarget } from '../data/replyFiles'
import type { TurnStep } from '../data/telemetry'
import { AssistantMarkdown } from './AssistantMarkdown'
import { DeliveredFiles, SentFiles, UploadedImages } from './Attachments'
import { CopyFeedback, userBubbleText, type MessageHold } from './chatInteraction'
import { AgentIcon, Icon, titleOf, u, usePalette } from './design'
import { LiveAnswer } from './LiveAnswer'
import { TaskCard } from './SuggestedTask'
import { Plan, WrapUp } from './TurnProgress'
import { InlineVisual } from './Visual'
import { isVisualizationPath } from '../data/visual'
import { TurnTimeline, ActivityImages, type TimelineActivity } from './TurnTimeline'
import type { TimelinePhase } from './timelinePresentation'

export type BubbleActions = {
  openFile: (file: FileTarget) => void
  hold: MessageHold
  exclude: () => void
  openEditor: (entry: Entry) => void
}

export function Bubble({
  e,
  r,
  c,
  hold,
  exclude,
  openEditor,
  openFile,
  steps,
  timeline,
  activity,
  entries,
  currentTurn,
  onInspect,
  live,
  finalReply = false,
}: { steps?: TurnStep[]; timeline?: TimelinePhase; onInspect?: () => void; live?: { streamKey: string; disabled: boolean; streaming: boolean }; finalReply?: boolean; e: Entry; r: Room; c: Client } & BubbleActions & TimelineActivity) {
  const t = useCopy()
  const p = usePalette(),
    user = e.role === 'user'
  const [copied, setCopied] = useState(false)
  const locale = uiLocale()
  const clock = user || finalReply ? clockLabel(e.sent_at_ms, locale) : ''
  const text = user ? userBubbleText(e.text) : e.text
  const toolStyle = ({ pressed }: { pressed: boolean }) => [
    messageStyles.tool,
    { backgroundColor: pressed ? p.inset : undefined },
  ]
  const feedback = useMemo(() => new CopyFeedback(), [])
  useEffect(() => feedback.cancel, [feedback])
  const visual = (uri: string, title?: string) => {
    const {ref} = fileTarget(e, uri)
    if (r.agent !== 'codex' || !ref || !isVisualizationPath(uri, r.id)) return null
    return <InlineVisual key={uri} room={r} client={c} file={ref} title={title} open={openFile} exclude={exclude}/>
  }
  const copy = () => feedback.copy(() => c.copy(e.text), setCopied)
  const copyCode = useCallback((text: string) => c.copy(text), [c])
  return (
    <View style={{ alignItems: user ? 'flex-end' : 'flex-start', marginVertical: 8, gap: user ? 3 : 4 }}>
      {user && !!e.files?.length && <UploadedImages c={c} r={r} files={e.files} open={openFile} />}
      {user && !!e.uploadNames?.length && <SentFiles names={e.uploadNames} />}
      {user && !text ? null : user ? (
        <View
          accessible
          accessibilityLabel={text}
          accessibilityHint={t('chat.message.holdToEdit')}
          accessibilityActions={[{ name: 'longpress', label: t('chat.message.editAsDraft') }]}
          onAccessibilityAction={(event) => {
            if (event.nativeEvent.actionName === 'longpress') openEditor(e)
          }}
          onTouchStart={({ nativeEvent: event }) => {
            if (event.touches.length === 1) hold.start(event.pageX, event.pageY, () => openEditor(e))
            else hold.cancel()
          }}
          onTouchMove={({ nativeEvent: event }) =>
            hold.move(event.pageX, event.pageY, event.touches.length)
          }
          onTouchCancel={hold.cancel}
          onTouchEnd={hold.cancel}
          style={{
            borderRadius: 18,
            borderBottomRightRadius: 5,
            maxWidth: '85%',
            shadowColor: '#000',
            shadowOffset: { width: 0, height: 1 },
            shadowRadius: 2,
            shadowOpacity: p.dark ? 0.1 : 0.03,
            elevation: 1,
            paddingVertical: 10,
            paddingHorizontal: 14,
            backgroundColor: p.bubble,
          }}
        >
          {e.replies?.length ? e.replies.map(({ question, answer }, i) => (
            <View key={i} style={{ marginTop: i ? 12 : 0, gap: 4 }}>
              <View style={{ borderLeftWidth: 2, borderLeftColor: p.muted, paddingLeft: 8 }}>
                <Text style={{ fontSize: 13, lineHeight: 19, color: p.sub }}>{userBubbleText(question)}</Text>
              </View>
              <Text style={{ fontSize: 14, lineHeight: 21, color: p.text }}>{userBubbleText(answer)}</Text>
            </View>
          )) : (
            <Text selectable={false} style={{ fontSize: 14, lineHeight: 21, color: p.text }}>
              {text}
            </Text>
          )}
        </View>
      ) : (
        <>
          {e.process?.kind === 'view' && activity
            ? <ActivityImages activity={activity} entries={entries ?? [e]} />
            : (!!steps || !!timeline || !!entries?.length) && <TurnTimeline activity={activity} entries={entries}
                currentTurn={currentTurn} steps={steps} onInspect={onInspect} phase={timeline} reply={e} />}
          {e.progress?.plan && !(r.phase==='running' && r.currentPlan?.turn===r.turn && e===r.history.at(-1)) && <Plan items={e.progress.plan} inspect={onInspect} />}
          {live
            ? <LiveAnswer {...live} copyCode={copyCode} agent={r.agent} source={e.text} exclude={exclude} imageLabel={t('chat.message.image')} />
            : !!e.text && <AssistantMarkdown visual={visual} agent={r.agent} copyCode={copyCode} truncated={e.truncated} file={uri => openFile(fileTarget(e,uri))} source={e.text} exclude={exclude} imageLabel={t('chat.message.image')} />}
          {(r.agent === 'cc' || r.agent === 'codex') && !!e.files?.length && <DeliveredFiles c={c} r={r} files={e.files} open={openFile} exclude={exclude}/>}
          {r.agent === 'cc' && e.progress?.tasks?.map(task => <TaskCard key={task.id} c={c} r={r} task={task}/>)}
          {e.progress && <WrapUp entry={e} room={r} client={c} latest={finalReply && e === r.history.at(-1)} />}
        </>
      )}
      {!!text && (user || finalReply) && <View style={[messageStyles.tools, user && { marginRight: -5 }]}>
        {!!clock && <Text style={[messageStyles.time, { color: p.muted }]}>{clock}</Text>}
        <Pressable
          accessibilityRole="button"
          accessibilityLabel={t('chat.message.copy')}
          hitSlop={8}
          onPress={copy}
          style={toolStyle}
        >
          <Icon icon={copied ? 'check' : 'copy'} color={copied ? p.live : p.muted} size={15} />
        </Pressable>
        {user && (
          <Pressable
            accessibilityRole="button"
            accessibilityLabel={t('chat.message.editAsDraft')}
            hitSlop={8}
            onPress={() => openEditor(e)}
            style={toolStyle}
          >
            <Icon icon="pencil" size={15} color={p.muted} />
          </Pressable>
        )}
      </View>}
      {e.truncated && <Text style={[u.small, { color: p.warn }]}>{t('chat.message.truncated')}</Text>}
    </View>
  )
}
const messageStyles = StyleSheet.create({
  tools: { ...u.line, gap: 2, maxWidth: '100%', padding: 8, margin: -8 },
  tool: { ...u.center, width: 28, height: 27, borderRadius: 14 },
  time: { fontSize: 11.5, lineHeight: 15, fontVariant: ['tabular-nums'], marginRight: 5, flexShrink: 1 },
})


export function BlankChat({ c, r, height }: { c: Client; r: Room; height: number }) {
  const t = useCopy()
  const p = usePalette()
  const project = c.project(r)
  const worktree = c.worktree.snapshot(r)
  const compact = height > 0 && height < 242
  const muted = p.dark ? '#767684' : '#8A8A94'
  return (
    <View
      style={{
        alignSelf: 'center',
        alignItems: 'center',
        maxWidth: 280,
        width: '100%',
        paddingHorizontal: 20,
        paddingTop: compact ? 8 : 24,
        paddingBottom: compact ? 20 : 56,
        gap: 8,
      }}
    >
      <View
        style={{
          ...u.center,
          width: 48,
          height: 48,
          borderRadius: 15,
          marginBottom: 4,
          backgroundColor: p.surface,
          borderWidth: 1,
          borderColor: p.dark ? 'rgba(255,255,255,.10)' : p.border,
        }}
      >
        <AgentIcon agent={r.agent} size={26} />
      </View>
      <Text
        style={{ color: p.text, fontSize: 16, fontWeight: '600', lineHeight: 22, textAlign: 'center' }}
      >
        {c.projectName(r)}
      </Text>
      <Text
        style={{ color: p.dark ? '#A2A2AE' : p.sub, fontSize: 12.5, lineHeight: 17, textAlign: 'center' }}
      >
        {c.current?.name} · {titleOf(r.agent)}
      </Text>
      <Text accessibilityLiveRegion="polite" numberOfLines={2} ellipsizeMode="middle"
        style={{ color: worktree?.enabled ? p.info : muted, fontSize: 12.5, lineHeight: 19, marginTop: 2, textAlign: 'center' }}>
        {!c.online ? t('chat.blankHintOffline')
          : worktree?.enabled ? worktree.selected
            ? t('worktree.active', { branch: worktree.selected.base })
            : t(worktree.loading ? 'worktree.loading' : 'worktree.reselect')
          : project?.can_create ? t('chat.blankHintOnline')
            : project?.can_prepare ? t('chat.blankPreparingDesktop') : t('chat.blankDesktopUnavailable')}
      </Text>
    </View>
  )
}
