import { type ComponentRef, type ReactNode, useCallback, useEffect, useRef, useState } from 'react'
import { Keyboard, KeyboardAvoidingView, Text, type TextInput, View, useWindowDimensions } from 'react-native'
import { useSafeAreaInsets } from 'react-native-safe-area-context'
import { useStore } from 'zustand'
import { useCopy } from '../i18n.ts'
import type { Client, Entry, Queued, Room } from '../data/client'
import type { FileTarget } from '../data/replyFiles'
import type { ChangeScope } from '../data/telemetry'
import type { BubbleActions } from './ChatBubble'
import { ChatDock, useSlashQuery } from './ChatDock'
import { ChatDrawerHost } from './ChatDrawerHost'
import { ChatTranscript, useTranscriptScroll } from './ChatTranscript'
import { Drawer, Float, MessageEditor, type Jump } from './Controls'
import { Action, AgentIcon, Connection, Divider, Dot, Hint, Icon, Press, Sheet, u, usePalette } from './design'
import { ChangesSheet, hasChanges, type OpenChanges } from './Diff'
import { FileSheet } from './FileSheet'
import { Models } from './ModelPicker'
import { PermissionMenu, PlanExitConfirmation } from './Permissions'
import { useChatDrawers } from './useChatDrawers'

const headButton = { ...u.ic, minWidth: 32, width: 32 }

// Absolute popovers must be positioned against the visible area, inside
// the keyboard padding, so they move with the input and remain tappable.
function ChatViewport({ children }: { children: ReactNode }) {
  const { top } = useSafeAreaInsets()
  return (
    <KeyboardAvoidingView style={u.fill} behavior="padding" keyboardVerticalOffset={top}>
      <View style={u.fill}>{children}</View>
    </KeyboardAvoidingView>
  )
}

