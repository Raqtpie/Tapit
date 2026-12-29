import { useEffect, useMemo, useRef, useState } from 'react'
import { Keyboard, Linking, StyleSheet, Text, TextInput, View } from 'react-native'
import type { Client, Room } from '../data/client'
import { phonePulls } from '../data/core'
import {
  parsePull, pullId, pullName, pullTarget, pullURL, type Pull, type PullChange, type RemovedPull,
} from '../data/localPulls'
import { useCopy, type CopyKey } from '../i18n'
import { Action, Card, Divider, Icon, Press, Sheet, u, usePalette } from './design'

// This section intentionally has no PanelItem or remote write path. A local
// mark never overrides the status or presence of a computer-provided PR.
export function PhonePulls({ c, r }: { c: Client; r: Room }) {
  const p = usePalette(), t = useCopy()
  const device = c.current?.device
  const target = useMemo(() => pullTarget(device ?? '', r), [device, r, r.key])
  const [rows, setRows] = useState<Pull[]>([])
  const [link, setLink] = useState('')
  const [editing, edit] = useState(false)
  const [error, report] = useState<CopyKey>()
  const [removed, setRemoved] = useState<RemovedPull>()
  const [saving, setSaving] = useState(false)
  const alive = useRef(false)
  const pending = useRef(false)
  const current = () => alive.current && !!target && c.current?.device === target.device &&
    r.key === target.key && c.panel.available(r)
  useEffect(() => {
    if (!target) return
    alive.current = true
    let cancelled = false
    void phonePulls.list(target).then(items => {
      if (!cancelled && current()) setRows(items)
    }).catch(() => {
      if (!cancelled && current()) report('panel.saveFailed')
    })
    return () => {
      cancelled = true
      alive.current = false
    }
  }, [target])
  if (!target) return null

  const draft = parsePull(link)
  const duplicate = !!draft && rows.some(row => pullId(row) === pullId(draft))
  const change = async (op: PullChange) => {
    if (!target || !current() || pending.current) return
    pending.current = true
    setSaving(true)
    report(undefined)
    Keyboard.dismiss()
    try {
      const next = await phonePulls.change(target, op)
      if (!current()) return
      setRows(next.items)
      setRemoved(next.removed)
      if (op.action === 'add' && !next.duplicate) setLink('')
    } catch {
      if (current()) report('panel.saveFailed')
    } finally {
      pending.current = false
      if (current()) setSaving(false)
    }
  }
  const open = async (row: Pull) => {
    if (!current() || pending.current || !rows.includes(row)) return
    report(undefined)
    try { await Linking.openURL(pullURL(row)) }
    catch { if (current()) report('chat.message.openFailed') }
  }
  const close = () => {
    setLink('')
    edit(false)
  }
  const failure = !!error && <Text accessibilityLiveRegion="polite" style={[u.note, { color: p.caution }]}>{t(error)}</Text>
  const undo = removed && <View style={[s.undo, { backgroundColor: p.inset }]}>
    <Text accessibilityLiveRegion="polite" style={[u.small, u.fill, { color: p.sub }]}>
      {t('panel.removed', { name: pullName(removed.pull) })}
    </Text>
    <Press disabled={saving} onPress={() => void change({ action: 'undo', removed })}>
      <Text style={[s.label, { color: p.info }]}>{t('panel.undo')}</Text>
    </Press>
  </View>
  const row = (pull: Pull, i: number) => {
    const name = pullName(pull)
    return (
      <View key={pullId(pull)}>
        {i > 0 && <Divider />}
        <View style={s.row}>
          <Press disabled={saving} label={t('panel.openPR', { name })} style={{ ...u.line, ...u.fill }}
            onPress={() => void open(pull)}>
            <Icon icon="globe" size={15} color={p.sub} />
            <Text numberOfLines={2} ellipsizeMode="middle" style={[s.label, u.fill, { color: p.text }]}>{name}</Text>
          </Press>
          <Press label={t('panel.removePR', { name })} style={u.center} disabled={saving}
            onPress={() => void change({ action: 'remove', pull })}>
            <Icon icon="close" size={13} color={p.muted} />
          </Press>
        </View>
      </View>
    )
  }

  return <View style={{ gap: 7 }}>
    <Press style={{ ...u.line, paddingHorizontal: 3 }} label={t('panel.addPR')} onPress={() => edit(true)}>
      <Text style={[s.label, u.fill, { color: p.text }]}>{t('panel.localPR')}</Text>
      {!!rows.length && <Text style={[u.small, { color: p.sub }]}>{rows.length}</Text>}
      <View style={[s.add, { backgroundColor: p.infoBg }]}><Icon icon="plus" size={14} color={p.info} /></View>
    </Press>
    {!editing && failure}
    {!editing && undo}
    {!!rows.length && <Card style={{ borderColor: p.border, borderWidth: 1 }}>
      {rows.slice(0, 2).map(row)}
      {rows.length > 2 && <>
        <Divider />
        <Press style={u.center} onPress={() => edit(true)}>
          <Text style={[s.label, { color: p.info }]}>{t('panel.viewAll')}</Text>
        </Press>
      </>}
    </Card>}
    {editing && <Sheet title={t('panel.localPR')} close={close}>
      <Text style={[u.note, { color: p.sub }]}>{t('panel.localHint')}</Text>
      <TextInput accessibilityLabel={t('panel.prURL')} autoCorrect={false} spellCheck={false}
        keyboardType="url" autoComplete="off" autoCapitalize="none" maxLength={512} editable={!saving}
        value={link} onChangeText={value => { setLink(value); report(undefined) }}
        placeholder="https://github.com/owner/repo/pull/42" placeholderTextColor={p.sub}
        style={[s.input, { color: p.text, backgroundColor: p.inset }]} />
      {!!link.trim() && <Text accessibilityLiveRegion="polite" style={[u.small, { color: !draft || duplicate ? p.caution : p.sub }]}>
        {!draft ? t('panel.invalidPR') : duplicate ? t('panel.duplicatePR') : pullName(draft)}
      </Text>}
      <Action text={t('panel.addPR')} disabled={!draft || duplicate || saving}
        onPress={() => { if (draft) void change({ action: 'add', pull: draft }) }} />
      {failure}
      {undo}
      {!!rows.length && <Card style={{ borderColor: p.border, borderWidth: 1 }}>{rows.map(row)}</Card>}
    </Sheet>}
  </View>
}

const s = StyleSheet.create({
  row: { ...u.line, paddingLeft: 12, gap: 2 },
  label: { fontSize: 13, fontWeight: '500', lineHeight: 19 },
  input: { minHeight: 46, paddingHorizontal: 12, borderRadius: 12, fontSize: 14 },
  add: { ...u.center, width: 26, height: 26, borderRadius: 13 },
  undo: { ...u.line, paddingHorizontal: 10, borderRadius: 12 },
})
