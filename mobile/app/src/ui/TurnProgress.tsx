import { useState } from 'react'
import { Pressable, StyleSheet, Text, View } from 'react-native'
import type { Client, Entry, Room, TurnProgress } from '../data/client'
import { useCopy } from '../i18n'
import { Icon, u, usePalette } from './design'

export function Plan({
  items,
  inspect,
}: {
  items: NonNullable<TurnProgress['plan']>
  inspect?: () => void
}) {
  const [open, setOpen] = useState(false)
  const p = usePalette(),
    t = useCopy()
  const done = items.filter((x) => x.state === 'completed').length
  return (
    <View style={s.plan}>
      <Pressable
        accessibilityRole="button"
        accessibilityState={{ expanded: open }}
        style={[u.line, s.header]}
        onPress={() => {
          if (!open) inspect?.()
          setOpen(!open)
        }}
      >
        <Text style={{ color: p.sub, fontSize: 13 }}>
          {t('chat.message.plan')} · {done}/{items.length}
        </Text>
        <Icon icon={open ? 'chevD' : 'chevR'} color={p.muted} size={13} />
      </Pressable>
      {open &&
        items.map((item, i) => (
          <View key={i} style={[u.line, s.item]}>
            {item.state === 'pending' ? (
              <View
                style={{
                  height: 12,
                  width: 12,
                  borderRadius: 6,
                  marginHorizontal: 1.5,
                  borderColor: p.muted,
                  borderWidth: 1,
                }}
              />
            ) : (
              <Icon
                icon={item.state === 'completed' ? 'check' : 'clock'}
                size={15}
                color={item.state === 'completed' ? p.live : p.info}
              />
            )}
            <Text style={[s.body, u.fill, { color: p.sub }]}>{item.text}</Text>
          </View>
        ))}
    </View>
  )
}

export function WrapUp({
  entry,
  room,
  client,
  latest,
}: {
  entry: Entry
  room: Room
  client: Client
  latest: boolean
}) {
  const p = usePalette()
  const { recap, ask, replies, reply_to } = entry.progress ?? {}
  const show =
    latest &&
    room.agent === 'cc' &&
    !!reply_to &&
    !!replies?.length &&
    room.phase === 'completed' &&
    !room.outgoing &&
    !room.pending &&
    !room.question
  const caption = !entry.progress?.tasks?.length && recap && !entry.text.includes(recap) ? recap : undefined
  const prompt = ask && !entry.text.includes(ask) ? ask : undefined
  if (!caption && !prompt && !show) return null
  const disabled = !client.online || !!room.historyRequest || !client.canPost(room)
  return (
    <View style={[s.card, { backgroundColor: p.surface, borderColor: p.border }]}>
      {!!caption && (
        <Text selectable style={[s.body, { color: p.sub }]}>
          {caption}
        </Text>
      )}
      {!!prompt && (
        <Text selectable style={[s.ask, { color: p.text }]}>
          {prompt}
        </Text>
      )}
      {show && (
        <View style={s.choices}>
          {replies!.map((label) => (
            <Pressable
              key={label}
              accessibilityRole="button"
              disabled={disabled}
              onPress={() => void client.replyToSuggestion(room, entry, label)}
              style={({ pressed }) => [
                s.choice,
                { backgroundColor: pressed ? p.inset : p.infoBg, opacity: disabled ? 0.45 : 1 },
              ]}
            >
              <Text style={[s.body, { fontWeight: '600', color: p.info }]}>{label}</Text>
            </Pressable>
          ))}
        </View>
      )}
    </View>
  )
}

const s = StyleSheet.create({
  plan: { alignSelf: 'stretch' },
  header: { minHeight: 34 },
  item: { paddingVertical: 4, paddingLeft: 5 },
  card: {
    alignSelf: 'stretch',
    marginTop: 7,
    borderRadius: 16,
    borderWidth: StyleSheet.hairlineWidth,
    padding: 14,
    gap: 9,
  },
  ask: { fontWeight: '600', fontSize: 15, lineHeight: 22 },
  body: { fontSize: 14, lineHeight: 21 },
  choices: { flexDirection: 'row', flexWrap: 'wrap', gap: 8 },
  choice: { borderRadius: 18, paddingHorizontal: 14, paddingVertical: 9, maxWidth: '100%' },
})
