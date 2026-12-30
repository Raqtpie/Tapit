import { PushSettings } from './PushSettings'
import React, { useState } from 'react'
import { LayoutAnimation, ScrollView, Text, View, useColorScheme } from 'react-native'
import { useStore } from 'zustand'
import { localeMeta, useCopy } from '../i18n.ts'
import type { Client } from '../data/client'
import { appVersion } from '../data/core'
import { Card, Divider, Heading, Icon, Press, Toggle, u, usePalette } from './design'

export type Mode = 'system' | 'light' | 'dark'

export function Settings({ c, close }: { c: Client; close: () => void }) {
  const t = useCopy()
  const p = usePalette(),
    [lang, expand] = useState(false),
    system = useColorScheme()
  const { mode, language, haptics, midTurn, preferLAN = true } = useStore(c.store, (s) => s.preferences)
  const languages = [
    ['system', t('settings.language.system')],
    ['zh', localeMeta.zh.name],
    ['en', localeMeta.en.name],
  ] as const
  return (
    <View style={{ ...u.fill, backgroundColor: p.canvas }}>
      <Heading title={t('nav.settings')} back={close} />
      <ScrollView
        contentContainerStyle={{ paddingHorizontal: 16, paddingTop: 14, gap: 14, paddingBottom: 32 }}
      >
        <View style={{ gap: 7 }}>
          <Text style={[u.subhead, { color: p.muted }]}>{t('settings.appearance.title')}</Text>
          <Card style={{ padding: 12, gap: 8 }}>
            <View style={{ ...u.line, backgroundColor: p.inset, padding: 3, gap: 3, borderRadius: 11 }}>
              {(
                [
                  ['system', t('settings.appearance.system')],
                  ['light', t('settings.appearance.light')],
                  ['dark', t('settings.appearance.dark')],
                ] as const
              ).map(([key, text]) => (
                <Press
                  compact
                  hitSlop={4}
                  key={key}
                  onPress={() => c.change({ mode: key })}
                  selected={mode === key}
                  style={{
                    ...u.center,
                    ...u.fill,
                    height: 30,
                    borderRadius: 8.5,
                    backgroundColor: key === mode ? p.surface : 'transparent',
                  }}
                >
                  <Text
                    style={{
                      color: key === mode ? p.text : p.sub,
                      fontSize: 12.5,
                      fontWeight: key === mode ? '600' : '500',
                    }}
                  >
                    {text}
                  </Text>
                </Press>
              ))}
            </View>
            {mode === 'system' && (
              <Text style={[u.small, { color: p.muted }]}>
                {t('settings.appearance.followingSystem', {
                  mode:
                    system === 'dark' ? t('settings.appearance.dark') : t('settings.appearance.light'),
                })}
              </Text>
            )}
          </Card>
        </View>
        <Card>
          <Press
            style={u.row}
            onPress={() => {
              LayoutAnimation.configureNext(LayoutAnimation.Presets.easeInEaseOut)
              expand(!lang)
            }}
            label={t('settings.language.title')}
          >
            <Icon icon="globe" color={p.sub} size={16} />
            <Text style={[u.font, u.fill, { fontWeight: '500', color: p.text }]}>
              {t('settings.language.title')}
            </Text>
            <Text style={[u.note, { color: p.muted }]}>
              {languages.find((x) => x[0] === language)?.[1]}
            </Text>
            <Icon icon="chevR" size={13} rotate={lang ? 90 : 0} color={p.muted} />
          </Press>
          {lang && (
            <>
              <Divider />
              <View style={{ padding: 6, gap: 2 }}>
                {languages.map(([k, v]) => (
                  <Press
                    compact
                    key={k}
                    onPress={() => {
                      c.change({ language: k })
                      LayoutAnimation.configureNext(LayoutAnimation.Presets.easeInEaseOut)
                      expand(false)
                    }}
                    style={{
                      ...u.line,
                      minHeight: 38,
                      paddingHorizontal: 10,
                      borderRadius: 10,
                      backgroundColor: k === language ? p.code : 'transparent',
                    }}
                  >
                    <Text
                      style={[
                        u.note,
                        u.fill,
                        { color: p.text, fontWeight: k === language ? '600' : '400' },
                      ]}
                    >
                      {v}
                    </Text>
                    {language === k && <Icon icon="checkOpen" size={14} color={p.text} />}
                  </Press>
                ))}
              </View>
            </>
          )}
        </Card>
        <PushSettings c={c} />
        <View style={{ gap: 7 }}>
          <Text style={[u.subhead, { color: p.muted }]}>{t('settings.remote.title')}</Text>
          <Card>
            <View style={{ paddingHorizontal: 14, paddingVertical: 12, gap: 8 }}>
              <Text style={[u.font, { color: p.text, fontWeight: '500' }]}>{t('settings.remote.midTurn')}</Text>
              <View style={{ ...u.line, backgroundColor: p.inset, padding: 3, gap: 3, borderRadius: 11 }}>
                {(['queue', 'steer'] as const).map((option) => {
                  const selected = option === midTurn
                  const caption = option === 'queue' ? t('settings.remote.enqueue') : t('settings.remote.steer')
                  return <Press key={option} compact selected={selected} label={caption}
                    style={{ ...u.fill, ...u.center, minHeight: 34, borderRadius: 9, backgroundColor: selected ? p.surface : 'transparent' }}
                    onPress={() => { c.change({ midTurn: option }); c.haptic() }}>
                    <Text style={{ color: selected ? p.text : p.sub, fontWeight: selected ? '600' : '400', fontSize: 13 }}>{caption}</Text>
                  </Press>
                })}
              </View>
              <Text style={[u.small, { color: p.muted }]}>{midTurn === 'steer' ? t('settings.remote.steerHint') : t('settings.remote.queueHint')}</Text>
            </View>
            <Divider />
            {[
              { key: t('settings.remote.lanTitle'), text: t('settings.remote.lanDesc'), setting: 'preferLAN', checked: preferLAN },
              { key: t('settings.remote.hapticsTitle'), text: t('settings.remote.hapticsDesc'), setting: 'haptics', checked: haptics },
            ].map(({ key, text, setting, checked }, i) => (
              <React.Fragment key={key}>
                {!!i && <Divider />}
                <View style={{ ...u.row, paddingVertical: 12 }}>
                  <View style={{ ...u.fill, gap: 2 }}>
                    <Text style={[u.font, { color: p.text, fontWeight: '500' }]}>{key}</Text>
                    <Text style={[u.small, { color: p.muted }]}>{text}</Text>
                  </View>
                  <Toggle
                    label={key}
                    value={checked}
                    onChange={(value) => {
                      c.change({ [setting]: value })
                      c.haptic()
                    }}
                  />
                </View>
              </React.Fragment>
            ))}
          </Card>
        </View>
        <Text style={[u.small, { color: p.muted, textAlign: 'center', marginTop: 6 }]}>
          Tapit v{appVersion} · TLS 1.3 E2EE
        </Text>
      </ScrollView>
    </View>
  )
}
