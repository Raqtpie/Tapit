import React, { useRef } from 'react'
import { Animated, Easing, Image, Text, View, useWindowDimensions } from 'react-native'
import { useCopy } from '../i18n.ts'
import type { Client } from '../data/client'
import { ageLabel } from '../data/messageTime'
import { AgentIcon, Card, Divider, Dot, Icon, Press, stateText, statusColor, titleOf, u, usePalette } from './design'
import { cards, filtered, type Filter } from './sessionFilters'

function RecentSessions({ c }: { c: Client }) {
  const t = useCopy()
  const p = usePalette()
  const recent = c.recent
  if (!recent.length) return null
  const latest = recent.map((r) => ageLabel(r.seen!))
  const labelWidth = Math.max(39, ...latest.map((t) => t.length * 7 + 13))
  return (
    <View style={{ gap: 8 }}>
      <Text
        style={{
          fontSize: 13,
          fontWeight: '600',
          marginHorizontal: 4,
          color: p.sub,
        }}
      >
        {t('home.recent')}
      </Text>
      <Card>
        {recent.map((r, i) => {
          const color = statusColor(r, c, p)
          return (
            <React.Fragment key={r.key}>
              {i > 0 && <Divider />}
              <Press
                onPress={() => c.open(r)}
                onLongPress={c.management.available(r).length ? () => c.management.open(r) : undefined}
                label={[titleOf(r.agent), r.title, stateText(r, c),
                  ageLabel(r.seen!, Date.now(), undefined, true)].join(' ')}
                style={{ ...u.row, minHeight: 57, paddingVertical: 9, paddingHorizontal: 13, gap: 10 }}
              >
                <AgentIcon agent={r.agent} size={20} />
                <View style={{ ...u.fill, gap: 2 }}>
                  <Text
                    numberOfLines={1}
                    style={{ fontSize: 14, fontWeight: '500', lineHeight: 20, color: p.text }}
                  >
                    {r.title || t('chat.untitled')}
                  </Text>
                  <Text numberOfLines={1} style={{ fontSize: 11.8, lineHeight: 15, color: p.muted }}>
                    {c.projectName(r)}
                  </Text>
                </View>
                <View style={[u.line, { gap: 6, justifyContent: 'space-between', minWidth: labelWidth }]}>
                  <Dot color={color} size={6} dimmed={color === p.muted} />
                  <Text style={{ fontSize: 12, color: p.muted, fontVariant: ['tabular-nums'] }}>
                    {latest[i]}
                  </Text>
                </View>
              </Press>
            </React.Fragment>
          )
        })}
      </Card>
    </View>
  )
}

function Logo() {
  const p = usePalette(),
    small = useWindowDimensions().height < 750,
    scale = useRef(new Animated.Value(1)).current,
    ring = useRef(new Animated.Value(0)).current
  const size = small ? 84 : 108
  const tap = () => {
    ring.setValue(0)
    Animated.parallel([
      Animated.sequence([
        Animated.timing(scale, { toValue: 0.94, duration: 90, useNativeDriver: true }),
        Animated.spring(scale, { toValue: 1, friction: 6, tension: 200, useNativeDriver: true }),
      ]),
      Animated.timing(ring, {
        toValue: 1,
        duration: 520,
        easing: Easing.out(Easing.cubic),
        useNativeDriver: true,
      }),
    ]).start()
  }
  return (
    <Press compact onPress={tap} label="Tapit" style={{ alignSelf: 'center' }}>
      <Animated.View style={{ ...u.center, gap: 9, transform: [{ scale }] }}>
        <View style={{ width: size, height: size, alignItems: 'center', justifyContent: 'center' }}>
          <Animated.View
            pointerEvents="none"
            style={{
              position: 'absolute',
              right: size * 0.08,
              top: size * 0.14,
              width: size * 0.24,
              height: size * 0.24,
              borderRadius: size * 0.12,
              borderWidth: 2,
              borderColor: p.purple,
              opacity: ring.interpolate({ inputRange: [0, 0.2, 1], outputRange: [0, 0.65, 0] }),
              transform: [{ scale: ring.interpolate({ inputRange: [0, 1], outputRange: [1, 2.05] }) }],
            }}
          />
          <Image
            style={{ height: size, width: size }}
            source={p.dark ? require('../../assets/mark-dark.png') : require('../../assets/mark-light.png')}
          />
        </View>
        <Image
          style={{ height: 33, width: 84 }}
          source={p.dark ? require('../../assets/name-dark.png') : require('../../assets/name-light.png')}
        />
      </Animated.View>
    </Press>
  )
}

export function Overview({ c, filter }: { c: Client; filter: (f: Filter) => void }) {
  const p = usePalette(),
    compact = useWindowDimensions().height < 740
  return (
    <View style={{ flexGrow: 1, justifyContent: 'center', gap: compact ? 18 : 26, paddingTop: 18 }}>
      <Logo />
      <View style={u.line}>
        {cards().map(([key, label, tone, icon]) => {
          const count = filtered(c, key).length
          const display = c.online ? count : '—'
          return (
            <Press
              compact
              key={key}
              label={label + ' ' + display}
              onPress={() => filter(key)}
              style={{
                ...u.fill,
                borderRadius: 16,
                gap: 7,
                paddingHorizontal: 11,
                paddingTop: 11,
                paddingBottom: 10,
                backgroundColor: p.surface,
              }}
            >
              <View style={{ ...u.line, justifyContent: 'space-between', gap: 2 }}>
                <View
                  style={{
                    ...u.center,
                    width: 26,
                    height: 26,
                    borderRadius: 13,
                    backgroundColor: p[(tone + 'Bg') as 'warnBg'],
                  }}
                >
                  <Icon icon={icon} color={p[tone]} size={14} />
                </View>
                <Text
                  adjustsFontSizeToFit
                  numberOfLines={1}
                  style={{
                    flexShrink: 1,
                    color: p.text,
                    fontSize: 22,
                    lineHeight: 24,
                    fontWeight: '700',
                    fontVariant: ['tabular-nums'],
                  }}
                >
                  {display}
                </Text>
              </View>
              <Text style={{ color: p.sub, fontSize: 12.5, fontWeight: '600' }}>{label}</Text>
            </Press>
          )
        })}
      </View>
      <RecentSessions c={c} />
    </View>
  )
}
