import { useEffect, useRef, useState } from 'react'
import { Text, View } from 'react-native'
import { useCopy } from '../i18n'
import { details, type Approval, type ApprovalChoice } from '../data/approval'
import {
  approvalState, operationTitle, scopeOffers, type ApprovalProps, type Offer, type ScopeChoice,
} from './approvalPresentation'
import { expiryLabel } from '../data/messageTime'
import { Syntax } from './CodeSpans'
import { fileLanguage } from '../data/syntax'
import { Float } from './Controls'
import { Action, Hint, Icon, titleOf, u, usePalette } from './design'

type Review = { request: Approval; choice: ScopeChoice; levels: number }

function Preview({ label, value }: { label: string; value: string }) {
  const p = usePalette()
  return (
    <View style={{ gap: 5 }}>
      <Text style={[u.small, { color: p.sub }]}>{label}</Text>
      <Text selectable style={[u.mono, {
        color: p.text, backgroundColor: p.code, borderRadius: 10, padding: 10, fontSize: 12, lineHeight: 18,
      }]}>{value}</Text>
    </View>
  )
}

function Proposal({ offer, confirming = false }: { offer: Offer; confirming?: boolean }) {
  const p = usePalette()
  const t = useCopy()
  return (
    <>
      {!!offer.target && (confirming || offer.choice === 'directory_session') && (
        <Text selectable style={[u.note, { color: p.sub }]}>{offer.target}</Text>
      )}
      {confirming && !!offer.command && <Preview label={t('approval.previewCommand')} value={offer.command} />}
      {!!offer.rule && !!offer.ruleLabel && <Preview label={offer.ruleLabel} value={offer.rule} />}
    </>
  )
}