export function Chat({ c, r, jumpTo }: { c: Client; r: Room; jumpTo: (dest: Jump) => void }) {
  const t = useCopy()
  const p = usePalette(),
    width = useWindowDimensions().width
  const [openSheet, setSheet] = useState<'model' | 'stop' | 'info' | 'tree' | 'add' | 'perm' | null>(null)
  const input = useRef<ComponentRef<typeof TextInput>>(null)
  const [dock, setDock] = useState(98),
    [edit, setEdit] = useState<Queued | Entry>()
  const transcript = useStore(c.store, (s) => s.transcript)
  const [showDetails, setShowDetails] = useState(false)
  const readOnly = c.readOnly(r)
  const related = c.relatedItem(r)
  const planExit = !readOnly && c.active === r && transcript?.key === r.key ? transcript.planExit : undefined
  const sheet = planExit ? 'perm' : openSheet
  const setDraft = useStore(c.store, s => s.actions.setDraft)
  const hasAddDraft = useStore(c.store, (s) => sheet === 'add' && !!s.draft.text)
  const slashQuery = useSlashQuery(c, r, !sheet && !edit)
  const slashOpen = slashQuery.length > 0
  const [file, setFile] = useState<FileTarget>()
  const [diff, setDiff] = useState<{path?: string; scope?: ChangeScope}>()
  const drawer = useChatDrawers(width, !!sheet || !!edit || !!diff || slashOpen)
  useEffect(() => drawer.subscribe(() => {
    if (!drawer.snapshot()) setShowDetails(false)
  }), [drawer.subscribe, drawer.snapshot])
  const openChanges: OpenChanges = (path, scope) => {
    Keyboard.dismiss()
    drawer.dismiss()
    setDiff({path, scope})
  }
  const close = () => setSheet(null)
  const pop = (s: typeof sheet, details = true) => {
    if (s === 'info') setShowDetails(details)
    drawer.hold.cancel()
    Keyboard.dismiss()
    if (s === 'tree' || s === 'info') {
      close()
      drawer.open(s === 'tree' ? 'left' : 'right')
      return
    }
    drawer.dismiss()
    setSheet(s)
  }
  const cancelDrawer = drawer.cancel
  const openFile = useCallback((file: FileTarget) => {
    if (c.active !== r) return
    cancelDrawer()
    Keyboard.dismiss()
    setFile(file)
  }, [c, r, cancelDrawer])
  const actions: BubbleActions = {
    openFile,
    hold: drawer.hold,
    exclude: drawer.exclude,
    openEditor: (entry) => {
      if (
        c.active !== r ||
        readOnly || entry.role !== 'user' ||
        !(r.history.includes(entry) || (entry.step === -1 && entry.text === r.outgoing))
      )
        return
      drawer.cancel()
      drawer.exclude()
      c.haptic()
      setEdit(entry)
    },
  }
  const g = c.group(r.agent),
    project = c.project(r),
    name = c.projectName(r)
  const ccNew = !c.firstTurnOptions(r)
  const canPick = !readOnly && !ccNew && c.capability(r, 'message.model') && c.availableModels(r).length > 0 && !r.action
  const running = r.phase === 'running'
  const fullStop = c.canStopRelated(r)
  const stop = !readOnly && c.capability(r, 'session.stop') && running && !r.uncertain
  const requestStop = () => {
    if (fullStop) pop('stop')
    else void c.stop(r)
  }
  const pill = !!r.id && !sheet && !edit && !slashOpen && !diff && hasChanges(r)
  const position = useTranscriptScroll(c, r, drawer, pill)
  return (
    <ChatDrawerHost drawer={drawer} renderDrawer={(props) => (
      <Drawer
        {...props}
        c={c} r={r} jump={jumpTo}
        showDetails={showDetails}
        openFile={(file) => { drawer.dismiss(); actions.openFile(file) }}
        openChanges={openChanges}
        stop={() => pop('stop')}
      />
    )}>
      <ChatViewport>
        <View style={{ ...u.header, borderBottomColor: p.sep, paddingHorizontal: 10, minHeight: 50 }}>
          <Press compact hitSlop={8} label={t('common.back')} onPress={() => c.back()} style={headButton}>
            <Icon icon="chevR" rotate={180} color={p.sub} />
          </Press>
          <Press compact hitSlop={8} label={t('chat.sidebar')} onPress={() => pop('tree')} style={headButton}>
            <Icon icon="side" color={p.sub} size={17} />
          </Press>
          <Press
            compact
            label={t('chat.details')}
            onPress={() => pop('info')}
            style={{ ...u.fill, ...u.center, gap: 2, paddingHorizontal: 4, minHeight: 40 }}
          >
            <Text
              style={{
                fontWeight: '600',
                fontSize: 14.5,
                lineHeight: 19,
                letterSpacing: -0.12,
                color: p.text,
              }}
              numberOfLines={1}
            >
              {!r.id ? t('chat.newDraftTitle') : r.title || t('chat.untitled')}
            </Text>
            <View style={{ ...u.line, gap: 5 }}>
              <AgentIcon agent={r.agent} size={13} />
              <Text style={{ color: p.sub, fontSize: 11.5, flexShrink: 1 }} numberOfLines={1}>
                {c.current?.name}
              </Text>
              {running || !c.online || r.action === 'session.stop' ? (
                <>
                  <Dot color={c.online ? p.live : p.warn} />
                  <Text style={{ color: c.online ? p.live : p.warn, fontSize: 11.5 }}>
                    {r.action === 'session.stop'
                      ? t('chat.stopping')
                      : c.online
                        ? t('chat.running')
                        : t('chat.syncPending')}
                  </Text>
                </>
              ) : (
                <Text style={{ color: p.muted, fontSize: 11.5, flexShrink: 1 }} numberOfLines={1}>
                  · {name}
                </Text>
              )}
            </View>
          </Press>
          {!readOnly && g && project && c.canCreate(g, project) ? (
            <Press
              compact
              hitSlop={8}
              disabled={!r.id && (!!r.action || !!r.uncertain)}
              onPress={() => (r.id ? c.newRoom(g, project) : input.current?.focus())}
              label={t('chat.newSessionInProjectA11y', { project: name })}
              style={headButton}
            >
              <Icon icon="plus" size={17} color={p.sub} />
            </Press>
          ) : (
            <View style={{ width: 32 }} />
          )}
          <Press compact hitSlop={8} onPress={() => pop('info', false)}
            label={r.id && c.capability(r, 'session.panel') ? t('panel.title') : t('common.more')} style={headButton}>
            <Icon icon="more" color={p.sub} size={17} />
          </Press>
        </View>
        {!c.online && (
          <View style={{ margin: 10 }}>
            <Connection client={c} />
          </View>
        )}
        <ChatTranscript
          c={c}
          r={r}
          actions={actions}
          position={position}
          openChanges={openChanges}
          openPermissions={() => pop('perm')}
          stop={stop}
          requestStop={requestStop}
        />
        {!readOnly && r.agent === 'cc' && related?.status === 'attached' && (
          <Text style={[u.note, { paddingHorizontal: 18, paddingBottom: 4, color: p.sub }]}>
            {t('panel.relayHint')}
          </Text>
        )}
        {readOnly ? (
          <Text style={[u.note, { textAlign: 'center', padding: 16, color: p.muted }]}>{t('panel.readOnly')}</Text>
        ) : (
          <ChatDock
            c={c}
            r={r}
            input={input}
            slashQuery={slashQuery}
            openChanges={() => openChanges()}
            dock={dock}
            setDock={setDock}
            exclude={drawer.exclude}
            pop={pop}
            setEdit={setEdit}
            requestStop={requestStop}
            stop={stop}
            follow={position.scroll.follow}
            model={{ canPick, ccNew, canCreate: project?.can_create }}
          />
        )}
        {!readOnly && !!edit && !planExit && <MessageEditor item={edit} c={c} r={r} close={() => setEdit(undefined)} />}
        {file && <FileSheet key={file.uri} target={file} room={r} client={c} close={()=>setFile(undefined)} />}
        {sheet === 'model' && canPick && (
          <Float bottom={dock} close={close}>
            <Models c={c} r={r} close={close} />
          </Float>
        )}
        {!readOnly && sheet === 'perm' && (
          <Float bottom={dock} close={close} dialog={!!planExit}>
            {planExit ? <PlanExitConfirmation c={c} r={r} prompt={planExit} /> :
              <PermissionMenu c={c} r={r} close={close} />}
          </Float>
        )}
        {!readOnly && sheet === 'add' && (
          <Float bottom={dock} close={close}>
            <View style={u.line}>
              {(
                [
                  ['camera', t('chat.add.camera')],
                  ['image', t('chat.add.photo')],
                  ['file', t('chat.add.file')],
                ] as const
              ).map(([icon, label]) => (
                <Press
                  key={icon}
                  compact
                  label={label}
                  disabled={!c.uploads.supported(r) || !c.canEdit(r) || !!r.picking}
                  onPress={() => {
                    close()
                    void c.uploads.pick(r, icon)
                  }}
                  style={{
                    ...u.fill,
                    ...u.center,
                    backgroundColor: p.code,
                    paddingVertical: 14,
                    borderRadius: 15,
                    gap: 6,
                    opacity: c.uploads.supported(r) && c.canEdit(r) && !r.picking ? 1 : 0.55,
                  }}
                >
                  <Icon icon={icon} size={19} color={p.sub} />
                  <Text style={{ fontSize: 12.5, fontWeight: '500', color: p.sub }}>{label}</Text>
                </Press>
              ))}
            </View>
            {!c.uploads.supported(r) && <Text style={[u.small, { color: p.muted, textAlign: 'center' }]}>{t('chat.add.textOnly')}</Text>}
            <Divider />
            <Press
              compact
              style={{ ...u.line, paddingVertical: 8, paddingHorizontal: 6, borderRadius: 10 }}
              onPress={() => {
                setDraft(r, '/')
                close()
                requestAnimationFrame(() => { if (c.active === r) input.current?.focus() })
              }}
              disabled={hasAddDraft || !!r.question || !!r.pending || c.desktopApprovalPending(r) || !c.canEdit(r)}
            >
              <Icon icon="slash" size={16} color={p.sub} />
              <Text style={{ fontSize: 13.5, flex: 1, color: p.text }}>{t('chat.add.slashCommands')}</Text>
              <Icon icon="chevR" size={13} color={p.muted} />
            </Press>
          </Float>
        )}
        {!readOnly && sheet === 'stop' && (
          <Sheet title={t('chat.stop.title')} close={close}>
            <Text style={[u.note, { color: p.sub }]}>
              {c.current?.name} · {name} · {r.title}
            </Text>
            {running && (
              <Action
                text={t('chat.stop.turnOnly')}
                kind="soft"
                onPress={() => {
                  close()
                  void c.stop(r)
                }}
              />
            )}
            {fullStop ? (
              <>
                <Action
                  text={t('chat.stop.withRelated')}
                  kind="danger"
                  onPress={() => {
                    close()
                    void c.stop(r, true)
                  }}
                />
                <Text style={[u.note, { color: p.sub }]}>{r.agent === 'agy' ? t('chat.stop.agyTreeHint') : r.agent === 'cc' ? t('chat.stop.ccTasksHint') : t('chat.stop.withRelatedHint')}</Text>
              </>
            ) : (
              <Hint text={t('chat.stop.stateChanged')} />
            )}
          </Sheet>
        )}
      </ChatViewport>
      {diff && <ChangesSheet c={c} r={r} path={diff.path} scope={diff.scope} close={() => setDiff(undefined)} />}
    </ChatDrawerHost>
  )
}
