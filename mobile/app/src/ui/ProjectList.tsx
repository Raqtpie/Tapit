import { useEffect, useRef } from 'react'
import { Animated, Easing, LayoutAnimation, Pressable, Text, View } from 'react-native'
import type { Client, Group, Room } from '../data/client'
import { GENERAL, priority, projectRows } from '../data/projects'
import { clockLabel } from '../data/messageTime'
import { useCopy, uiLocale } from '../i18n'
import { Divider, Dot, Icon, Press, stateText, statusColor, titleOf, u, usePalette } from './design'

function ProjectArrow({ open }: { open: boolean }) {
  const p = usePalette()
  const angle = useRef(new Animated.Value(open ? 1 : 0)).current
  useEffect(() => {
    const motion = Animated.timing(angle, {
      toValue: open ? 1 : 0,
      duration: 220,
      easing: Easing.bezier(0.22, 1, 0.36, 1),
      useNativeDriver: true,
    })
    motion.start()
    return () => motion.stop()
  }, [open, angle])
  return (
    <Animated.View
      style={{
        transform: [
          { rotate: angle.interpolate({ inputRange: [0, 1], outputRange: ['0deg', '90deg'] }) },
        ],
      }}
    >
      <Icon icon="chevR" size={13} color={p.muted} />
    </Animated.View>
  )
}

function SessionRow({ c, room, close }: { c: Client; room: Room; close?: () => void }) {
  const t = useCopy()
  const p = usePalette()
  const drawer = !!close
  const current = c.active === room
  const pending = room.phase === 'pending'
  const unread = c.unread(room)
  const color = statusColor(room, c, p)
  const title = !room.id ? t('chat.newDraftTitle') : room.title || t('chat.untitled')
  const stamp =
    room.phase === 'completed' && !unread && room.loaded
      ? clockLabel(room.history.at(-1)?.sent_at_ms, uiLocale())
      : ''
  const detail = c.management.pendingDelete(room) ? t('session.deletePending') :
    room.uncertain || pending
      ? stateText(room, c)
      : !room.id
        ? t('time.justNow')
        : room.phase === 'running' || room.phase === 'waiting'
          ? t('status.running')
          : room.phase === 'cancelled'
            ? t('status.stopped')
            : stamp
  const selected = p.sidebarActive
  return (
    <Press
      compact
      onPress={() => {
        close?.()
        if (!current) c.open(room)
      }}
      onLongPress={c.management.canOpen(room) ? () => c.management.open(room) : undefined}
      label={title}
      selected={drawer ? current : undefined}
      style={{
        ...u.line,
        gap: 8,
        minHeight: drawer ? 33 : 35,
        paddingHorizontal: drawer ? 9 : 10,
        paddingVertical: drawer ? 7 : 8,
        borderRadius: 10,
        backgroundColor: drawer ? (current ? selected : 'transparent') : p.code,
      }}
    >
      <View
        style={{ ...u.line, ...u.fill, gap: drawer && room.project && room.project !== GENERAL ? 6 : 7 }}
      >
        <Dot color={color} dimmed={color === p.muted} />
        <Text
          numberOfLines={1}
          style={{
            ...u.fill,
            color: p.text,
            fontSize: drawer ? 13.5 : 13,
            lineHeight: 19,
            fontWeight: drawer ? (current ? '600' : '400') : unread || pending ? '600' : '500',
          }}
        >
          {title}
        </Text>
      </View>
      {!!detail && (
        <Text
          numberOfLines={1}
          style={{
            fontSize: 11.5,
            color: drawer && !pending && !unread ? p.muted : color,
            fontWeight: (drawer ? current : pending || unread) ? '600' : '400',
            fontVariant: ['tabular-nums'],
          }}
        >
          {detail}
        </Text>
      )}
    </Press>
  )
}

function CreateButton({
  variant,
  label,
  onPress,
}: {
  variant: 'drawer' | 'empty' | 'row'
  label: string
  onPress: () => void
}) {
  const p = usePalette()
  const t = useCopy()
  const drawer = variant === 'drawer'
  const pill = variant === 'empty'
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={label}
      onPress={onPress}
      hitSlop={drawer ? { top: 9, bottom: 9, left: 4, right: 8 } : pill ? 8 : 4}
      style={({ pressed }) =>
        drawer
          ? {
              ...u.center,
              width: 24,
              height: 24,
              borderRadius: 7,
              backgroundColor: pressed ? p.inset : 'transparent',
            }
          : {
              ...u.line,
              gap: pill ? 4 : 7,
              paddingHorizontal: 10,
              ...(pill
                ? { height: 28, borderRadius: 99, flexShrink: 0 }
                : { width: '100%', minHeight: 35, paddingVertical: 7, borderRadius: 10 }),
              borderWidth: 1,
              borderStyle: pill ? 'solid' : 'dashed',
              borderColor: pill ? p.border : p.borderStrong,
              backgroundColor: pressed ? (pill ? p.inset : p.code) : pill ? p.surface : 'transparent',
              transform: [{ scale: pressed ? (pill ? 0.96 : 0.99) : 1 }],
            }
      }
    >
      <Icon icon="plus" size={drawer ? 15 : 13} color={pill ? p.text : p.muted} />
      {!drawer && (
        <Text
          numberOfLines={1}
          style={{
            fontSize: pill ? 12 : 13,
            lineHeight: pill ? 17 : 19,
            fontWeight: pill ? '600' : '500',
            color: pill ? p.text : p.sub,
            flexShrink: 1,
          }}
        >
          {t('project.newSession')}
        </Text>
      )}
    </Pressable>
  )
}

