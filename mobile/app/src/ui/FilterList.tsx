import React, { useEffect, useState } from 'react'
import { ScrollView, Text, View } from 'react-native'
import { useStore } from 'zustand'
import { t, useCopy } from '../i18n.ts'
import { isLiveApproval, type Client, type Room } from '../data/client'
import { ageLabel, expiryLabel, waitLabel } from '../data/messageTime'
import type { StopBatch, BatchSummary } from '../data/stopBatch'
import { latestAssistant } from './conversationPreview'
import { AgentIcon, Card, Connection, Divider, Dot, Hint, Icon, Press, statusColor, titleOf, u, usePalette } from './design'
import { cards, filtered, type Filter } from './sessionFilters'

function pendingWaitLabel(c: Client, r: Room, now: number) {
  if (r.pending && !isLiveApproval(r.pending, now)) return expiryLabel(r.pending.expires_at_ms, now)
  const since = c.questionSince(r)
  if (since && now >= since) return waitLabel(since, now)
  if (r.pending?.expires_at_ms) return expiryLabel(r.pending.expires_at_ms, now)
  // Reconnecting and refreshing are not the start of the host request.
  return t('approval.hostPending')
}

export function FilterList({ c, kind, back }: { c: Client; kind: Filter; back: () => void }) {
  useStore(c.store, (s) => s.workspace)
  const t = useCopy()
  const p = usePalette(),
    rows = filtered(c, kind)
  const [batch, setBatch] = useState<StopBatch>()
  const [stopPhase, setStopPhase] = useState<'checking' | 'submitting'>()
  const [report, setReport] = useState<BatchSummary>()
  const stopConfirm = batch?.current() ? batch : undefined
  const stoppable = kind === 'running' ? rows.filter(r => c.canStopFromList(r)) : []
  const reviewStops = async () => {
    if (stopPhase || stopConfirm || !stoppable.length) return
    setStopPhase('checking')
    setReport(undefined)
    try {
      const next = await c.prepareStops(stoppable)
      if (!next.current()) return
      if (next.count) setBatch(next)
      else setReport({submitted:0,skipped:next.unavailable,unknown:0})
    } finally { setStopPhase(undefined) }
  }
  const submitStops = async (confirmed: StopBatch) => {
    if (stopPhase || !confirmed.current()) return
    setStopPhase('submitting')
    setBatch(undefined)
    try {
      const result = await confirmed.confirm()
      if (confirmed.current()) {
        setReport(result)
        await c.refresh()
      }
    } finally { setStopPhase(undefined) }
  }
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (kind !== 'pending') return
    const timer = setInterval(() => setNow(Date.now()), 15000)
    return () => clearInterval(timer)
  }, [kind])
  const rowSnippet = (r: Room) => {
    if (kind === 'running') {
      const live = r.live.replace(/\s+/g, ' ').trim()
      if (live) return live
    }
    const lastAssistant = latestAssistant(r.history, 'text')
    return lastAssistant ? lastAssistant.text.replace(/\s+/g, ' ').trim() : ''
  }
  return (
    <View style={u.fill}>
      <View style={{ ...u.header, borderBottomColor: p.sep }}>
        <View style={{ width: 76, flexDirection: 'row', alignItems: 'center' }}>
          <Press compact hitSlop={8} style={u.ic} onPress={back} label={t('common.back')}>
            <Icon icon="chevR" rotate={180} color={p.sub} />
          </Press>
        </View>
        <View style={{ ...u.fill, ...u.center }}>
          <Text style={{ fontSize: 15.5, fontWeight: '600', color: p.text }}>
            {cards().find((x) => x[0] === kind)![1]} (
            {c.online ? rows.length : '—'})
          </Text>
          <Text style={[u.small, { color: p.muted }]}>{c.current?.name}</Text>
        </View>
        <View style={{ width: 76, flexDirection: 'row', alignItems: 'center', justifyContent: 'flex-end' }}>
          {kind === 'unread' && rows.length > 0 ? (
            <Press
              compact
              hitSlop={6}
              label={t('filter.markAllRead')}
              onPress={() => c.markRead()}
              style={{
                backgroundColor: p.infoBg,
                borderRadius: 99,
                paddingHorizontal: 10,
                paddingVertical: 5,
              }}
            >
              <Text style={{ fontSize: 12, fontWeight: '600', color: p.info }}>{t('filter.markAllRead')}</Text>
            </Press>
          ) : kind === 'running' && c.online && stoppable.length > 0 ? (
            <Press
              compact
              hitSlop={6}
              label={t('filter.stopAll')}
              disabled={!!stopPhase || !!stopConfirm}
              onPress={() => void reviewStops()}
              style={{
                backgroundColor: p.dangerBg,
                borderRadius: 99,
                paddingHorizontal: 10,
                paddingVertical: 5,
              }}
            >
              <Text style={{ fontSize: 12, fontWeight: '600', color: p.danger }}>{t('filter.stopAll')}</Text>
            </Press>
          ) : null}
        </View>
      </View>
      <ScrollView contentContainerStyle={{ gap: 12, paddingHorizontal: 16, paddingTop: 12, paddingBottom: 32 }}>
        <Connection client={c} />
        {stopPhase && !report && <Hint text={t(stopPhase === 'checking' ? 'filter.stopChecking' : 'filter.stopSubmitting')} />}
        {report && <Hint text={t('filter.stopped', {...report})} />}
        {stopConfirm && kind === 'running' && (
          <View
            style={{
              padding: 12,
              borderRadius: 15,
              backgroundColor: p.dangerBg,
              gap: 10,
            }}
          >
            <View style={{ gap: 2 }}>
              <Text style={{ fontSize: 13, fontWeight: '600', color: p.danger }}>
                {t('filter.stopAllTitle', { count: stopConfirm.count, device: c.current?.name ?? '' })}
              </Text>
              <Text style={{ fontSize: 11.5, color: p.sub }}>{t('filter.stopAllHint')}</Text>
            </View>
            <View style={{ ...u.line, justifyContent: 'flex-end', gap: 8 }}>
              <Press
                compact
                hitSlop={6}
                label={t('common.cancel')}
                onPress={() => setBatch(undefined)}
                style={{
                  backgroundColor: p.surface,
                  borderRadius: 99,
                  paddingHorizontal: 12,
                  paddingVertical: 6,
                }}
              >
                <Text style={{ fontSize: 12, fontWeight: '600', color: p.text }}>{t('common.cancel')}</Text>
              </Press>
              <Press
                compact
                hitSlop={6}
                label={t('filter.stopAll')}
                onPress={() => void submitStops(stopConfirm)}
                style={{
                  backgroundColor: p.danger,
                  borderRadius: 99,
                  paddingHorizontal: 12,
                  paddingVertical: 6,
                }}
              >
                <Text style={{ fontSize: 12, fontWeight: '600', color: '#FFFFFF' }}>{t('filter.stopAll')}</Text>
              </Press>
            </View>
          </View>
        )}
        <Card>
          {rows.map((r, i) => {
            const rightLabel =
              kind === 'pending'
                ? pendingWaitLabel(c, r, now)
                : kind === 'unread'
                  ? r.seen
                    ? ageLabel(r.seen)
                    : ''
                  : ''
            const snippet = kind === 'pending' ? '' : rowSnippet(r)
            return (
              <React.Fragment key={r.key}>
                {!!i && <Divider />}
                <Press
                  style={{ ...u.row, paddingVertical: 12, alignItems: 'flex-start' }}
                  onPress={() => c.open(r)}
                  onLongPress={c.management.available(r).length ? () => c.management.open(r) : undefined}
                >
                  <View style={{ paddingTop: 7 }}>
                    <Dot color={statusColor(r, c, p)} />
                  </View>
                  <View style={{ ...u.fill, gap: 4 }}>
                    <Text numberOfLines={1} style={{ fontWeight: '600', fontSize: 14.5, color: p.text }}>
                      {r.title || t('chat.untitled')}
                    </Text>
                    <View style={{ ...u.line, gap: 5 }}>
                      <AgentIcon agent={r.agent} size={13} />
                      <Text numberOfLines={1} style={[u.small, u.fill, { color: p.muted }]}>
                        {titleOf(r.agent)} · {c.projectName(r)}
                      </Text>
                    </View>
                    {!!snippet && (
                      <Text numberOfLines={1} style={{ fontSize: 12, color: p.sub }}>
                        {snippet}
                      </Text>
                    )}
                  </View>
                  {!!rightLabel && (
                    <Text
                      style={{
                        fontSize: 12,
                        color: kind === 'pending' ? p.warn : p.info,
                        paddingTop: 2,
                        fontWeight: '600',
                        fontVariant: ['tabular-nums'],
                      }}
                    >
                      {rightLabel}
                    </Text>
                  )}
                  <View style={{ paddingTop: 4 }}>
                    <Icon icon="chevR" color={p.muted} size={13} />
                  </View>
                </Press>
              </React.Fragment>
            )
          })}
          {!rows.length && (
            <Text style={[u.font, { textAlign: 'center', padding: 25, color: p.muted }]}>
              {t('filter.empty')}
            </Text>
          )}
        </Card>
      </ScrollView>
    </View>
  )
}
