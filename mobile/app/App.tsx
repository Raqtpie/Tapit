import { i18n } from './src/i18n'
import React, { useEffect, useRef, useState } from 'react'
import { I18nextProvider } from 'react-i18next'
import { useStore } from 'zustand'
import { getLocales, useLocales } from 'expo-localization'
import { StatusBar } from 'expo-status-bar'
import { NavigationBar } from 'expo-navigation-bar'
import {
  ActivityIndicator,
  Animated,
  AppState,
  BackHandler,
  Easing,
  Platform,
  useColorScheme,
  View,
} from 'react-native'
import { SafeAreaProvider, SafeAreaView } from 'react-native-safe-area-context'
import { Client } from './src/data/client'
import { resetTimeFormats } from './src/data/messageTime'
import { transport, watchNetwork } from './src/data/core'
import { Chat } from './src/ui/Chat'
import { SessionActions } from './src/ui/SessionActions'
import { Dashboard, FilterList, Settings, type Filter, type Tab } from './src/ui/Home'
import { Pair } from './src/ui/Pair'
import { Theme, dark, light, u } from './src/ui/design'

function Push({ children }: { children: React.ReactNode }) {
  const position = useRef(new Animated.Value(1)).current
  useEffect(() => {
    const slide = Animated.timing(position, {
      toValue: 0,
      duration: 290,
      easing: Easing.bezier(0.22, 1, 0.36, 1),
      useNativeDriver: true,
    })
    slide.start()
    return () => slide.stop()
  }, [position])
  return (
    <Animated.View
      style={{
        flex: 1,
        transform: [{ translateX: position.interpolate({ inputRange: [0, 1], outputRange: [0, 310] }) }],
      }}
    >
      {children}
    </Animated.View>
  )
}
export function App() {
  const [client] = useState(() => new Client(transport))
  return (
    <I18nextProvider i18n={i18n}>
      <SafeAreaProvider>
        <Mobile c={client} />
      </SafeAreaProvider>
    </I18nextProvider>
  )
}

function Mobile({ c }: { c: Client }) {
  const { active, roomKey, status, paired, mode, pushVisit } = useStore(c.store, (s) => s.route)
  const { finishPairing } = useStore(c.store, (s) => s.actions)
  const systemLocale = useLocales()[0].languageTag
  const [tab, setTab] = useState<Tab>('home')
  const [settings, setSettings] = useState(false),
    [add, setAdd] = useState(false)
  const [filter, setFilter] = useState<Filter>()
  const system = useColorScheme()
  const p = mode === 'dark' || (mode === 'system' && system === 'dark') ? dark : light
  useEffect(() => {
    if (Platform.OS !== 'android') return
    const apply = () => NavigationBar.setStyle(p.dark ? 'light' : 'dark')
    apply()
    const sub = AppState.addEventListener('change', (s) => { if (s === 'active') apply() })
    return () => sub.remove()
  }, [p.dark])
  useEffect(() => c.setSystemLocale(systemLocale), [c, systemLocale])
  useEffect(() => {
    void c.start()
    const network = watchNetwork(() => c.networkChanged())
    const listener = AppState.addEventListener('change', (s) => {
      if (s === 'active') {
        resetTimeFormats()
        c.setSystemLocale(getLocales()[0].languageTag)
      }
      c.setForeground(s === 'active')
    })
    return () => {
      listener.remove()
      network.remove()
      c.dispose()
    }
  }, [c])
  useEffect(() => {
    const sub = BackHandler.addEventListener('hardwareBackPress', () => {
      if (settings) setSettings(false)
      else if (add || c.justPaired) {
        finishPairing()
        setAdd(false)
        void c.cancelPair().catch(() => {})
      } else if (c.active) c.back()
      else if (filter) setFilter(undefined)
      else if (tab !== 'home') setTab('home')
      else return false
      return true
    })
    return () => sub.remove()
  }, [settings, add, c, filter, tab, finishPairing])
  useEffect(() => {
    if (status === 'unpaired') setAdd(true)
  }, [status])
  useEffect(() => {
    if (!pushVisit) return
    setSettings(false)
    setAdd(false)
    setFilter(undefined)
    setTab('home')
  }, [pushVisit])
  const covered = !!active || !!filter
  const pairing = status === 'unpaired' || add || paired
  return (
    <Theme.Provider value={p}>
      <StatusBar style={p.dark ? 'light' : 'dark'} />
      <SafeAreaView style={[u.fill, { backgroundColor: p.canvas }]}>
        <View style={[u.fill, { alignSelf: 'center', width: '100%', maxWidth: 720 }]}>
          {status === 'boot' ? (
            <View style={[u.fill, u.center]}>
              <ActivityIndicator color={p.purple} />
            </View>
          ) : pairing ? (
            <Pair
              c={c}
              exit={() => setAdd(false)}
              done={() => {
                finishPairing()
                setTab('sessions')
                setAdd(false)
              }}
            />
          ) : (
            <>
              {/* Keep the underlying scroll tree mounted. With display:none Fabric can
                  detach its parents while connection changes still update the rows. */}
              <View
                collapsable={false}
                style={covered ? { position: 'absolute', inset: 0, opacity: 0 } : u.fill}
                pointerEvents={covered ? 'none' : 'auto'}
                accessibilityElementsHidden={covered}
                importantForAccessibility={covered ? 'no-hide-descendants' : 'auto'}
              >
                <Dashboard
                  c={c}
                  covered={covered || settings}
                  tab={tab}
                  setTab={setTab}
                  settings={() => setSettings(true)}
                  pair={() => setAdd(true)}
                  filter={setFilter}
                />
              </View>
              {!!filter && !active && (
                <Push>
                  <FilterList c={c} kind={filter} back={() => setFilter(undefined)} />
                </Push>
              )}
              {active && (
                <Push>
                  <Chat
                    key={JSON.stringify([roomKey, pushVisit])}
                    r={active}
                    c={c}
                    jumpTo={(target) => {
                      c.backToList()
                      setFilter(target === 'pending' ? 'pending' : undefined)
                      setTab(target === 'devices' ? 'devices' : 'home')
                      setSettings(target === 'settings')
                    }}
                  />
                </Push>
              )}
            </>
          )}
          {!pairing && <SessionActions c={c} />}
          {settings && (
            <View style={{ position: 'absolute', inset: 0, backgroundColor: p.canvas }}>
              <Push>
                <Settings c={c} close={() => setSettings(false)} />
              </Push>
            </View>
          )}
        </View>
      </SafeAreaView>
    </Theme.Provider>
  )
}
