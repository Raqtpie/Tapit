import { pendingSteer, withSteers } from '../data/steerEcho'
import { answeredInHistory } from '../data/questions'
import { useEffect, useMemo, useState } from 'react'
import { ActivityIndicator, FlatList, Text, View } from 'react-native'
import { useStore } from 'zustand'
import { useCopy } from '../i18n.ts'
import { isDesktopSyncNote, previewText, refKey, type Client, type Entry, type Room } from '../data/client'
import { replyFooters } from '../data/messageTime'
import { ApprovalCard } from './ApprovalCard'
import { UploadStatus } from './Attachments'
import { Bubble, BlankChat, type BubbleActions } from './ChatBubble'
import { chatPadding, changesClearance } from './chatScroll'
import { Action, BottomFade, Hint, Icon, Press, dockShadow, u, usePalette } from './design'
import { ChangesPill, type OpenChanges } from './Diff'
import { QuestionCard, QuestionReceipt } from './QuestionCard'
import { TaskResult } from './SuggestedTask'
import { Plan } from './TurnProgress'
import { TurnTimeline, LiveStep } from './TurnTimeline'
import { liveAfterSteer, livePlacement, followsLive, projectActivity, timelinePlacement, turnSections } from './turnActivity'
import { timelinePhase } from './timelinePresentation'
import type { useChatDrawers } from './useChatDrawers'
import { useChatScroll } from './useChatScroll'

type ChatDrawers = ReturnType<typeof useChatDrawers>

// The composer follows the same scroll position as the transcript.
export function useTranscriptScroll(c: Client, r: Room, drawer: ChatDrawers, pill: boolean) {
  const last = r.history.at(-1)
  const history = r.history
  const steers = r.steers
  const sections = useMemo(() => turnSections(r), [history, steers, r.agent, r.turn, r.steps])
  const live = liveAfterSteer(r, sections.prefix)
  const { partial, newText, replace } = livePlacement(live === r.live ? r :
    { agent: r.agent, history, phase: r.phase, live, liveKey: r.liveKey })
  const hasLive = r.phase === 'running' && newText
  const replacement = replace && live
  const { messages, tailSteers, groups, tail } = useMemo(() => {
    const rows = partial ? history.slice(0, -1) : replace && replacement
      ? history.map(e => e === replace ? { ...e, text: replacement } : e) : history
    const tail = hasLive ? steers?.filter(e => e.after >= rows.length && followsLive(e, r)) : undefined
    const raw = withSteers(rows, tail?.length ? steers?.filter(e => !tail.includes(e)) : steers)
    return { ...projectActivity(raw, r.phase, newText),
      tailSteers: tail?.map(e => e.entry) }
  }, [partial, history, steers, hasLive, newText, replace, replacement, r.phase, r.turn, r.step, r.liveKey])
  const scroll = useChatScroll(r, drawer.hold, messages, pill, c.online ? before => c.history(r, before) : undefined)
  return { messages, tailSteers, groups, tail, partial, last, newText, live, sections, scroll, drawer, pill }
}

type Props = {
  c: Client
  r: Room
  actions: BubbleActions
  position: ReturnType<typeof useTranscriptScroll>
  openChanges: OpenChanges
  openPermissions: () => void
  stop: boolean
  requestStop: () => void
}

