import type { ComponentRef, Ref } from 'react'
import { Text, type TextInput, View } from 'react-native'
import { useStore } from 'zustand'
import { useCopy } from '../i18n.ts'
import type { Client, Queued, Room } from '../data/client'
import { AttachmentStrip } from './Attachments'
import { DraftInput, SendControl } from './ChatComposer'
import { Queue } from './Controls'
import { Dot, Icon, Press, dockShadow, popShadow, u, usePalette } from './design'
import { modelInfo } from './modelPresentation'
import { PermissionButton } from './Permissions'

const slashCommands = [
  ['/model', 'slash.model', 'model'],
  ['/effort', 'slash.effort', 'model'],
  ['/sessions', 'slash.sessions', 'tree'],
  ['/details', 'slash.details', 'info'],
] as const

export function useSlashItems(c: Client, r: Room, enabled: boolean) {
  const query = useStore(c.store, (s) =>
    enabled && !r.question && s.draft.slash &&
    slashCommands.some(([cmd]) => cmd.startsWith(s.draft.slash)) ? s.draft.slash : '',
  )
  return query ? slashCommands.filter(([cmd]) => cmd.startsWith(query)) : []
}

type Props = {
  c: Client
  r: Room
  input: Ref<ComponentRef<typeof TextInput>>
  slashItems: ReturnType<typeof useSlashItems>
  dock: number
  setDock: (height: number) => void
  exclude: () => void
  pop: (target: 'model' | 'tree' | 'info' | 'perm' | 'add') => void
  setEdit: (item: Queued) => void
  requestStop: () => void
  stop: boolean
  follow: () => void
  model: { canPick: boolean; ccNew: boolean; canCreate?: boolean }
}

export function ChatDock({
  c, r, input, slashItems, dock, setDock, exclude, pop, setEdit, requestStop, stop, follow, model,
}: Props) {
  const t = useCopy()
  const p = usePalette()
  const { canPick, ccNew, canCreate } = model
  const { setDraft, pauseForEdit } = useStore(c.store, (s) => s.actions)
  const activeModelMeta = modelInfo(c, r, p.dark)
  const activeModel = activeModelMeta.label
  return (
    <>
      {slashItems.length > 0 && (
        <View
          style={[
            popShadow(p),
            {
              position: 'absolute',
              left: 14,
              right: 14,
              bottom: dock + 24,
              zIndex: 30,
              padding: 6,
              borderRadius: 20,
              backgroundColor: p.surface,
              borderWidth: 1,
              borderColor: p.border,
              gap: 2,
            },
          ]}
        >
          {slashItems.map(([key, text, target]) => (
            <Press
              compact
              label={key}
              key={key}
              style={{
                ...u.line,
                paddingHorizontal: 10,
                paddingVertical: 9,
                borderRadius: 12,
              }}
              disabled={target === 'model' && !canPick}
              onPress={() => {
                setDraft(r, '')
                pop(target)
              }}
            >
              <Text style={[u.mono, u.fill, { fontSize: 13.5, fontWeight: '600', color: p.text }]}>
                {key}
              </Text>
              <Text style={{ fontSize: 12.5, color: p.muted }}>{t(text)}</Text>
            </Press>
          ))}
        </View>
      )}
      <View
        onTouchStart={exclude}
        onLayout={(e) => setDock(e.nativeEvent.layout.height)}
        style={[
          dockShadow(p),
          {
            marginHorizontal: 14,
            marginTop: 2,
            marginBottom: 16,
            borderRadius: 26,
            paddingHorizontal: 13,
            paddingTop: 11,
            paddingBottom: 9,
            gap: 8,
            backgroundColor: p.surface,
            borderWidth: 1,
            borderColor: p.border,
          },
        ]}
      >
        <Queue
          c={c}
          r={r}
          edit={(item) => {
            if (pauseForEdit(r, item)) setEdit(item)
          }}
        />
        <AttachmentStrip c={c} r={r} />
        <DraftInput c={c} r={r} input={input} />
        <View style={{ ...u.line, gap: 2, height: 32 }}>
          <Press
            compact
            hitSlop={7}
            label={t('chat.composer.add')}
            onPress={() => pop('add')}
            style={{ ...u.center, width: 30, height: 30, borderRadius: 15 }}
          >
            <Icon icon="plus" color={p.sub} size={17} />
          </Press>
          <Press
            compact
            hitSlop={6}
            label={t('chat.composer.chooseModel')}
            onPress={() => pop('model')}
            disabled={!canPick}
            style={{
              ...u.line,
              justifyContent: 'flex-start',
              flexShrink: 1,
              height: 30,
              gap: 5,
              paddingHorizontal: 6,
              borderRadius: 15,
            }}
          >
            {c.fastEnabled(r) ? <Icon icon="fastSolid" size={13} color={p.text} />
              : <Dot color={ccNew ? p.warn : activeModelMeta.dotColor} size={7} />}
            <Text
              numberOfLines={1}
              style={{ color: p.sub, flexShrink: 1, fontSize: 12, fontWeight: '500' }}
            >
              {ccNew && !canCreate ? t('chat.composer.desktopWaiting')
                : ccNew ? t(c.isCLI(r) ? 'model.cliDefaults' : 'chat.composer.desktopFirstTurn') : activeModel}
            </Text>
            {canPick && <Icon icon="chevD" color={p.muted} size={12} />}
          </Press>
          <PermissionButton c={c} r={r} open={() => pop('perm')} />
          <View style={{ flex: 1 }} />
          <SendControl c={c} r={r} stop={stop} requestStop={requestStop} follow={follow} />
        </View>
      </View>
    </>
  )
}
