import { useState } from 'react'
import { Alert, StyleSheet, Text, TextInput, View } from 'react-native'
import { useCopy } from '../i18n.ts'
import { errorText, pairingSuffix, type Client, type Desktop } from '../data/client'
import { confirmForget } from './confirmForget'
import { Action, AgentIcon, Card, Divider, Dot, Hint, Icon, Press, Sheet, titleOf, u, usePalette } from './design'

export function Devices({ c, onSelected }: { c: Client; onSelected: () => void }) {
  const t = useCopy()
  const p = usePalette()
  const [edit, select] = useState<Desktop>(),
    [label, setLabel] = useState('')
  const forget = (d: Desktop) => confirmForget(c, d)
  return (
    <>
      {c.desktops.map((d) => {
        if (d.locked) return (
          <Hint key={d.device} text={t('device.repair', {suffix: pairingSuffix(d.device)})}
            action={t('device.forget.confirm')} onPress={() => forget(d)} />
        )
        const active = c.current === d
        const online = active && c.online
        return (
          <Card
            key={d.device}
            style={{ borderWidth: 1, borderColor: active ? p.borderStrong : 'transparent' }}
          >
            <Press
              label={t('device.selectA11y', { name: d.name })}
              style={{ ...u.row, paddingVertical: 13, gap: 11 }}
              onPress={() => {
                if (active) {
                  setLabel(d.name)
                  select(d)
                } else {
                  void c.select(d)
                  onSelected()
                }
              }}
            >
              <Icon icon="laptop" size={20} color={online ? p.text : p.muted} />
              <View style={u.fill}>
                <Text numberOfLines={1} style={[u.h2, { fontSize: 15, color: p.text }]}>
                  {d.name}
                </Text>
                <Text style={[u.small, { color: online ? p.live : p.muted }]}>
                  {active
                    ? c.online
                      ? c.latency != null
                        ? t('device.onlineWithLatency', { latency: c.latency })
                        : t('device.online')
                      : c.status === 'offline'
                        ? t('device.offline')
                        : t('device.connecting')
                    : t('device.offline')}
                </Text>
              </View>
              {active ? (
                <View
                  style={[
                    u.line,
                    {
                      gap: 5,
                      borderRadius: 99,
                      paddingVertical: 4,
                      paddingHorizontal: 9,
                      backgroundColor: online ? p.liveBg : p.warnBg,
                    },
                  ]}
                >
                  <Dot color={online ? p.live : p.warn} size={6} />
                  <Text style={{ color: online ? p.live : p.caution, fontSize: 11.5, fontWeight: '600' }}>
                    {t('device.current')}
                  </Text>
                </View>
              ) : (
                <View
                  style={{
                    borderRadius: 99,
                    paddingVertical: 4,
                    paddingHorizontal: 10,
                    backgroundColor: p.inset,
                  }}
                >
                  <Text style={{ color: p.sub, fontSize: 12, fontWeight: '500' }}>{t('device.switch')}</Text>
                </View>
              )}
            </Press>
            <Divider />
            {active ? (
              <View style={{ paddingVertical: 4 }}>
                {c.groups.map((g) => (
                  <View
                    key={g.name}
                    style={{ ...u.line, paddingLeft: 43, paddingRight: 14, paddingVertical: 9 }}
                  >
                    <AgentIcon agent={g.name} size={15} />
                    <Text style={[u.fill, u.note, { color: c.online ? p.text : p.muted, fontWeight: '500' }]}>
                      {titleOf(g.name)}
                    </Text>
                    <Text style={[u.small, { color: c.online ? p.sub : p.muted }]}>
                      {!c.online
                        ? t('device.offline')
                        : g.partial
                          ? t('device.partial')
                          : t('device.connected')}
                    </Text>
                  </View>
                ))}
              </View>
            ) : (
              <View style={{ paddingLeft: 43, paddingRight: 14, paddingVertical: 10 }}>
                <Text style={[u.small, { color: p.muted }]}>{t('device.switchToSyncAgents')}</Text>
              </View>
            )}
          </Card>
        )
      })}
      {!!edit && (
        <Sheet title={t('device.detailsTitle')} close={() => select(undefined)}>
          <TextInput
            value={label}
            onChangeText={setLabel}
            maxLength={36}
            accessibilityLabel={t('device.computerNameA11y')}
            style={{
              minHeight: 44,
              borderRadius: 12,
              paddingHorizontal: 12,
              paddingVertical: 10,
              color: p.text,
              backgroundColor: p.code,
              borderWidth: StyleSheet.hairlineWidth,
              borderColor: p.border,
              fontSize: 15,
            }}
          />
          <View style={[u.line, { flexWrap: 'wrap' }]}>
            <Text style={[u.note, u.fill, { color: p.sub }]}>{t('device.pairingSuffixLabel')}</Text>
            <Text selectable style={[u.mono, { color: p.text }]}>
              {pairingSuffix(edit.device)}
            </Text>
          </View>
          <Text style={[u.note, { color: p.sub }]}>{t('device.fingerprintLabel')}</Text>
          <Text selectable style={[u.mono, { color: p.text }]}>
            {edit.pin.match(/.{1,8}/g)?.join(' ')}
          </Text>
          <Text style={[u.small, { color: p.muted }]}>{t('device.pairingHelp')}</Text>
          <Action
            text={t('device.saveName')}
            disabled={!label.trim()}
            onPress={() =>
              void c
                .rename(edit, label.trim())
                .then(() => select(undefined))
                .catch((e) => Alert.alert(t('common.actionIncomplete'), errorText(e)))
            }
          />
          <Action
            text={t('device.forget')}
            kind="danger"
            onPress={() => {
              select(undefined)
              forget(edit)
            }}
          />
        </Sheet>
      )}
    </>
  )
}
