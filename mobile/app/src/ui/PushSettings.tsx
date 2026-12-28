import React from 'react'
import { Image, Pressable, Text, View } from 'react-native'
import { useStore } from 'zustand'
import { useCopy } from '../i18n'
import type { Client } from '../data/client'
import { Card, Divider, Press, Toggle, u, usePalette } from './design'
import { pushBell } from './pushBell'

export function PushSettings({ c }: { c: Client }) {
  const p = usePalette(), t = useCopy()
  const host = useStore(c.store, s => s.workspace.host)
  const push = useStore(c.store, s => s.push)
  const locked = !host || push.busy || (push.state !== 'granted' && push.state !== 'prompt')
  const hint = push.state === 'unavailable' ? t('settings.push.unavailable')
    : push.state === 'unsupported' ? t('settings.push.unsupported')
    : push.state === 'offline' ? t('settings.push.offline')
    : push.failed ? t('settings.push.failed')
    : push.enabled ? t('settings.push.on') : t('settings.push.off')
  const rows = [
    ['enabled', t('settings.push.master'), hint],
    ['approval', t('settings.push.approval'), t('settings.push.approvalDesc')],
    ['done', t('settings.push.done'), t('settings.push.doneDesc')],
  ] as const
  return (
    <View style={{ gap: 7 }}>
      <Text style={{ color: p.muted, paddingHorizontal: 4, fontSize: 12, fontWeight: '600' }}>
        {t('settings.push.title')}
      </Text>
      <Card style={{ borderColor: p.border, borderWidth: 1 }}>
        {push.state === 'denied' && (
          <View style={{ ...u.row, paddingVertical: 11, backgroundColor: p.warnBg }}>
            <Text style={[u.fill, u.small, { color: p.caution }]}>{t('settings.push.denied')}</Text>
            <Press compact label={t('settings.push.allow')} onPress={() => c.push.openSettings()}
              style={{ paddingHorizontal: 10, paddingVertical: 4, borderRadius: 99, backgroundColor: p.surface }}>
              <Text style={{ fontSize: 12, fontWeight: '600', color: p.text }}>{t('settings.push.allow')}</Text>
            </Press>
          </View>
        )}
        {rows.map(([key, label, description]) => {
          const master = key === 'enabled'
          const disabled = locked || (!master && !push.enabled)
          const change = () => {
            if (host && !disabled) void c.push.change(host, key, !push[key])
          }
          return (
            <React.Fragment key={key}>
              {!master && <Divider />}
              <Pressable accessibilityRole="switch" accessibilityLabel={label} accessibilityHint={description}
                accessibilityState={{ checked: push[key], disabled }}
                disabled={disabled} onPress={change}
                style={({ pressed }) => [u.row, { paddingLeft: master ? 14 : 20, paddingVertical: 12 }, pressed && u.press]}>
                <View style={{ ...u.fill, paddingRight: 8, gap: 2 }}>
                  <View style={{ ...u.line, gap: 6 }}>
                    {master && <Image accessible={false} source={pushBell} style={{ width: 15, height: 15, tintColor: p.text }} />}
                    <Text style={[u.fill, { fontSize: master ? 14 : 13.5, fontWeight: master ? '600' : '500', color: p.text }]}>
                      {label}
                    </Text>
                  </View>
                  <Text style={{ fontSize: 11.5, lineHeight: 16, color: p.muted }}>{description}</Text>
                </View>
                <View pointerEvents="none" accessibilityElementsHidden importantForAccessibility="no-hide-descendants"
                  style={{ opacity: disabled ? 0.38 : 1 }}>
                  <Toggle label={label} value={push[key]} disabled={disabled} onChange={change} />
                </View>
              </Pressable>
            </React.Fragment>
          )
        })}
      </Card>
      <Text style={{ color: p.muted, fontSize: 11.5, paddingHorizontal: 4, lineHeight: 17 }}>
        {t('settings.push.privacy')}
      </Text>
    </View>
  )
}