export function ProjectList({
  c,
  g,
  close,
  activeOnly = false,
  generalOnly = false,
}: {
  c: Client
  g: Group
  close?: () => void
  activeOnly?: boolean
  generalOnly?: boolean
}) {
  const p = usePalette()
  const drawer = !!close
  const t = useCopy()
  const view = drawer ? 'drawer' : 'sessions'
  const projects = projectRows(c, g, activeOnly, drawer).filter(
    (item) => !drawer || (item.id === GENERAL) === generalOnly,
  )
  if (!projects.length) return null
  return (
    <View style={{ gap: drawer ? 8 : 0 }}>
      {projects.map(({ id, name, rooms }, i) => {
        const solo = id === GENERAL
        const plainHeader = drawer && solo
        const open = plainHeader || c.expanded(view, g.name, id)
        const active = drawer ? undefined : priority(c, rooms)
        const count = g.partial ? '—' : String(rooms.length)
        const empty = !rooms.length
        const target = c.projectById(g, id)
        const create =
          target && c.canCreate(g, target)
            ? () => {
                if (!c.canCreate(g, target)) return
                close?.()
                c.newRoom(g, target)
              }
            : undefined
        const label = t('project.newSessionA11y', { agent: titleOf(g.name), project: name })
        return (
          <View key={JSON.stringify([g.name, id])} style={{ gap: drawer ? 2 : 0 }}>
            {!drawer && i > 0 && <Divider />}
            <View
              style={[
                u.line,
                { gap: drawer ? 4 : 0 },
                plainHeader && { paddingLeft: 6, paddingRight: 2, paddingBottom: 3, minHeight: 27 },
              ]}
            >
              {plainHeader ? (
                <Text
                  numberOfLines={1}
                  style={[u.fill, { fontSize: 12, fontWeight: '500', color: p.muted }]}
                >
                  {name}
                </Text>
              ) : (
                <Press
                  compact={drawer}
                  expanded={open}
                  label={drawer ? name : [
                    titleOf(g.name), name, g.partial ? count : t('project.sessionCount', { count: rooms.length }),
                  ].join(' ')}
                  onPress={() => {
                    LayoutAnimation.configureNext(LayoutAnimation.Presets.easeInEaseOut)
                    c.toggleGroup(view, g.name, id)
                  }}
                  style={{
                    ...u.line,
                    ...u.fill,
                    justifyContent: 'space-between',
                    paddingVertical: drawer ? 4 : 12,
                    paddingHorizontal: drawer ? 6 : 14,
                    minHeight: drawer ? 27 : 44,
                    gap: 10,
                  }}
                >
                  <View style={{ ...u.line, ...u.fill, gap: drawer ? 8 : 10 }}>
                    <Icon
                      icon={solo ? 'chatCircle' : 'folder'}
                      color={drawer || solo || empty ? p.muted : p.sub}
                      size={16}
                    />
                    <Text
                      numberOfLines={1}
                      style={{
                        ...u.fill,
                        fontSize: drawer ? 13.5 : 14.5,
                        lineHeight: drawer ? 19 : 20,
                        fontWeight: '500',
                        color: drawer ? (empty ? p.muted : p.sub) : empty ? p.sub : p.text,
                      }}
                    >
                      {name}
                    </Text>
                  </View>
                  {!drawer && (
                    <View style={[u.line, { gap: 7 }]}>
                      {!!active && <Dot color={statusColor(active, c, p)} />}
                      <Text
                        style={{
                          color: p.muted,
                          opacity: empty && !g.partial ? 0.55 : 1,
                          fontSize: 13.5,
                          fontVariant: ['tabular-nums'],
                        }}
                      >
                        {count}
                      </Text>
                      <ProjectArrow open={open} />
                    </View>
                  )}
                </Press>
              )}
              {drawer && create && <CreateButton variant="drawer" label={label} onPress={create} />}
            </View>
            {open && (
              <View
                style={
                  drawer
                    ? { paddingLeft: solo ? 0 : 14, gap: solo ? 2 : 1 }
                    : { paddingTop: 4, paddingRight: 12, paddingBottom: 11, paddingLeft: 36, gap: 5 }
                }
              >
                {rooms.map((room) => (
                  <SessionRow key={room.key} c={c} room={room} close={close} />
                ))}
                {empty ? (
                  drawer ? (
                    <Text
                      style={{
                        fontSize: 12,
                        lineHeight: 17,
                        color: p.muted,
                        paddingHorizontal: 9,
                        paddingTop: 4,
                        paddingBottom: solo ? 6 : 4,
                      }}
                    >
                      {t('project.empty')}
                    </Text>
                  ) : (
                    <View
                      style={{
                        ...u.line,
                        flexWrap: 'wrap',
                        justifyContent: 'space-between',
                        backgroundColor: p.code,
                        paddingVertical: 8,
                        paddingLeft: 12,
                        paddingRight: 9,
                        borderRadius: 10,
                      }}
                    >
                      <Text style={{ fontSize: 12.5, lineHeight: 18, color: p.muted }}>
                        {t('project.empty')}
                      </Text>
                      {create && <CreateButton variant="empty" label={label} onPress={create} />}
                    </View>
                  )
                ) : !drawer && create ? (
                  <CreateButton variant="row" label={label} onPress={create} />
                ) : null}
              </View>
            )}
          </View>
        )
      })}
    </View>
  )
}
