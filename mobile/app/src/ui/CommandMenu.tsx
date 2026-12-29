import { useEffect, useState, useSyncExternalStore } from 'react'
import { FlatList, Keyboard, Text, View } from 'react-native'
import { useStore } from 'zustand'
import type { Client, Room } from '../data/client'
import {
  isBtw, matchesCommand, parseSlash, validCommandArgs,
  type CommandList, type CommandReview, type HostCommand,
} from '../data/slashCommands'
import { useCopy } from '../i18n'
import { localCommands, type LocalCommand } from './commandPresentation'
import { Action, Press, Sheet, popShadow, stateText, titleOf, u, usePalette } from './design'

type Props = {
  c: Client
  r: Room
  query: string
  dock: number
  pop: (target: 'model' | 'tree' | 'info' | 'perm' | 'add') => void
  openChanges: () => void
  focus: () => void
}

function ClaudeSides({ c, r, original, close }: Pick<Props, 'c' | 'r'> & { original: string; close: () => void }) {
  const p = usePalette(), t = useCopy()
  const [failed, fail] = useState(false)
  const snapshot = useSyncExternalStore(c.subscribe, () => c.panel.snapshot(r))
  useEffect(() => {
    void c.panel.read(r)
    return () => c.panel.clear(r)
  }, [c, r])
  const items = snapshot?.panel?.items.filter(item => item.kind === 'side' && item.can_open) ?? []
  const message = failed ? 'slash.sideBusy' : !snapshot || snapshot.status === 'loading' ? 'panel.loading'
    : snapshot.status === 'error' ? 'panel.failed' : !items.length ? 'slash.noSide'
      : parseSlash(original)?.args ? 'slash.moveDraft' : 'slash.selectSide'
  return (
    <Sheet title={t('panel.side')} close={close}>
      <Text style={[u.note, { color: p.sub }]}>{t(message)}</Text>
      {items.map(item => <Press key={item.id} style={{ ...u.line, paddingVertical: 10 }} onPress={() => {
        if (!c.slashCommands.chooseSide(r, item, original)) fail(true)
      }}>
        <Text numberOfLines={2} style={[u.font, u.fill, { color: p.text }]}>{item.title}</Text>
        <Text style={{ color: p.muted }}>›</Text>
      </Press>)}
    </Sheet>
  )
}

