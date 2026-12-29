import { useState } from 'react'
import { ActivityIndicator, Text, TextInput, View } from 'react-native'
import { useStore } from 'zustand'
import type { Client } from '../data/client'
import { validNewTitle, type SessionMenu } from '../data/sessionManagement'
import { useCopy } from '../i18n'
import { Action, AgentIcon, Sheet, titleOf, u, usePalette } from './design'

export function SessionActions({ c }: { c: Client }) {
  const p = usePalette(), t = useCopy()
  const menu = useStore(c.store, s => s.manage)
  // Only a visible sheet needs to react to catalog or activity changes.
  useStore(c.store, s => s.manage ? s.workspace : undefined)
  useStore(c.store, s => s.manage ? s.transcript?.phase : undefined)
  if (!menu) return null
  const { room, stage } = menu
  const current = c.management.available(room)
  const actions = menu.actions.filter(a => current.includes(a))
  const deleting = stage === 'delete'
  const renaming = stage === 'rename'
  const expired = !actions.length || (deleting && !actions.includes('delete')) ||
    (renaming && !actions.includes('rename')) || room.title !== menu.title
  const close = () => c.management.close(menu)
  return (
    <Sheet title={t(stage === 'desktop' ? 'session.deleteDesktop' : expired ? 'session.menu' : deleting ? 'session.deleteTitle' : renaming ? 'session.rename' : 'session.menu')} close={close}>
      <View style={{ backgroundColor: p.code, borderRadius: 14, padding: 14, gap: 5 }}>
        <Text numberOfLines={3} style={[u.font, { color: p.text, fontWeight: '600' }]}>
          {menu.title || t('chat.untitled')}
        </Text>
        <View style={{ ...u.line, gap: 5 }}>
          <AgentIcon agent={room.agent} size={14} />
          <Text numberOfLines={2} style={[u.fill, u.small, { color: p.sub }]}>
            {[titleOf(room.agent), c.projectName(room), c.current?.name].filter(Boolean).join(' · ')}
          </Text>
        </View>
      </View>
      {stage === 'working' ? <ActivityIndicator color={p.info} /> : stage === 'desktop' ? (
        <DesktopDelete c={c} menu={menu} />
      ) : stage === 'unconfirmed' ? (
        <Text accessibilityLiveRegion="polite" style={[u.font, { color: p.sub }]}>{t('session.deleteUnconfirmed')}</Text>
      ) : stage === 'failed' || expired ? (
        <Text accessibilityLiveRegion="polite" style={[u.font, { color: p.sub }]}>
          {t(stage === 'failed' ? 'notice.manageUnknown' : 'session.changed')}
        </Text>
      ) : renaming ? <Rename c={c} menu={menu} /> : (
        <>
          {deleting && <Text style={[u.font, { color: p.text }]}>{t(room.agent === 'cc' ? 'session.deleteClaudeHint' : 'session.deleteHint')}</Text>}
          {!!(room.draft || room.queue.length) && (actions.includes('delete') || actions.includes('archive')) && (
            <Text style={[u.small, { color: p.caution }]}>{t('session.unsent')}</Text>
          )}
          {deleting ? (
            <View style={{ ...u.line, gap: 10 }}>
              <Action text={t('common.cancel')} kind="soft" onPress={close} style={u.fill} />
              <Action text={t('session.deleteConfirm')} kind="dangerSolid" style={u.fill}
                onPress={() => void c.management.confirmDelete(menu)} />
            </View>
          ) : (
            <>
              {actions.includes('rename') && <Action text={t('session.rename')} kind="soft"
                onPress={() => void c.management.choose(menu, 'rename')} />}
              {actions.includes('archive') && <Action text={t('session.archive')} kind="soft"
                onPress={() => void c.management.choose(menu, 'archive')} />}
              {actions.includes('delete') && <Action text={t('session.delete')} kind="danger"
                onPress={() => void c.management.choose(menu, 'delete')} />}
            </>
          )}
        </>
      )}
    </Sheet>
  )
}

function DesktopDelete({ c, menu }: { c: Client; menu: SessionMenu }) {
  const t = useCopy(), p = usePalette()
  const [checking, setChecking] = useState(false)
  const source = c.management.deleteSource(menu.room)
  const check = async () => {
    if (checking) return
    setChecking(true)
    try { await c.management.checkDelete(menu) } finally { setChecking(false) }
  }
  return <>
    <Text accessibilityLiveRegion="polite" style={[u.font, { color: p.text }]}>
      {source ? t('session.deleteIn', { source }) : t('session.deleteLocate')}
    </Text>
    <Text style={[u.small, { color: p.sub }]}>{t('session.deleteCheck')}</Text>
    <Action kind="soft" text={t('session.deleteRefresh')} disabled={checking} onPress={() => void check()} />
  </>
}

function Rename({ c, menu }: { c: Client; menu: SessionMenu }) {
  const [value, setValue] = useState(menu.title)
  const t = useCopy(), p = usePalette()
  const save = () => void c.management.rename(menu, value)
  return <>
    <TextInput autoFocus selectTextOnFocus value={value} onChangeText={setValue}
      accessibilityLabel={t('session.newTitle')} placeholder={t('session.newTitle')}
      placeholderTextColor={p.muted} autoCapitalize="none" autoCorrect={false}
      returnKeyType="done" onSubmitEditing={save}
      style={[u.font, { color: p.text, borderColor: p.border, borderWidth: 1,
        borderRadius: 14, paddingHorizontal: 14, minHeight: 48 }]} />
    {Array.from(value.trim()).length > 256 &&
      <Text accessibilityLiveRegion="polite" style={[u.small,{ color: p.caution }]}>{t('session.titleTooLong')}</Text>}
    <View style={{ ...u.line, gap: 10 }}>
      <Action text={t('common.cancel')} kind="soft" style={u.fill} onPress={() => c.management.close(menu)} />
      <Action text={t('session.save')} disabled={!validNewTitle(value,menu.title)} style={u.fill} onPress={save} />
    </View>
  </>
}
