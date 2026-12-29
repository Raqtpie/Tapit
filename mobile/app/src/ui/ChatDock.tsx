import type { ComponentRef, Ref } from 'react'
import { Text, type TextInput, View } from 'react-native'
import { useStore } from 'zustand'
import { useCopy } from '../i18n.ts'
import type { Client, Queued, Room } from '../data/client'
import { AttachmentStrip } from './Attachments'
import { DraftInput, SendControl } from './ChatComposer'
import { Queue } from './Controls'
import { Dot, Icon, Press, dockShadow, u, usePalette } from './design'
import { modelInfo } from './modelPresentation'
import { PermissionButton } from './Permissions'
import { CommandMenu } from './CommandMenu'

export function useSlashQuery(c: Client, r: Room, enabled: boolean) {
  return useStore(c.store, (s) =>
    enabled && s.draft.slash && c.canEdit(r) && !r.question && !r.pending && !c.desktopApprovalPending(r)
      ? s.draft.slash : '',
  )
}

// A pending question or approval owns the screen. Keep its controls visible
// and allow a pasted path to be saved later without opening command actions.
function PendingCommand({ c, r }: { c: Client; r: Room }) {
  const t = useCopy(), p = usePalette()
  const draft = useStore(c.store, s => s.draft.slash ? s.draft : undefined)
  if (!draft || !c.canEdit(r)) return null
  const { version, turn, pending, question, desktopApprovalTurn } = r
  return (
    <Press compact label={t('slash.keep')} style={{ ...u.line, minHeight: 32, paddingHorizontal: 4 }}
      onPress={() => {
        if (r.turn === turn && r.pending === pending && r.question === question &&
            r.desktopApprovalTurn === desktopApprovalTurn)
          c.store.getState().actions.keepCommandText(r, draft, version)
      }}>
      <Text style={[u.small, u.fill, { color: p.sub }]}>{t('slash.pending')}</Text>
      <Text style={[u.note, { color: p.info }]}>{t('slash.keep')}</Text>
    </Press>
  )
}

type Props = {
  c: Client
  r: Room
  input: Ref<ComponentRef<typeof TextInput>>
  slashQuery: string
  openChanges: () => void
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
  c, r, input, slashQuery, openChanges, dock, setDock, exclude, pop, setEdit, requestStop, stop, follow, model,
}: Props) {
  const t = useCopy()
  const p = usePalette()
  const { canPick, ccNew, canCreate } = model
  const { pauseForEdit } = useStore(c.store, (s) => s.actions)
  const isolated = c.worktree.snapshot(r)?.enabled
  const activeModelMeta = modelInfo(c, r, p.dark)
  const activeModel = activeModelMeta.label
  return (
    <>
      <CommandMenu
        key={r.key}
        c={c}
        r={r}
        query={slashQuery}
        dock={dock}
        pop={pop}
        openChanges={openChanges}
        focus={() => { if (input && typeof input !== 'function') input.current?.focus() }}
      />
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
        {(r.pending || r.question || c.desktopApprovalPending(r)) && <PendingCommand c={c} r={r} />}
        <DraftInput c={c} r={r} input={input} />
        <View style={{ ...u.line, gap: 2, height: 32 }}>
          <Press
            compact
            hitSlop={7}
            label={t('chat.composer.add')}
            selected={isolated}
            onPress={() => pop('add')}
            style={{ ...u.center, width: 30, height: 30, borderRadius: 15, backgroundColor: isolated ? p.infoBg : undefined }}
          >
            <Icon icon="plus" color={isolated ? p.info : p.sub} size={17} />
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
