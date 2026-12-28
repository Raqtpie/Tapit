import { ActivityIndicator, Text, View } from 'react-native'
import { useStore } from 'zustand'
import type { Client } from '../data/client'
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
  const expired = !actions.length || (deleting && !actions.includes('delete')) || room.title !== menu.title
  const close = () => c.management.close(menu)
  return (
    <Sheet title={t(deleting && !expired ? 'session.deleteTitle' : 'session.menu')} close={close}>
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
      {stage === 'working' ? <ActivityIndicator color={p.info} /> : stage === 'failed' || expired ? (
        <Text accessibilityLiveRegion="polite" style={[u.font, { color: p.sub }]}>
          {t(stage === 'failed' ? 'notice.manageUnknown' : 'session.changed')}
        </Text>
      ) : (
        <>
          {deleting && <Text style={[u.font, { color: p.text }]}>{t('session.deleteHint')}</Text>}
          {!!(room.draft || room.queue.length) && (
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
