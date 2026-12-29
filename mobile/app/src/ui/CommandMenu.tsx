import { useEffect, useState } from 'react'
import { FlatList, Keyboard, Text, View } from 'react-native'
import { useStore } from 'zustand'
import type { Client, Room } from '../data/client'
import {
  matchesCommand, parseSlash, validCommandArgs,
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
  pop: (target: 'model' | 'tree' | 'info' | 'perm') => void
  openChanges: () => void
  focus: () => void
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
  const [host, showHost] = useState(false)
  const [reload, refresh] = useState(0)
  const [review, setReview] = useState<CommandReview>()
  const outcome = useStore(c.store, () => c.slashCommands.outcome(r))
  const [status, showStatus] = useState(false)
  const discover = !!query && c.slashCommands.available(r)
  const revision = c.permissions.snapshot(r)?.revision
  useEffect(() => {
    if (!discover) {
      setList(undefined)
      showHost(false)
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
  }, [c, r, r.version, r.turn, discover, revision, reload])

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
  const args = parseSlash(draft.text)?.args ?? ''
  const invalid = !validCommandArgs(args)
  const commands = discover && list && typeof list === 'object' && c.slashCommands.visible(r, list) ? list : undefined
  const tabs = query === '/' && !args && !!commands?.items.length
  const local = tabs && host ? [] : localCommands(c, r, query, args)
  const native = tabs && !host ? [] : commands?.items.filter(item => matchesCommand(item, query, args)) ?? []
  const { version, turn } = r
  const current = () => c.active === r && r.version === version && r.turn === turn &&
    c.canEdit(r) && draft === c.store.getState().draft
  const localAction = (item: LocalCommand) => {
    if (!current() || !localCommands(c, r, query, args).includes(item)) return
    c.store.getState().actions.setDraft(r, '')
    const action = item[2]
    Keyboard.dismiss()
    if (action === 'rename') {
      c.management.open(r)
      const menu = c.management.menu
      if (menu?.room === r) void c.management.choose(menu, 'rename')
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
  const message = invalid ? 'slash.invalidArgs' : list === 'loading' ? 'slash.loading' :
    list === 'error' ? 'slash.unavailable' : !local.length && !native.length ? 'slash.empty' :
      commands?.incomplete && (!tabs || host) ? 'slash.partial' : undefined
  return (
    <View pointerEvents="box-none" style={{
      position: 'absolute', left: 14, right: 14, top: 6, bottom: dock + 24, zIndex: 30, justifyContent: 'flex-end',
    }}>
      <View style={[popShadow(p), {
        maxHeight: 338, flexShrink: 1, padding: 6, gap: 2, borderRadius: 20,
        backgroundColor: p.surface, borderWidth: 1, borderColor: p.border,
      }]}>
        {tabs && (
          <View style={{ ...u.line, borderRadius: 14, padding: 3, backgroundColor: p.code }}>
            {['Tapit', titleOf(r.agent)].map((name, i) => (
              <Press compact key={name} selected={host === !!i} label={name} onPress={() => showHost(!!i)}
                style={{ ...u.fill, ...u.center, paddingVertical: 6, borderRadius: 11,
                  backgroundColor: host === !!i ? p.surface : 'transparent' }}>
                <Text numberOfLines={1} style={[u.small, { fontWeight: '600', color: host === !!i ? p.text : p.sub }]}>
                  {name}
                </Text>
              </Press>
            ))}
          </View>
        )}
        <FlatList
          key={query + (host ? ':host' : ':local')}
          keyboardShouldPersistTaps="handled"
          style={{ flexGrow: 0, flexShrink: 1 }}
          data={native}
          keyExtractor={item => item.id}
          ListHeaderComponent={<>
            {!tabs && local.length > 0 && <Text style={label}>Tapit</Text>}
            {local.map(item => (
              <Press key={item[0]} compact label={item[0]} onPress={() => localAction(item)} style={{ ...u.line, ...row }}>
                <Text numberOfLines={1} style={nameStyle}>{item[0]}</Text>
                <Text numberOfLines={1} style={[u.small, { color: p.sub, maxWidth: '52%' }]}>{t(item[1])}</Text>
              </Press>
            ))}
            {!tabs && native.length > 0 && <Text style={label}>{titleOf(r.agent)}</Text>}
          </>}
          renderItem={({ item }) => (
            <Press compact label={['/' + item.name, sourceName(item.source), item.description].filter(Boolean).join(' · ')}
              disabled={invalid} style={row} onPress={() => select(item)}>
              <View style={u.line}>
                <Text numberOfLines={1} style={nameStyle}>/{item.name}</Text>
                <Text numberOfLines={1} style={[u.small, { color: p.sub, maxWidth: '46%' }]}>
                  {item.args ? t('slash.args') + ' · ' : ''}{sourceName(item.source)}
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