// The command list is scoped to a visit, not a search term. Typing arguments
// filters the current list locally, with no keystrokes sent to the computer.
export function CommandMenu({ c, r, query, dock, pop, openChanges, focus }: Props) {
  const p = usePalette(), t = useCopy()
  const sourceName = (source: string) => {
    switch (source) {
      case 'builtin': return t('slash.builtin')
      case 'skill': return t('slash.skill')
      case 'plugin': return t('slash.plugin')
      case 'user': return t('slash.user')
      default: return source
    }
  }
  const draft = useStore(c.store, s => query ? s.draft : undefined)
  const [list, setList] = useState<CommandList | 'loading' | 'error'>()
  const [choosing, choose] = useState<string>()
  const [reload, refresh] = useState(0)
  const [review, setReview] = useState<CommandReview>()
  const outcome = useStore(c.store, () => c.slashCommands.outcome(r))
  const [status, showStatus] = useState(false)
  const discover = !!query && c.slashCommands.available(r)
  const revision = c.permissions.snapshot(r)?.revision
  useEffect(() => {
    if (!discover) {
      setList(undefined)
      return
    }
    let open = true
    setList('loading')
    void c.slashCommands.discover(r).then(next => {
      if (open) setList(next ?? 'error')
    })
    return () => {
      open = false
      c.slashCommands.clear(r)
    }
  }, [c, r, r.version, r.turn, r.phase, discover, revision, reload])

  const close = () => {
    if (review) c.slashCommands.cancel(review)
    setReview(undefined)
    if (outcome) c.slashCommands.dismiss(r, outcome)
    showStatus(false)
  }
  const target = [titleOf(r.agent), c.current?.name, c.projectName(r), r.title || t('chat.untitled')].filter(Boolean).join(' · ')
  if (status) return (
    <Sheet title={t('slash.status')} close={close}>
      <Text style={[u.note, { color: p.sub }]}>{target}</Text>
      <Text style={[u.h2, { color: p.text }]}>{stateText(r, c)}</Text>
      {!!r.note && <Text style={[u.note, { color: p.sub }]}>{r.note}</Text>}
      <Action text={t('chat.details')} kind="soft" onPress={() => { close(); pop('info') }} />
    </Sheet>
  )
  if (outcome) return (
    <Sheet title={t('slash.result')} close={close}>
      <Text style={[u.note, { color: p.sub }]}>{target}</Text>
      <Text selectable style={[u.font, { color: p.text }]}>
        {outcome.state === 'done' ? outcome.text :
          t(outcome.state === 'unknown' ? 'slash.unknown' : outcome.state === 'failed' ? 'slash.failed' : 'session.changed')}
      </Text>
      <Action text={t('common.close')} kind="soft" onPress={close} />
    </Sheet>
  )
  if (review) {
    const { command, args } = review
    const current = c.slashCommands.canConfirm(r, review)
    const run = () => {
      if (!c.slashCommands.canConfirm(r, review)) return
      setReview(undefined)
      void c.slashCommands.confirm(r, review)
    }
    return (
      <Sheet title={t('slash.review')} close={close}>
        <Text style={[u.note, { color: p.sub }]}>{target}</Text>
        <View style={{ padding: 12, gap: 4, backgroundColor: p.code, borderRadius: 12 }}>
          <Text style={[u.small, { color: p.sub }]}>{sourceName(command.source)}</Text>
          <Text selectable style={[u.mono, { color: p.text }]}>/{command.name}{args && ' ' + args}</Text>
          {!!command.description && <Text style={[u.note, { color: p.sub }]}>{command.description}</Text>}
        </View>
        <Text style={[u.note, { color: p.caution }]}>{t(current ? 'slash.hint' : 'session.changed')}</Text>
        <View style={u.line}>
          <Action text={t('common.cancel')} kind="soft" onPress={close} style={u.fill} />
          <Action text={t('slash.run')} onPress={run} disabled={!current} style={u.fill} />
        </View>
      </Sheet>
    )
  }

  if (!query || !draft) return null
  if (choosing && choosing === draft.text && c.slashCommands.canChooseSide(r))
    return <ClaudeSides c={c} r={r} original={choosing} close={() => choose(undefined)} />
  const args = parseSlash(draft.text)?.args ?? ''
  const invalid = !validCommandArgs(args)
  const commands = discover && list && typeof list === 'object' && c.slashCommands.visible(r, list) ? list : undefined
  const local = localCommands(c, r, query, args).filter(item => item[2] !== 'side' || !commands?.items.some(isBtw))
  const native = commands?.items.filter(item => matchesCommand(item, query, args, r.agent)) ?? []
  // Keep built-ins and quick actions above long skill catalogs, in the same
  // searchable list. A shortcut always retains its local handler and label.
  const items = [
    ...native.filter(item => item.source === 'builtin'),
    ...local,
    ...native.filter(item => item.source !== 'builtin'),
  ]
  const { version, turn } = r
  const current = () => c.active === r && r.version === version && r.turn === turn &&
    c.canEdit(r) && draft === c.store.getState().draft
  const localAction = (item: LocalCommand) => {
    if (!current() || !localCommands(c, r, query, args).includes(item)) return
    const action = item[2]
    Keyboard.dismiss()
    if (action === 'side') return choose(draft.text)
    c.store.getState().actions.setDraft(r, '')
    if (action === 'new') {
      const group = c.group(r.agent), project = c.project(r)
      if (group && project) c.newRoom(group, project)
    } else if (action === 'rename' || action === 'archive') {
      c.management.open(r)
      const menu = c.management.menu
      if (action === 'rename' && menu?.room === r) void c.management.choose(menu, 'rename')
    } else if (action === 'changes') openChanges()
    else if (action === 'status') showStatus(true)
    else pop(action)
  }
  const select = (cmd: HostCommand) => {
    if (!current()) return
    const next = c.slashCommands.prepare(r, cmd)
    if (!next) return focus()
    Keyboard.dismiss()
    setReview(next)
  }
  const label = { ...u.small, color: p.sub, fontWeight: '600', paddingHorizontal: 10, paddingVertical: 4 } as const
  const row = { paddingHorizontal: 10, paddingVertical: 8, borderRadius: 12 } as const
  const nameStyle = { ...u.mono, ...u.fill, fontSize: 13.5, fontWeight: '600', color: p.text } as const
  const busy = r.phase === 'running' && (r.agent === 'cc' || r.agent === 'codex')
  const message = invalid ? 'slash.invalidArgs' : list === 'loading' ? 'slash.loading' :
    busy && !local.length && !native.length ? 'slash.idleOnly' :
    list === 'error' && !local.length ? 'slash.unavailable' : !local.length && !native.length ? 'slash.empty' :
      commands?.incomplete ? 'slash.partial' : undefined
  return (
    <View pointerEvents="box-none" style={{
      position: 'absolute', left: 14, right: 14, top: 6, bottom: dock + 24, zIndex: 30, justifyContent: 'flex-end',
    }}>
      <View style={[popShadow(p), {
        maxHeight: 338, flexShrink: 1, padding: 6, gap: 2, borderRadius: 20,
        backgroundColor: p.surface, borderWidth: 1, borderColor: p.border,
      }]}>
        {!!items.length && (
          <View style={{ ...u.line, justifyContent: 'space-between' }}>
            <Text numberOfLines={1} style={[label, { flexShrink: 1 }]}>{busy ? t('slash.availableNow') : titleOf(r.agent)}</Text>
            <Text style={label}>{t('slash.count', { count: items.length })}</Text>
          </View>
        )}
        <FlatList
          key={query}
          keyboardShouldPersistTaps="handled"
          style={{ flexGrow: 0, flexShrink: 1 }}
          data={items}
          keyExtractor={item => 'id' in item ? 'host-' + item.id : item[0]}
          renderItem={({ item }) => !('id' in item) ? (
            <Press compact label={item[0] + ' · ' + t(item[1])} onPress={() => localAction(item)} style={{ ...u.line, ...row }}>
              <Text numberOfLines={1} style={nameStyle}>{item[0]}</Text>
              <Text numberOfLines={1} style={[u.small, { color: p.sub, maxWidth: '56%' }]}>{t(item[1])} · Tapit</Text>
            </Press>
          ) : (
            <Press compact label={['/' + item.name, sourceName(item.source), item.description].filter(Boolean).join(' · ')}
              disabled={invalid} style={row} onPress={() => select(item)}>
              <View style={u.line}>
                <Text numberOfLines={1} ellipsizeMode="middle" style={nameStyle}>/{item.name}{r.agent === 'codex' && isBtw(item) && ' · /side'}</Text>
                <Text numberOfLines={1} style={[u.small, { color: p.sub, maxWidth: '46%' }]}>
                  {isBtw(item) ? t('slash.question') + ' · ' : item.args ? t('slash.args') + ' · ' : ''}{sourceName(item.source)}
                </Text>
              </View>
              {!!item.description && <Text numberOfLines={2} style={[u.small, { color: p.sub }]}>{item.description}</Text>}
            </Press>
          )}
          ListFooterComponent={message ? (
            <Text accessibilityLiveRegion="polite" style={[label, { color: invalid ? p.caution : p.sub }]}>{t(message)}</Text>
          ) : undefined}
        />
        <View style={{ ...u.line, borderTopWidth: 1, borderColor: p.sep }}>
          <Press compact label={t('slash.keep')} style={{ ...u.fill, ...row }} onPress={() => {
            if (!current()) return
            if (c.store.getState().actions.keepCommandText(r, draft, version)) focus()
          }}>
            <Text style={[u.note, { color: p.info }]}>{t('slash.keep')}</Text>
          </Press>
          {discover && list !== 'loading' && (
            <Press compact label={t('common.refresh')} style={row} onPress={() => refresh(n => n + 1)}>
              <Text style={[u.note, { color: p.sub }]}>{t('common.refresh')}</Text>
            </Press>
          )}
        </View>
      </View>
    </View>
  )
}
