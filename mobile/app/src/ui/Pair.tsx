import { confirmForget } from './confirmForget'
import { requestCameraPermission } from '../data/core'
import { useStore } from 'zustand'
import { Scanner } from './Scanner'
import { useCopy } from '../i18n.ts'
import { useSafeAreaInsets } from 'react-native-safe-area-context'
import { useEffect, useRef, useState } from 'react'
import {
  ActivityIndicator,
  Image,
  KeyboardAvoidingView,
  ScrollView,
  Text,
  TextInput,
  View,
} from 'react-native'
import { errorText, pairingSuffix, type Client } from '../data/client'
import { Action, AgentIcon, Card, Divider, Heading, Hint, Icon, titleOf, u, usePalette } from './design'

export function Pair({ c, exit, done }: { c: Client; exit: () => void; done: () => void }) {
  useStore(c.store, s => s.workspace)
  const t = useCopy()
  const p = usePalette()
  const [camera, setCamera] = useState(false)
  const handling = useRef(false)
  const mounted = useRef(true)
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
      void c.cancelPair().catch(() => {})
    }
  }, [c])
  const [name, setName] = useState('')
  const [info, setInfo] = useState<{ pin: string; relay: string }>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(c.current ? '' : c.issue)
  const inspect = async (ticket?: string) => {
    if (handling.current) return
    handling.current = true
    setBusy(true)
    setError('')
    try {
      const next = await c.scan(ticket)
      if (!mounted.current || c.desktops.some((d) => d.pin === next.pin)) {
        await c.cancelPair()
        if (mounted.current) setError(t('pair.alreadyPaired'))
      } else setInfo(next)
    } catch (e) {
      if (mounted.current) setError(errorText(e))
    } finally {
      handling.current = false
      if (mounted.current) setBusy(false)
    }
  }
  const openCamera = async () => {
    if (busy || camera || handling.current) return
    handling.current = true
    setBusy(true)
    setError('')
    try {
      const ok = await requestCameraPermission()
      if (!mounted.current) return
      if (ok) setCamera(true)
      else setError(t('error.cameraDenied'))
    } catch {
      if (mounted.current) setError(t('error.scanUnavailable'))
    } finally {
      handling.current = false
      if (mounted.current) setBusy(false)
    }
  }
  const submit = async () => {
    if (!info || busy) return
    setBusy(true)
    try {
      await c.pair(
        name.trim() || t('pair.defaultComputerName', { suffix: info.pin.slice(0, 5).toUpperCase() }),
      )
    } catch (e) {
      setInfo(undefined)
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }
  const reset = () => {
    if (busy) return
    void c.cancelPair().catch(() => {})
    if (info) {
      setInfo(undefined)
      setError('')
    } else exit()
  }
  const safe = useSafeAreaInsets()
  if (camera) return (
    <Scanner finish={({ ticket, error }) => {
      setCamera(false)
      if (ticket) void inspect(ticket)
      else {
        void c.cancelPair().catch(() => {})
        if (error !== 'cancelled') setError(t('error.scanUnavailable'))
      }
    }} />
  )
  if (c.justPaired && !busy)
    return (
      <View style={u.fill}>
        <Heading title={t('home.addDevice')} borderless closeRight={done} />
        <ScrollView
          contentContainerStyle={{
            flexGrow: 1,
            paddingHorizontal: 24,
            paddingBottom: 28,
            paddingTop: 36,
            gap: 16,
          }}
        >
          <View style={{ ...u.center, gap: 8 }}>
            <View
              style={{
                ...u.center,
                width: 82,
                height: 82,
                borderRadius: 41,
                backgroundColor: p.liveBg,
                marginBottom: 8,
              }}
            >
              <Icon icon="check" size={38} color={p.live} />
            </View>
            <Text style={{ color: p.text, fontSize: 25, fontWeight: '700', letterSpacing: -0.5 }}>
              {t('pair.success.title')}
            </Text>
            <Text style={[u.font, { color: p.sub }]}>
              {c.online
                ? t('pair.success.connectedTo', { name: c.current?.name ?? '' })
                : t('pair.success.pairedWith', { name: c.current?.name ?? '' })}
            </Text>
          </View>
          <Card style={{ padding: 17, gap: 12 }}>
            <View style={[u.line, { gap: 12 }]}>
              <View
                style={{
                  ...u.center,
                  width: 42,
                  height: 42,
                  borderRadius: 13,
                  backgroundColor: p.inset,
                }}
              >
                <Icon icon="laptop" size={22} color={p.text} />
              </View>
              <Text style={[u.h2, u.fill, { color: p.text }]}>{c.current?.name}</Text>
            </View>
            {c.groups.map((g) => (
              <View key={g.name} style={{ gap: 10 }}>
                <Divider />
                <View style={u.line}>
                  <AgentIcon agent={g.name} size={17} />
                  <Text style={[u.font, u.fill, { color: p.text }]}>{titleOf(g.name)}</Text>
                  <Text style={[u.small, { color: c.online ? p.live : p.muted }]}>
                    {c.online ? t('device.connected') : t('device.offline')}
                  </Text>
                </View>
              </View>
            ))}
          </Card>
          <View style={{ flexGrow: 1 }} />
          <Action text={t('chat.viewChats')} style={{ minHeight: 48, borderRadius: 15 }} onPress={done} />
        </ScrollView>
      </View>
    )
  return (
    <KeyboardAvoidingView style={u.fill} behavior="padding" keyboardVerticalOffset={safe.top}>
      {info ? (
        <Heading title={t('home.addDevice')} borderless back={reset} closeRight={exit} />
      ) : c.current ? (
        <Heading title={t('home.addDevice')} borderless closeRight={reset} />
      ) : (
        <Heading title="Tapit" borderless />
      )}
      <ScrollView
        keyboardShouldPersistTaps="handled"
        contentContainerStyle={{
          flexGrow: 1,
          gap: 16,
          paddingHorizontal: 24,
          paddingBottom: 28,
          paddingTop: 12,
        }}
      >
        <View style={{ ...u.center, marginTop: 12, marginBottom: 4 }}>
          {info ? (
            <View
              style={{ ...u.center, height: 84, width: 84, backgroundColor: p.inset, borderRadius: 24 }}
            >
              <Icon icon="laptop" size={40} color={p.text} />
            </View>
          ) : (
            <Image
              source={
                p.dark ? require('../../assets/pair-dark.png') : require('../../assets/pair-light.png')
              }
              style={{ width: 200, height: 136 }}
            />
          )}
        </View>
        <View style={{ ...u.center, gap: 6 }}>
          <Text style={{ fontSize: 25, fontWeight: '700', letterSpacing: -0.55, color: p.text }}>
            {info
              ? t('pair.title.confirm')
              : c.current
                ? t('pair.title.newComputer')
                : t('pair.title.firstComputer')}
          </Text>
          <Text style={[u.font, { textAlign: 'center', color: p.sub, maxWidth: 290 }]}>
            {info ? t('pair.subtitle.confirm') : t('pair.subtitle.intro')}
          </Text>
        </View>
        {info ? (
          <Card style={{ gap: 9, padding: 17 }}>
            <Text style={[u.note, { color: p.sub }]}>{t('pair.displayNameLabel')}</Text>
            <TextInput
              value={name}
              onChangeText={setName}
              placeholder={t('pair.defaultComputerName', { suffix: info.pin.slice(0, 5).toUpperCase() })}
              placeholderTextColor={p.muted}
              accessibilityLabel={t('device.computerNameA11y')}
              maxLength={36}
              style={{
                backgroundColor: p.code,
                color: p.text,
                fontSize: 15,
                minHeight: 44,
                borderRadius: 11,
                paddingHorizontal: 12,
                paddingVertical: 10,
              }}
            />
            <Text style={[u.note, { color: p.sub }]}>{t('pair.relayLabel')}</Text>
            <Text selectable style={[u.mono, { color: p.text }]}>
              {info.relay}
            </Text>
            <Text style={[u.note, { color: p.sub }]}>{t('device.fingerprintLabel')}</Text>
            <Text selectable style={[u.mono, { color: p.text }]}>
              {info.pin.match(/.{1,8}/g)?.join(' ')}
            </Text>
          </Card>
        ) : (
          <Card style={{ gap: 11, padding: 17, marginTop: 8 }}>
            <Text style={[u.font, { fontWeight: '600', color: p.text }]}>{t('pair.runInTerminal')}</Text>
            <Text
              selectable
              style={[u.mono, { backgroundColor: p.code, padding: 12, borderRadius: 11, color: p.text }]}
            >
              <Text style={{ color: p.muted }}>$ </Text>tapit pair
            </Text>
            <Text style={[u.note, { color: p.sub }]}>{t('pair.scanHint')}</Text>
          </Card>
        )}
        {c.desktops.filter(d => d.locked).map(d => (
          <Hint key={d.device} text={t('device.repair', { suffix: pairingSuffix(d.device) })}
            action={t('device.forget.confirm')} onPress={() => confirmForget(c, d)} />
        ))}
        {!!error && <Hint danger text={error} />}
        <View style={{ flexGrow: 1 }} />
        {busy ? (
          <View style={{ ...u.center, gap: 10, padding: 24 }}>
            <ActivityIndicator color={p.purple} />
            <Text style={[u.font, { color: p.sub }]}>
              {info ? t('pair.verifying') : t('pair.readingQr')}
            </Text>
          </View>
        ) : info ? (
          <View style={{ gap: 6 }}>
            <Action text={t('pair.title.confirm')} style={{ minHeight: 48, borderRadius: 15 }} onPress={submit} />
            <Action text={t('pair.scanAgain')} kind="bare" onPress={reset} />
          </View>
        ) : (
          <View style={{ gap: 6 }}>
            <Action
              text={t('pair.scanQr')}
              icon="scan"
              style={{ minHeight: 48, borderRadius: 15 }}
              onPress={() => void openCamera()}
            />
            <Action text={t('pair.readQrImage')} kind="bare" onPress={() => void inspect()} />
          </View>
        )}
      </ScrollView>
    </KeyboardAvoidingView>
  )
}
