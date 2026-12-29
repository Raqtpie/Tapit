import { useState } from 'react'
import { Text, View } from 'react-native'
import { useStore } from 'zustand'
import type { Client, Room } from '../data/client'
import { useCopy } from '../i18n'
import { Divider, Icon, Press, Toggle, u, usePalette } from './design'

type Props = { c: Client; r: Room; close: () => void; focus: () => void }

export function AddMenu({ c, r, close, focus }: Props) {
  const t = useCopy(), p = usePalette()
  const setDraft = useStore(c.store, s => s.actions.setDraft)
  const hasAddDraft = useStore(c.store, s => !!s.draft.text)
  const draft = c.worktree.snapshot(r)
  const [picker, setPicker] = useState<typeof draft>()
  const editable = c.worktree.editable(r) && !draft?.loading
  const refresh = () => {
    setPicker(undefined)
    void c.worktree.refresh(r)
  }

  // Stay inside the + popover so switching branches never stacks two modals.
  // A refresh or a lost connection invalidates this exact list of choices.
  if (picker && picker === draft && picker.enabled && picker.workspace && editable) {
    return <>
      <View style={u.line}>
        <Press compact style={u.ic} label={t('common.back')} onPress={() => setPicker(undefined)}>
          <Icon icon="chevR" rotate={180} color={p.sub} />
        </Press>
        <Text style={[u.font, u.fill, { fontWeight: '600', color: p.text }]}>{t('worktree.start')}</Text>
        <Press compact style={u.ic} label={t('worktree.refresh')} onPress={refresh}>
          <Icon icon="reset" color={p.sub} />
        </Press>
      </View>
      <Text style={[u.note, { color: p.sub }]}>{t('worktree.hint')}</Text>
      <View>
        {picker.workspace.branches.map(branch => {
          const checked = picker.selected?.base === branch.name
          return (
            <Press key={branch.name} selected={checked} style={{ ...u.line, minHeight: 44, paddingHorizontal: 6 }}
              onPress={() => {
                c.worktree.choose(r, picker, branch)
                close()
              }}>
              <Text numberOfLines={1} ellipsizeMode="middle" style={[u.mono, u.fill, { color: checked ? p.info : p.text }]}>
                {branch.name}
              </Text>
              <Text style={[u.mono, u.small, { color: p.sub }]}>{branch.revision.slice(0, 8)}</Text>
              {checked && <Icon icon="check" color={p.info} />}
            </Press>
          )
        })}
      </View>
    </>
  }

  return (
    <>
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
          requestAnimationFrame(() => { if (c.active === r) focus() })
        }}
        disabled={hasAddDraft || !!r.question || !!r.pending || c.desktopApprovalPending(r) || !c.canEdit(r)}
      >
        <Icon icon="slash" size={16} color={p.sub} />
        <Text style={{ fontSize: 13.5, flex: 1, color: p.text }}>{t('chat.add.slashCommands')}</Text>
        <Icon icon="chevR" size={13} color={p.muted} />
      </Press>
      {draft && (draft.workspace || draft.enabled) && (
        <View style={{ paddingHorizontal: 6, gap: 5 }}>
          <View style={{ ...u.line, minHeight: 36 }}>
            <Icon icon="folder" color={p.sub} size={16} />
            <Text style={{ flex: 1, fontSize: 13.5, color: p.text }}>{t('worktree.toggle')}</Text>
            <Toggle label={t('worktree.toggle')} value={draft.enabled} disabled={!editable}
              onChange={value => c.worktree.setEnabled(r, draft, value)} />
          </View>
          {draft.enabled && (draft.workspace ? <>
            <Press label={[t('worktree.start'), draft.selected?.base ?? t('worktree.choose')].join(' · ')}
              style={{ ...u.line, minHeight: 36, paddingLeft: 24 }} disabled={!editable}
              onPress={() => setPicker(draft)}>
              <Text style={[u.note, { color: p.sub }]}>{t('worktree.start')}</Text>
              <Text style={[u.mono, u.fill, { color: p.info, textAlign: 'right' }]} numberOfLines={1} ellipsizeMode="middle">
                {draft.selected?.base ?? t('worktree.choose')}
              </Text>
              <Icon icon="chevR" size={13} color={p.muted} />
            </Press>
            {r.agent === 'codex' && <Text style={[u.small, { paddingLeft: 24, color: p.sub }]}>{t('worktree.detached')}</Text>}
          </> : (
            <View style={u.line}>
              <Text style={[u.small, u.fill, { color: draft.loading ? p.sub : p.caution }]}>
                {t(draft.loading ? 'worktree.loading' : 'worktree.missing')}
              </Text>
              {editable && c.worktree.supported(r) && (
                <Press onPress={refresh} label={t('worktree.refresh')}>
                  <Text style={[u.note, { color: p.info }]}>{t('common.refresh')}</Text>
                </Press>
              )}
            </View>
          ))}
        </View>
      )}
    </>
  )
}