export function ChatTranscript({
  c, r, actions, position, openChanges, openPermissions, stop, requestStop,
}: Props) {
  const t = useCopy()
  const p = usePalette()
  const { messages, last, newText, live, sections, scroll, drawer, pill } = position
  const reply = r.receiptKey === 'receipt.questionSubmitted' && r.receiptFor?.reply
  const [blankHeight, setBlankHeight] = useState(0)
  const holding = useStore(c.store, (s) => s.draft.held)
  // One date refresh per open chat instead of one timer per message.
  const [day, setDay] = useState(() => new Date().toDateString())
  useEffect(() => {
    const timer = setInterval(() => setDay(new Date().toDateString()), 60000)
    return () => clearInterval(timer)
  }, [])
  const running = r.phase === 'running'
  const desktopApproval = c.desktopApprovalPending(r)
  const expiredApproval = c.approvalExpired(r)
  const offersContinuation = c.offersContinuation(r)
  const resumeTurn = r.turn
  const newer = () => {
    if (!r.id || !r.uncertain) return
    void c.resync(r)
  }
  const outgoing = previewText(r)
  const posting = !!r.sendingDraft || (!!r.upload && !pendingSteer(r)) || r.action === 'message.send' || r.action === 'session.start' || (!r.id && !!r.outgoing)
  const liveText = !posting && newText
  const phase = timelinePhase(r.phase, c.online, !!r.uncertain, expiredApproval)
  const complete = phase === 'completed'
  const closeLast = (complete && !liveText) || (!!outgoing && r.phase === 'waiting')
  const footers = useMemo(() => replyFooters(messages, closeLast), [messages, closeLast])

  // Read-only sync misses repair themselves. Keep approval failures,
  // explicit denials and uncertain writes immediately actionable.
  const waiting = isDesktopSyncNote(r.noteKey) && !r.uncertain
  const waking = waiting && r.noteKey === 'note.ccWaking'
  const syncing = c.online && !r.uncertain && !!r.id && !r.pending && !r.question &&
    (r.noteKey === 'note.historyIncomplete' || r.noteKey === 'note.stateUnavailable' ||
      (waiting && r.noteKey !== 'note.ccDesktopOffline'))
  const [delayedRoom, setDelayedRoom] = useState<Room>()
  useEffect(() => {
    setDelayedRoom(undefined)
    if (!syncing) return
    const timer = setTimeout(() => setDelayedRoom(r), waking ? 20_000 : 10_000)
    return () => clearTimeout(timer)
  }, [r, syncing, waking])
  const loading = syncing && delayedRoom !== r
  const showError = !loading && (!!r.note || !!r.uncertain)
  const stalePermission = c.online && !r.action && c.permissions.invalidStart(r)
  const blank = !r.id && !outgoing && !r.action && !showError && !r.receipt && !stalePermission
  const steps = sections.steps
  const plan = running && r.currentPlan?.turn === r.turn ? r.currentPlan.items : undefined
  // A refresh may already include the streaming answer. Keep its process
  // above the text, just as when the same answer is still in the live tail.
  const { answer: answerInHistory, showTail } = timelinePlacement(r, last, !!position.tail.length, liveText, posting, live)
  // The final delta can precede the history page (and its optional timing).
  // Give the live timeline the header until the history bubble owns it.
  const tailPhase = outgoing || r.pending || r.question ||
    (complete && !liveText && (!steps || !r.turn || r.turn === 'idle')) ? undefined : phase
  const choices = useMemo(() => new Map<string, boolean>(), [r.key])
  // Client and room are mutable. Refresh image previews on reconnect while
  // keeping the shared context stable across text-only streaming updates.
  const { openFile: open, exclude } = actions
  const activity = useMemo(() => ({ c, r, choices, open, exclude }),
    [c, r, choices, open, exclude, c.online, r.id, r.agent])
  const renderMessage = (item: Entry) => {
    const entries = position.groups.get(item)
    const bubble = <Bubble {...actions} key={item.step} e={item} c={c} r={r}
      activity={activity} entries={entries} currentTurn={item === answerInHistory ? r.turn : undefined}
      finalReply={footers.has(item)} onInspect={scroll.older} steps={item === answerInHistory ? steps : undefined}
      timeline={footers.has(item) ? 'completed' : item === answerInHistory && !complete ? phase : undefined} />
    if (!item.steer) return bubble
    const prior = sections.before.get(item)
    return (
      <View key={item.step} style={{ gap: 9 }}>
        {plan && item === sections.first && <Plan items={plan} inspect={scroll.older} />}
        {(!!prior?.steps || !!entries?.length) && (
          <TurnTimeline steps={prior?.steps} entries={entries} activity={activity} onInspect={scroll.older}
            currentTurn={JSON.stringify([item.steer.turn, item.steer.through])}
            phase={running && prior?.steps?.some(s => s.status === 'running') ? 'running' : undefined} />
        )}
        {!!prior?.text && <Bubble {...actions} c={c} r={r}
          e={{ role: 'assistant', text: prior.text, step: -2, intermediate: true }} />}
        {bubble}
      </View>
    )
  }

  return (
    <View
      style={u.fill}
      onLayout={
        r.id ? undefined : (event) => setBlankHeight(Math.round(event.nativeEvent.layout.height))
      }
    >
      <FlatList
        ref={scroll.list}
        extraData={day}
        initialNumToRender={20}
        maxToRenderPerBatch={20}
        data={scroll.rows}
        keyExtractor={(e) => String(e.step)}
        contentContainerStyle={
          !blank
            ? { paddingHorizontal: 16, paddingTop: chatPadding, paddingBottom: scroll.bottomInset }
            : { flexGrow: 1, justifyContent: 'center', paddingHorizontal: 16 }
        }
        ListEmptyComponent={
          blank ? (
            <BlankChat c={c} r={r} height={blankHeight} />
          ) : undefined
        }
        keyboardShouldPersistTaps="handled"
        keyboardDismissMode="on-drag"
        maintainVisibleContentPosition={scroll.maintainVisibleContentPosition}
        scrollEventThrottle={32}
        {...scroll.events}
        ListHeaderComponent={
          scroll.header ? (
            <View style={{ minHeight: 40, justifyContent: 'center' }}>
              {scroll.header === 'loading' && (
                <View accessible accessibilityRole="progressbar" accessibilityLiveRegion="polite"
                  accessibilityLabel={t('chat.loadingEarlier')} pointerEvents="none"
                  style={[u.line, { justifyContent: 'center', gap: 7 }]}>
                  <ActivityIndicator size="small" color={p.sub} />
                  <Text style={[u.note, { color: p.sub }]}>{t('chat.loadingEarlier')}</Text>
                </View>
              )}
              {scroll.header === 'retry' && (
                <Action text={t('chat.earlierMessages')} kind="bare" onPress={scroll.retryOlder} />
              )}
            </View>
          ) : undefined
        }
        renderItem={({ item }) => renderMessage(item)}
        ListFooterComponent={
          <View style={{ gap: 9, minHeight: scroll.turnHeight }}>
            {scroll.tail.map(renderMessage)}
            {!!outgoing && (
              <Bubble {...actions} c={c} r={r} e={{ text: outgoing, role: 'user', step: -1, uploadNames: r.outgoingFiles }} />
            )}
            {plan && !sections.first && <Plan items={plan} inspect={scroll.older} />}
            {showTail && (!!steps || tailPhase || !!position.tail.length) && (
              <TurnTimeline steps={steps} onInspect={scroll.older} phase={tailPhase}
                activity={activity} entries={position.tail} currentTurn={r.turn} />
            )}
            {!!liveText && (
              <Bubble {...actions} c={c} r={r} e={{ text: live, role: 'assistant', step: -2 }}
                finalReply={complete && !r.historyRequest}
                live={{
                  streamKey: JSON.stringify([r.key, r.turn, sections.prefix.length]),
                  streaming: running,
                  disabled: r.restoredLive === r.live || !scroll.pos.following || !running || !c.online || desktopApproval || !!r.pending || !!r.question || r.action === 'session.stop' || !!r.uncertain,
                }}
              />
            )}
            {position.tailSteers?.map(renderMessage)}
            {reply && !answeredInHistory(r.history, reply) && renderMessage(reply)}
            <View
              style={{ gap: 9 }}
              onLayout={({ nativeEvent }) => scroll.measureActions(nativeEvent.layout.height, nativeEvent.layout.y)}
            >
              {!!r.action && !posting && !pendingSteer(r) && !r.question && (
                <Text style={[u.note, { color: p.sub }]}>{t('chat.submitting')}</Text>
              )}
              {loading && !running && !posting && r.phase !== 'waiting' && (
                <View style={[u.line, { gap: 7 }]}>
                  <ActivityIndicator color={p.muted} size="small" />
                  <Text style={[u.note, { color: p.muted }]}>{waking ? r.note : t('chat.syncing')}</Text>
                </View>
              )}
              {c.online && !!r.id && !r.loaded && !r.note && !r.outgoing && <ActivityIndicator color={p.muted} />}
              {r.taskResult && <TaskResult r={r}/>}
              {r.upload && <UploadStatus c={c} r={r} />}
              {c.online && !r.uncertain && !r.upload && (running || posting || r.phase === 'waiting' || (!!r.outgoing && !r.loaded)) && (
                <View
                  style={[
                    u.line,
                    {
                      paddingVertical: 6,
                      paddingHorizontal: 2,
                      gap: 8,
                    },
                  ]}
                >
                  {desktopApproval ? (
                    <View style={u.fill}>
                      <Hint title={t('approval.desktopPendingTitle')} text={t('approval.desktopPendingHint')} />
                    </View>
                  ) : (
                    <LiveStep steps={running ? steps : undefined}
                      fallback={t(posting ? 'chat.submitting' : r.phase === 'waiting' ? 'chat.syncing' : 'chat.generating')} />
                  )}
                  {holding && stop && (
                    <Press compact hitSlop={8} label={t('chat.stopTurn')} disabled={!!r.action} onPress={requestStop}>
                      <Text style={{ fontSize: 12.5, fontWeight: '600', color: p.danger }}>{t('chat.stopTurn')}</Text>
                    </Press>
                  )}
                </View>
              )}
              {!c.readOnly(r) && r.pending && <ApprovalCard key={refKey(r, r.pending)} c={c} r={r} q={r.pending} />}
              {!c.readOnly(r) && r.question && (
                <QuestionCard
                  key={r.question.key}
                  c={c}
                  r={r}
                  form={r.question}
                  exclude={drawer.exclude}
                />
              )}
              {r.receiptKey === 'receipt.questionSubmitted' ? (
                !reply && <QuestionReceipt text={r.receipt} />
              ) : r.receiptKey !== 'receipt.steered' && !!r.receipt && (
                <Text accessibilityLiveRegion="polite" style={[u.note, { color: p.sub }]}>
                  {r.receipt}
                </Text>
              )}
              {stalePermission && <Hint text={t('permission.draftUnavailable')}
                action={t('chat.composer.permissions')} onPress={openPermissions} />}
              {c.online && showError && (
                <Hint
                  text={waking ? t('note.ccHistoryPending') : r.note || t('chat.resultUnknown')}
                  action={waiting ? t('common.retry') : r.noteKey === 'note.modelsUpdated' && !r.uncertain
                    ? t(c.isCLI(r) ? 'model.cliDefaults' : 'model.desktopDefaults') : r.id ? t('common.resync') : t('chat.viewChats')}
                  onPress={() => {
                    if (r.noteKey === 'note.modelsUpdated' && !r.uncertain) c.clearUnavailablePick(r)
                    else if (r.id || waiting) {
                      if (r.uncertain) newer()
                      else void c.resync(r)
                    } else {
                      c.back()
                      void c.refresh()
                    }
                  }}
                />
              )}
              {c.online && (r.phase === 'cancelled' || expiredApproval) && (
                <View style={[u.card, { padding: 14, gap: 10, backgroundColor: p.surface }]}>
                  <Text accessibilityLiveRegion="polite" style={[u.note, { color: p.sub }]}>
                    {expiredApproval ? t('chat.approvalExpiredContinue') : offersContinuation
                      ? t('chat.interruptedContinue')
                      : t('chat.interrupted')}
                  </Text>
                  {offersContinuation && (
                    <Action
                      text={t('chat.continueTask')}
                      disabled={!!r.action || !!r.uncertain || c.permissions.changing(r) || c.modelSettings.changing(r)}
                      kind="soft"
                      onPress={() => void c.resume(r, resumeTurn)}
                    />
                  )}
                </View>
              )}
              {r.phase === 'failed' && (
                <Hint danger text={t('chat.turnFailed')} />
              )}
            </View>
          </View>
        }
      />
      <BottomFade height={28} />
      {pill && <ChangesPill c={c} r={r} open={openChanges} drawer={drawer} />}
      {scroll.jump && (
        <Press
          compact
          hitSlop={8}
          onPress={() => scroll.follow(true)}
          label={t('chat.jumpToLatest')}
          style={{
            position: 'absolute',
            right: 16,
            bottom: 10 + (pill ? changesClearance : 0),
          }}
        >
          <View
            style={{
              ...dockShadow(p),
              ...u.center,
              width: 34,
              height: 34,
              borderRadius: 17,
              backgroundColor: p.surface,
              borderWidth: 1,
              borderColor: p.border,
            }}
          >
            <Icon icon="up" size={16} rotate={180} color={p.text} />
          </View>
        </Press>
      )}
    </View>
  )
}
