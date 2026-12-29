import { type ComponentRef, type Ref, useEffect } from 'react'
import { Keyboard, StyleSheet, TextInput, View } from 'react-native'
import { useStore } from 'zustand'
import { useCopy } from '../i18n'
import type { Client, Room } from '../data/client'
import { draftText } from '../data/uploads'
import { pendingQueueAction } from '../data/approvalQueue'
import { Icon, Press, u, usePalette } from './design'
import { PredictionControl, StopAutomatic } from './PredictionControl'

type Props = { c: Client; r: Room }

// Only the editor needs the complete string on every keystroke.
export function DraftInput({ c, r, input }: Props & { input: Ref<ComponentRef<typeof TextInput>> }) {
  const t = useCopy()
  const p = usePalette()
  const text = useStore(c.store, (s) => s.draft.text)
  const setDraft = useStore(c.store, (s) => s.actions.setDraft)
  const running = r.phase === 'running'
  const immediate = useStore(c.store, s => s.preferences.midTurn === 'steer') && c.canSteer(r)
  const prediction = useStore(c.store, () => c.prediction.view(r))
  const automatic = useStore(c.store, () => c.prediction.automatic(r))
  useEffect(() => () => c.prediction.leave(r), [c, r])
  // Some keyboards report a key before committing any composing text.
  const dismiss = automatic || (prediction && prediction.state !== 'offer') ? () => c.prediction.dismiss(r) : undefined
  const hint = prediction?.state === 'ready' ? prediction.text
    : prediction?.state === 'loading' ? t('prediction.loading')
    : prediction?.state === 'empty' ? t('prediction.empty')
    : prediction?.state === 'unavailable' ? t('prediction.unavailable')
    : undefined
  const placeholder = !c.online ? t('chat.input.placeholderOffline')
    : r.question ? t('chat.input.placeholderQuestion')
    : r.pending || c.desktopApprovalPending(r) ? t('chat.input.placeholderApproval')
    : running ? immediate ? t('chat.input.steer') : t('chat.input.placeholderNext')
    : t('chat.input.placeholderDefault')
  return (
    <View style={{ ...u.line, gap: 4 }}>
      <TextInput
        ref={input}
        multiline
        autoFocus={!r.id && !r.action && !r.uncertain}
        value={text}
        placeholder={hint ?? placeholder}
        style={{
          ...u.fill,
          color: p.text,
          marginHorizontal: 3,
          minHeight: 24,
          maxHeight: 96,
          paddingVertical: 2,
          fontSize: 14.5,
          lineHeight: 21,
        }}
        accessibilityLabel={t('chat.input.label')}
        placeholderTextColor={hint ? p.sub : p.muted}
        editable={!r.action && !r.sendingDraft && (!!r.id || !r.outgoing)}
        onKeyPress={dismiss}
        onChangeText={(value) => {
          setDraft(r, value)
          dismiss?.()
        }}
      />
      {prediction && <PredictionControl c={c} r={r} view={prediction} focus={() => {
        if (input && typeof input !== 'function') input.current?.focus()
      }} />}
      {automatic && <StopAutomatic c={c} r={r} />}
    </View>
  )
}

export function SendControl({ c, r, stop, requestStop, follow }: Props & {
  stop: boolean
  requestStop: () => void
  follow: () => void
}) {
  const t = useCopy()
  const p = usePalette()
  const hasText = useStore(c.store, (s) => s.draft.hasText)
  const command = useStore(c.store, (s) => !!s.draft.slash)
  const asText = useStore(c.store, (s) => s.draft.asText)
  const holding = useStore(c.store, (s) => s.draft.held)
  const running = r.phase === 'running'
  const immediate = useStore(c.store, s => s.preferences.midTurn === 'steer')
  const save = hasText && pendingQueueAction(c, r)
  const steering = hasText && immediate && c.canSteer(r)
  const { turn, version } = r
  const queueing = !!save || (!steering && c.canEnqueue(r))
  const send = () => {
    if (command || c.store.getState().draft.asText !== asText) return
    if (save) {
      if (save()) Keyboard.dismiss()
    } else if (steering) {
      follow()
      void c.steer(r, undefined, turn, version).then(ok => { if (ok && c.active === r) Keyboard.dismiss() })
    } else if (queueing) {
      c.enqueue(r)
      Keyboard.dismiss()
    } else if (c.canPost(r) && draftText(r)) {
      follow()
      void c.send(r)
    }
  }
  return running && !queueing && !steering && !holding ? (
    <Press
      compact
      hitSlop={7}
      label={t('chat.stopTurn')}
      disabled={!stop || !!r.action}
      onPress={requestStop}
      style={{ ...u.center, width: 32, height: 32, borderRadius: 16 }}
    >
      <View
        style={{
          ...u.center,
          width: 32,
          height: 32,
          borderRadius: 16,
          backgroundColor: p.dangerBg,
          borderColor: p.danger,
          borderWidth: StyleSheet.hairlineWidth,
        }}
      >
        <View style={{ backgroundColor: p.danger, width: 11, height: 11, borderRadius: 2 }} />
      </View>
    </Press>
  ) : (
    <Press
      compact
      hitSlop={7}
      label={
        command ? t('chat.add.slashCommands') : save ? t('chat.composer.savePaused') : steering ? t('chat.composer.steer') : queueing
          ? t('chat.composer.enqueue')
          : r.id
            ? t('chat.composer.send')
            : t('chat.composer.createAndSend')
      }
      onPress={send}
      disabled={command || !hasText || !!r.action || (!steering && !queueing && !c.canPost(r))}
      style={{ ...u.center, width: 32, height: 32, borderRadius: 16 }}
    >
      <View
        style={{
          ...u.center,
          width: 32,
          height: 32,
          borderRadius: 16,
          backgroundColor: p.text,
        }}
      >
        <Icon icon={command ? 'slash' : queueing ? 'clock' : 'up'} color={p.canvas} size={17} />
      </View>
    </Press>
  )
}
