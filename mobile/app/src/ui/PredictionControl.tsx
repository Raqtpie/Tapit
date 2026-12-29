import { useState } from 'react'
import { ActivityIndicator, Keyboard, Text, View } from 'react-native'
import type { Client, Room } from '../data/client'
import { useCopy } from '../i18n'
import { Action, Divider, Icon, Press, Sheet, Toggle, u, usePalette } from './design'

type Props = {
  c: Client
  r: Room
  view: NonNullable<ReturnType<Client['prediction']['view']>>
  focus: () => void
}

// Stage the switch until the user confirms it. Cancel and backdrop dismissal
// must never enable automatic model requests.
function Options({ c, r, view }: { c: Client; r: Room; view: Exclude<Props['view'], { state: 'offer' }> }) {
  const t = useCopy(), p = usePalette()
  const enabled = c.prediction.automatic(r)
  const [selected, setSelected] = useState(enabled)
  const close = () => c.prediction.dismiss(r, view)
  return (
    <Sheet title={t('prediction.title')} close={close}>
      <Text style={[u.font, { color: p.sub }]}>{t('prediction.usage')}</Text>
      <Divider />
      <View style={u.line}>
        <Text style={[u.fill, u.font, { fontWeight: '600', color: p.text }]}>{t('prediction.auto')}</Text>
        <Toggle label={t('prediction.auto')} value={selected} onChange={setSelected} />
      </View>
      <Text style={[u.note, { color: p.sub }]}>{t('prediction.autoHint')}</Text>
      {selected !== enabled ? (
        <Action text={t(selected ? 'prediction.enable' : 'prediction.disable')}
          onPress={() => c.prediction.setAutomatic(r, view, selected)} />
      ) : (
        <Action text={t('prediction.generate')} icon="spark" onPress={() => void c.prediction.generate(r, view)} />
      )}
      <Action text={t('common.cancel')} kind="soft" onPress={close} />
    </Sheet>
  )
}

// Keep an off control reachable even while typing or waiting for a turn.
export function StopAutomatic({ c, r }: { c: Client; r: Room }) {
  const t = useCopy(), p = usePalette()
  return (
    <Press compact label={t('prediction.disable')} onPress={() => c.prediction.stopAutomatic(r)}
      style={{ ...u.line, minHeight: 32, paddingHorizontal: 7, borderRadius: 16, gap: 3, backgroundColor: p.liveBg }}>
      <Text style={[u.small, { fontWeight: '600', color: p.text }]}>{t('prediction.badge')}</Text>
      <Icon icon="close" size={12} color={p.sub} />
    </Press>
  )
}

export function PredictionControl({ c, r, view, focus }: Props) {
  const t = useCopy(), p = usePalette()
  const { turn, version } = r
  const button = {
    ...u.line, minHeight: 32, paddingHorizontal: 10, borderRadius: 16, gap: 4, backgroundColor: p.infoBg,
  }
  const label = { ...u.small, fontWeight: '600' as const, color: p.info }
  const close = () => {
    if (view.state !== 'offer') c.prediction.dismiss(r, view)
  }
  if (view.state === 'offer' || view.state === 'confirm') return (
    <>
      <Press compact style={button} label={t('prediction.title')} onPress={() => {
        Keyboard.dismiss()
        c.prediction.open(r, turn, version)
      }}>
        <Icon icon="spark" size={14} color={p.info} />
        <Text style={label}>{t('prediction.offer')}</Text>
      </Press>
      {view.state === 'confirm' && <Options c={c} r={r} view={view} />}
    </>
  )
  return (
    <View style={{ ...u.line, gap: 5 }}>
      {view.state === 'loading' && <ActivityIndicator color={p.sub} size="small" />}
      {view.state === 'ready' && (
        <Press compact style={button} label={t('prediction.fillA11y', { text: view.text })} onPress={() => {
          if (c.prediction.fill(r, view)) focus()
        }}>
          <Text style={label}>{t('prediction.fill')}</Text>
        </Press>
      )}
      <Press compact style={u.ic} label={t('prediction.dismiss')} onPress={close}>
        <Icon icon="close" color={p.sub} size={14} />
      </Press>
    </View>
  )
}