export function ApprovalCard({ c, r, q }: ApprovalProps) {
  const t = useCopy()
  const p = usePalette(),
    info = details(q)
  const [now, setNow] = useState(Date.now())
  useEffect(() => {
    if (q.host_managed) return
    const id = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(id)
  }, [q.host_managed])
  const remainingLabel = q.host_managed ? t('approval.hostPending') : expiryLabel(q.expires_at_ms, now)
  const dangerPattern = /(--force|\brm\s+-[a-z]*r[a-z]*|\breset\s+--hard)/g
  const isDanger =
    (info?.operation === 'command' || info?.operation === 'command_file_write') && /(--force|\brm\s+-[a-z]*r[a-z]*|\breset\s+--hard)/.test(info.content)
  const title = operationTitle(info, t)
  const directory = info?.operation === 'directory_read' || info?.operation === 'directory_write'
  const fileContent = info?.operation === 'create' || info?.operation === 'overwrite' || info?.operation === 'replace'
  const outside = info?.outsideSandbox
    ? t(r.agent === 'codex' ? 'approval.mayRunOutside' : 'approval.runOutside') : undefined
  const context = [c.current?.name, titleOf(r.agent), c.projectName(r)].filter(Boolean).join(' · ')
  const state = approvalState({ c, r, q }, info, now)
  const offers = state === 'enabled' && info ? scopeOffers({ c, r, q }, info, t) : []
  const [review, setReview] = useState<Review>()
  const liveReview = useRef<Review | undefined>(undefined)
  const original = review?.request === q ? offers.find(x => x.choice === review.choice) : undefined
  const levels = review?.levels ?? 0
  const folder = original?.choice === 'directory_session' ? c.directoryAt(r, q, levels) : undefined
  const selected = !levels ? original : original && folder ? { ...original, target: folder } : undefined
  const canExpand = !!folder && !!c.directoryAt(r, q, levels + 1)
  const selectLevel = (value: number) => {
    if (!review || liveReview.current !== review || !c.directoryAt(r, q, value)) return
    const next = { ...review, levels: value }
    liveReview.current = next
    setReview(next)
  }
  // A cancelled dialog and a reopened one can refer to the same host request.
  // Invalidate the old buttons synchronously, before React commits the change.
  const dismiss = () => {
    if (liveReview.current !== review) return
    liveReview.current = undefined
    setReview(undefined)
  }
  useEffect(() => () => { liveReview.current = undefined }, [])
  useEffect(() => {
    if (review && !selected) dismiss()
  }, [review, selected])
  const preview = (choice: ScopeChoice) => {
    if (liveReview.current || !c.canDecide(r, q, choice)) return
    const next = { request: q, choice, levels: 0 }
    liveReview.current = next
    setReview(next)
  }
  const decide = (choice: ApprovalChoice) => {
    if (liveReview.current !== review) return
    dismiss()
    if (c.canDecide(r, q, choice)) void c.decide(r, q, choice, levels)
  }
  const renderCommandText = (raw: string) => {
    if (fileContent && info) return <Syntax text={raw} language={fileLanguage(info.path)} />
    if (!isDanger) return info?.operation === 'command' || info?.operation === 'command_file_write'
      ? <Syntax text={raw} language="bash" /> : raw
    const parts = raw.split(dangerPattern)
    return parts.map((part, idx) =>
      idx % 2 === 1 ? (
        <Text key={idx} style={{ color: p.danger, fontWeight: '700' }}>
          {part}
        </Text>
      ) : (
        part
      ),
    )
  }
  return (
    <View
      style={{
        marginVertical: 10,
        gap: 10,
        borderRadius: 18,
        backgroundColor: p.surface,
        padding: 14,
        borderWidth: 1,
        borderColor: p.border,
      }}
    >
      <View style={[u.line, { gap: 6 }]}>
        <Icon icon="laptop" size={13} color={p.sub} />
        <Text style={[u.small, u.fill, { color: p.sub }]}>
          {context}
        </Text>
      </View>
      <View style={[u.line, { gap: 7 }]}>
        <Icon icon="shield" size={16} color={isDanger ? p.danger : p.warn} />
        <Text style={{ fontSize: 14, fontWeight: '600', flex: 1, color: p.text }}>{title}</Text>
        <Text style={{ fontSize: 11.5, fontWeight: '500', color: p.warn, fontVariant: ['tabular-nums'] }}>
          {remainingLabel}
        </Text>
      </View>
      {info?.changes?.map(change => (
        <View key={change.path} style={{ gap: 6 }}>
          <Text selectable style={[u.small, { color: p.sub }]}>
            {change.kind === 'add' ? t('approval.op.create') : t('approval.op.replace')} · {change.path}
          </Text>
          <Text selectable style={[u.mono, { color: p.text, padding: 10, borderRadius: 10, fontSize: 12, lineHeight: 18, backgroundColor: p.code }]}>
            {change.diff ? <Syntax text={change.diff} language={change.kind === 'add' ? fileLanguage(change.path) : 'diff'} /> : t('approval.emptyFile')}
          </Text>
        </View>
      ))}
      {info && !info.changes && (
        <>
          <Text selectable style={[u.small, { color: p.sub }]}>
            {info.path}
          </Text>
          {info.operation === 'web_fetch' && <Text style={[u.note, { color: p.sub }]}>{t('approval.webFetchHost')}</Text>}
          {(fileContent || !!info.content) && <Text
            selectable
            style={[
              u.mono,
              {
                fontSize: 12,
                lineHeight: 18,
                paddingVertical: 8,
                paddingHorizontal: 11,
                color: p.text,
                borderRadius: 10,
                backgroundColor: p.code,
              },
            ]}
          >
            {info.content ? renderCommandText(info.content) : t('approval.emptyFile')}
          </Text>}
        </>
      )}
      {!!outside && <Text style={[u.note, { color: p.caution }]}>{outside}</Text>}
      {state === 'expired' ? (
        <Hint
          text={t('approval.expiredHint')}
          action={t('common.sync')}
          onPress={() => void c.resync(r)}
        />
      ) : !info || state === 'desktop' ? (
        <Text style={[u.note, { color: p.sub }]}>{t('approval.desktopOnly')}</Text>
      ) : state === 'duplicate' ? (
        <Text style={[u.note, { color: p.sub }]}>{t('approval.duplicateBlocked')}</Text>
      ) : state === 'busy' ? null : (
        <View style={{ ...u.line, gap: 8 }}>
          <Action
            text={info.negative === 'cancel' ? t('approval.cancel') : t('approval.decline')}
            style={{ flex: 1, minHeight: 38, borderRadius: 11 }}
            kind="soft"
            onPress={() => decide('deny')}
          />
          <Action
            text={directory ? t('approval.allowTurn') : t('approval.allowOnce')}
            kind={isDanger ? 'dangerSolid' : 'main'}
            style={{ flex: 1.5, minHeight: 38, borderRadius: 11 }}
            onPress={() => decide('once')}
          />
        </View>
      )}
      {offers.map(offer => (
        <View key={offer.choice} style={{ gap: 7 }}>
          <Proposal offer={offer} />
          <Action text={offer.label} kind="soft" onPress={() => preview(offer.choice)} />
        </View>
      ))}
      {selected && (
        <Float bottom={0} dialog close={dismiss}>
          <Text accessibilityRole="header" style={[u.h2, { color: p.text }]}>
            {t(selected.choice === 'persistent' ? 'approval.confirmPersistentTitle' : 'approval.confirmSessionTitle')}
          </Text>
          <Text style={[u.small, { color: p.sub }]}>{context}</Text>
          <Text style={[u.note, { color: p.text }]}>{selected.hint}</Text>
          <Proposal offer={selected} confirming />
          {!!levels && <Text style={[u.note, { color: p.caution }]}>{t('approval.includedSiblings')}</Text>}
          {(canExpand || !!levels) && (
            <View style={[u.line, { gap: 8 }]}>
              {!!levels && <Action style={{ flex: 1 }} text={t('approval.backFolder')} kind="soft" onPress={() => selectLevel(levels - 1)} />}
              {canExpand && <Action style={{ flex: 1 }} text={t('approval.parentFolder')} kind="soft" onPress={() => selectLevel(levels + 1)} />}
            </View>
          )}
          {!!outside && <Text style={[u.note, { color: p.caution }]}>{outside}</Text>}
          <Action text={t('common.cancel')} kind="soft" onPress={dismiss} />
          <Action text={selected.label} kind="danger" onPress={() => decide(selected.choice)} />
        </Float>
      )}
    </View>
  )
}
