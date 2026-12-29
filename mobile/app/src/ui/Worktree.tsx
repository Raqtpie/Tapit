import { useState } from 'react'
import { Keyboard, StyleSheet, Switch, Text, View } from 'react-native'
import type { Client, Room } from '../data/client'
import { useCopy } from '../i18n'
import { Icon, Press, Sheet, u, usePalette } from './design'

// The dock renders from the transcript snapshot. Scope an open picker to the
// exact branch offer so an old tap cannot act on a new project or revision.
export function Worktree({ c, r }: { c: Client; r: Room }) {
  const t = useCopy()
  const p = usePalette()
  const draft = c.worktree.snapshot(r)
  const [picker, setPicker] = useState<typeof draft>()
  if (!draft || (!draft.enabled && !draft.workspace)) return null
  const { enabled, workspace, selected, loading } = draft
  const disabled = loading || !c.worktree.editable(r)
  const close = () => setPicker(undefined)
  const refresh = () => {
    close()
    void c.worktree.refresh(r)
  }
  return (
    <View style={{ paddingHorizontal: 3, paddingBottom: 6, borderBottomColor: p.sep, borderBottomWidth: StyleSheet.hairlineWidth }}>
      <View style={u.line}>
        <Text style={[u.note, { color: p.text, fontWeight: '600' }]}>{t('worktree.toggle')}</Text>
        <Text numberOfLines={1} style={[u.fill, u.small, { color: p.sub }]}>
          {workspace && t('worktree.local', { name: c.current?.name ?? '' })}
        </Text>
        <Switch accessibilityLabel={t('worktree.toggle')} value={enabled} disabled={disabled}
          trackColor={{ true: p.live }} onValueChange={value => c.worktree.setEnabled(r, draft, value)} />
      </View>
      {workspace && enabled && (
        <Press label={[t('worktree.start'), selected?.base ?? t('worktree.choose')].join(' · ')}
          style={{ ...u.line, minHeight: 36 }} disabled={disabled}
          onPress={() => { Keyboard.dismiss(); setPicker(draft) }}>
          <Text style={[u.small, { color: p.sub }]}>{t('worktree.start')}</Text>
          <Text numberOfLines={1} ellipsizeMode="middle" style={[u.fill, u.mono, { color: p.info }]}>
            {selected?.base ?? t('worktree.choose')}
          </Text>
          {selected && <Text style={[u.mono, u.small, { color: p.sub }]}>{selected.revision.slice(0, 8)}</Text>}
          <Icon icon="chevD" color={p.sub} size={12} />
        </Press>
      )}
      {workspace && selected && (
        <Text style={[u.small, { color: p.sub }]}>{t(r.agent === 'codex' ? 'worktree.detached' : 'worktree.create')}</Text>
      )}
      {workspace && !enabled && (
        <View style={{ ...u.line, minHeight: 26 }}>
          <Text style={[u.small, { color: p.sub }]}>{t('worktree.current')}</Text>
          <Text numberOfLines={1} ellipsizeMode="middle" style={[u.fill, u.mono, { color: p.sub }]}>
            {workspace.current ?? '—'}
          </Text>
        </View>
      )}
      {!workspace && (
        <View style={u.line}>
          <Text style={[u.small, u.fill, { color: loading ? p.sub : p.caution }]}>
            {t(loading ? 'worktree.loading' : 'worktree.missing')}
          </Text>
          {!disabled && c.worktree.supported(r) && (
            <Press onPress={refresh} label={t('worktree.refresh')}>
              <Text style={[u.note, { color: p.info }]}>{t('common.refresh')}</Text>
            </Press>
          )}
        </View>
      )}
      {picker === draft && workspace && enabled && !disabled && (
        <Sheet title={t('worktree.start')} close={close}>
          <Text style={[u.note, { color: p.sub }]}>{t('worktree.hint')}</Text>
          <Press style={{ ...u.line, minHeight: 40 }} label={t('worktree.refresh')} onPress={refresh}>
            <Icon icon="reset" size={15} color={p.info} />
            <Text style={[u.note, { color: p.info }]}>{t('worktree.refresh')}</Text>
          </Press>
          {workspace.branches.map(branch => {
            const checked = selected?.base === branch.name
            return (
              <Press key={branch.name} selected={checked} style={{ ...u.line, minHeight: 44 }}
                onPress={() => { c.worktree.choose(r, draft, branch); close() }}>
                <Text style={[u.mono, u.fill, { color: checked ? p.info : p.text }]}>{branch.name}</Text>
                <Text style={[u.mono, u.small, { color: p.sub }]}>{branch.revision.slice(0, 8)}</Text>
                {checked && <Icon icon="check" color={p.info} />}
              </Press>
            )
          })}
        </Sheet>
      )}
    </View>
  )
}
