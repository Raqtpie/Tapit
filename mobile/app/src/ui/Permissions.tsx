import { useEffect, useRef, useState } from 'react'
import { Pressable, Text, View } from 'react-native'
import type { Client, Room } from '../data/client'
import {
  agyModes,
  type PermissionMode,
  type PermissionSnapshot,
  type Sandbox,
} from '../data/permissions'
import { t, useCopy, type CopyKey } from '../i18n'
import { Action, AgentIcon, Icon, Press, titleOf, u, usePalette, type Glyph } from './design'

type Props = { c: Client; r: Room }
type ModeInfo = { title: CopyKey; hint: CopyKey; icon: Glyph; tone?: 'info' | 'caution' }
const modes: Record<PermissionMode, ModeInfo> = {
  review: {
    title: 'permission.agyReview',
    hint: 'permission.agyReviewHint',
    icon: 'lock',
  },
  turbo: {
    title: 'permission.agyTurbo',
    hint: 'permission.agyTurboHint',
    icon: 'shieldAlert',
    tone: 'caution',
  },
  'on-request': {
    title: 'permission.request',
    hint: 'permission.requestHint',
    icon: 'hand',
  },
  'approve-for-me': {
    title: 'permission.approveForMe',
    hint: 'permission.approveHint',
    icon: 'shieldCheck',
  },
  'full-access': {
    title: 'permission.full',
    hint: 'permission.fullHint',
    icon: 'alert',
    tone: 'caution',
  },
  custom: { title: 'permission.custom', hint: 'permission.customHint', icon: 'sliders' },
  default: {
    title: 'permission.manual',
    hint: 'permission.manualHint',
    icon: 'shield',
  },
  acceptEdits: {
    title: 'permission.edits',
    hint: 'permission.editsHint',
    icon: 'pencil',
    tone: 'info',
  },
  plan: {
    title: 'permission.plan',
    hint: 'permission.planHint',
    icon: 'file',
    tone: 'info',
  },
  auto: {
    title: 'permission.auto',
    hint: 'permission.autoHint',
    icon: 'shield',
  },
  dontAsk: { title: 'permission.dontAsk', hint: 'permission.dontAskHint', icon: 'shield' },
  bypassPermissions: {
    title: 'permission.bypass',
    hint: 'permission.bypassHint',
    icon: 'shield',
    tone: 'caution',
  },
}
const sandboxes: Record<Sandbox, CopyKey> = {
  readOnly: 'permission.sandboxRead',
  workspaceWrite: 'permission.sandboxWorkspace',
  dangerFullAccess: 'permission.sandboxFull',
  other: 'permission.sandboxOther',
}

const agyAuto: ModeInfo = {
  title: 'permission.agyAuto',
  hint: 'permission.agyAutoHint',
  icon: 'shieldPlain',
}
function modeInfo(agent: string, mode: PermissionMode) {
  return agent === 'agy' && mode === 'auto' ? agyAuto : modes[mode]
}

function label(agent: string, mode: PermissionMode, snapshot?: PermissionSnapshot) {
  if (mode === 'custom' && snapshot?.profile) return snapshot.profile
  const info = modeInfo(agent, mode)
  return t(info.title)
}

function pendingLabel(c: Client, r: Room) {
  return t(c.permissions.needsReview(r) ? 'permission.reconfirm' : 'permission.staged')
}

export function permissionDetails(c: Client, r: Room) {
  const snapshot = c.permissions.snapshot(r)
  const fields = [
    [
      t('drawer.details.permissions'),
      !r.id ? (r.startPermission ? label(r.agent, r.startPermission) : t('model.desktopDefaults'))
        : snapshot ? label(r.agent, snapshot.mode, snapshot) : t('drawer.details.permissionsDesktop'),
    ],
  ]
  if (r.nextPermission) fields.push([pendingLabel(c, r), label(r.agent, r.nextPermission.mode)])
  if (snapshot?.sandbox) fields.push([t('permission.sandbox'), t(sandboxes[snapshot.sandbox])])
  return fields
}

export function PlanExitConfirmation({ c, r, prompt }: Props & { prompt: PermissionSnapshot }) {
  const t = useCopy()
  const p = usePalette()
  return (
    <View style={{ padding: 4, gap: 14 }}>
      <Text accessibilityRole="header" style={[u.h2, { color: p.text }]}>{t('permission.exitPlan')}</Text>
      <Text style={[u.note, { color: p.sub }]}>{t('permission.exitPlanConfirm')}</Text>
      <View style={{ ...u.line, gap: 10 }}>
        <Action text={t('common.cancel')} kind="soft" style={u.fill}
          onPress={() => void c.permissions.answerPlanExit(r, prompt, 'cancel')} />
        <Action text={t('permission.exitPlan')} kind="danger" style={{ flex: 1.6 }}
          onPress={() => void c.permissions.answerPlanExit(r, prompt, 'confirm')} />
      </View>
    </View>
  )
}

export function PermissionButton({ c, r, open }: Props & { open: () => void }) {
  const t = useCopy()
  const p = usePalette()
  const value = c.permissions.snapshot(r)
  const shown = !r.id ? r.startPermission : r.nextPermission?.mode ?? value?.mode
  const info = shown ? modeInfo(r.agent, shown) : undefined
  const color = info?.tone === 'caution' ? p.caution : info?.tone === 'info' ? p.info : p.sub
  const text = shown ? label(r.agent, shown, value) : t(r.id ? 'chat.composer.managedOnDesktop' : 'model.desktopDefaults')
  return (
    <Press
      compact
      hitSlop={6}
      label={t('chat.composer.permissions')}
      onPress={open}
      style={{
        ...u.line,
        flexShrink: 0,
        maxWidth: '52%',
        minHeight: 30,
        gap: 4,
        paddingHorizontal: 6,
        borderRadius: 15,
      }}
    >
      <Icon icon={info?.icon ?? 'shield'} color={color} size={14} />
      <View style={{ flexShrink: 1 }}>
        <Text numberOfLines={1} adjustsFontSizeToFit
          style={{ fontSize: 12, lineHeight: 15, includeFontPadding: false, fontWeight: '500', color }}>
          {text}
        </Text>
        {r.nextPermission && (
          <Text style={{ fontSize: 10, lineHeight: 12, includeFontPadding: false, color: p.sub }}>
            {pendingLabel(c, r)}
          </Text>
        )}
      </View>
    </Press>
  )
}

function explanation(c: Client, r: Room, snapshot?: PermissionSnapshot) {
  if (!r.id) return t(c.permissions.invalidStart(r) ? 'permission.draftUnavailable' : 'permission.draft')
  if (!c.online) return t('permission.offline')
  const sync = c.permissions
  const note = sync.notice(r)
  if (note === 'desktop') return t('permission.desktopConfirmation')
  if (!snapshot) return sync.readable(r) && !note ? t('permission.loading') : t('permission.unreported')
  if (snapshot.plan_exit === 'desktop' || (snapshot.plan_exit === 'confirm' && !sync.changing(r)))
    return t('permission.exitPlanDesktop')
  if (snapshot.plan_exit === 'waiting') return t('permission.exitPlanWaiting')
  if (sync.changing(r)) return t('permission.changing')
  if (note === 'rechecked') return t('permission.rechecked')
  if (note === 'different') return t('permission.different')
  if (sync.needsReview(r) && r.noteKey === 'note.permissionNotApplied') return t('note.permissionNotApplied')
  if (sync.canStage(r, snapshot)) return t('permission.nextTurn', { mode: label(r.agent, snapshot.mode, snapshot) })
  if (!sync.writable(r) && !sync.offersPlanExit(r)) return t('permission.readOnly')
  if (!sync.idle(r)) return t('permission.busy')
  if (
    r.agent === 'cc' &&
    !sync.supportsPlanExit(r) &&
    snapshot.mode === 'default' &&
    snapshot.choices.length === 1 &&
    snapshot.choices[0] === 'plan'
  ) return t('permission.enterPlanOnly')
  return ''
}

export function PermissionMenu({ c, r, close }: Props & { close: () => void }) {
  const t = useCopy()
  const p = usePalette()
  const visible = useRef(true)
  useEffect(() => {
    visible.current = true
    if (r.id) void c.permissions.read(r)
    else if (r.agent === 'cc' && !c.isCLI(r)) {
      // A draft may have opened before the first available Desktop engine.
      // Refresh the negotiated capabilities too if they were absent then.
      if (!c.capability(r, 'permission.start')) void c.refresh()
      else void c.refreshModels(r)
    }
    return () => {
      visible.current = false
    }
  }, [c, r])
  const value = c.permissions.snapshot(r)
  const turn = r.turn
  const staging = !!value && c.permissions.canStage(r, value)
  const draft = !r.id
  const choices = c.permissions.startChoices(r)
  const canPickStart = draft && !r.action && !r.outgoing && !r.uncertain
  const [confirm, setConfirm] = useState<{
    mode: PermissionMode; value?: PermissionSnapshot; room: Room; turn: string; staging: boolean; draft: boolean
  }>()
  const hint = explanation(c, r, value)
  const approval = c.capability(r, 'approval.decision')
    ? t('chat.permissions.askFirstHint')
    : t('chat.permissions.desktopHint')
  const request = (mode: PermissionMode, confirmed = false) => {
    if (draft) {
      if (!visible.current || !canPickStart || !choices.includes(mode)) return
      if (!confirmed && r.startPermission !== mode && ['full-access', 'bypassPermissions', 'turbo'].includes(mode)) {
        setConfirm({ mode, room: r, turn, staging, draft })
      } else if (c.permissions.selectStart(r, mode)) close()
      return
    }
    // An offer can become immediately writable while the sheet is open.
    // A tap on a next-message preset must never become a live switch.
    if (!value || !visible.current || c.active !== r || turn !== r.turn ||
        staging !== c.permissions.canStage(r, value) || !c.permissions.canChoose(r, value, mode)) return
    const apply = async () => {
      if (!visible.current) return
      const ok = await c.permissions.choose(r, value, mode)
      if (!staging && c.active === r) void c.modelSettings.read(r)
      if (ok && visible.current) close()
    }
    if (!confirmed && mode !== value.mode && (mode === 'full-access' || mode === 'bypassPermissions')) {
      setConfirm({ mode, value, room: r, turn, staging, draft })
    } else void apply()
  }
  const same = !!confirm && confirm.room === r && confirm.turn === turn &&
    confirm.value === value && confirm.staging === staging && confirm.draft === draft &&
    (!draft || (canPickStart && choices.includes(confirm.mode)))
  useEffect(() => { if (confirm && !same) setConfirm(undefined) }, [confirm, same])
  if (confirm && same && (draft || (value && c.permissions.canChoose(r, value, confirm.mode)))) {
    const name = label(r.agent, confirm.mode, value)
    return <View style={{ gap: 14, paddingHorizontal: 2 }}>
      <View style={{ ...u.line, gap: 8 }}>
        <Icon icon={modeInfo(r.agent, confirm.mode).icon} size={18} color={p.caution} />
        <Text accessibilityRole="header" style={[u.h2, u.fill, { color: p.text }]}>{name}</Text>
      </View>
      <Text style={[u.font, { color: p.sub, lineHeight: 21 }]}>{t('permission.confirmElevated')}</Text>
      {staging && value && <Text style={[u.small, { color: p.muted }]}>
        {t('permission.nextTurn', { mode: label(r.agent, value.mode, value) })}
      </Text>}
      <View style={{ ...u.line, gap: 10 }}>
        <Action kind="soft" style={u.fill} text={t('common.cancel')} onPress={() => setConfirm(undefined)} />
        <Action style={u.fill} text={name} onPress={() => {
          if (r.turn !== confirm.turn || c.active !== r || c.permissions.snapshot(r) !== confirm.value) return
          setConfirm(undefined)
          request(confirm.mode, true)
        }} />
      </View>
    </View>
  }
  return (
    <>
      <View style={[u.line, { gap: 6, paddingHorizontal: 2 }]}>
        <AgentIcon agent={r.agent} size={14} />
        <Text style={[u.fill, { fontSize: 13, color: p.muted, fontWeight: '600' }]}>
          {t('chat.permissions.sheetTitle', { agent: titleOf(r.agent) })}
        </Text>
        <Press
          compact
          hitSlop={8}
          style={{ ...u.center, width: 26, height: 26, borderRadius: 13, backgroundColor: p.inset }}
          label={t('common.close')}
          onPress={close}
        >
          <Icon icon="close" size={13} color={p.sub} />
        </Press>
      </View>
      <View style={{ gap: 2 }}>
        {draft && (
          <Press compact label={t('model.desktopDefaults')} selected={!r.startPermission}
            disabled={!canPickStart} onPress={() => { if (c.permissions.selectStart(r)) close() }}
            style={{ ...u.line, padding: 10, borderRadius: 13, gap: 11, backgroundColor: !r.startPermission ? p.code : 'transparent' }}>
            <Icon icon="shield" size={18} color={p.sub} />
            <View style={[u.fill, { gap: 2 }]}>
              <Text style={{ fontSize: 14, fontWeight: !r.startPermission ? '600' : '500', color: p.text }}>{t('model.desktopDefaults')}</Text>
              <Text style={{ fontSize: 11.5, lineHeight: 16, color: p.muted }}>{t('permission.inherit')}</Text>
            </View>
            {!r.startPermission && <Icon icon="checkOpen" size={17} color={p.text} />}
          </Press>
        )}
        {draft || value ? (
          (draft || !value ? choices : r.agent === 'agy' ? agyModes : c.permissions.menu(r, value)).map((mode) => {
            const info = modeInfo(r.agent, mode)
            const active = mode === (draft ? r.startPermission : value?.mode)
            const staged = mode === r.nextPermission?.mode
            const status = staged && (!active || c.permissions.needsReview(r)) ? pendingLabel(c, r)
              : active && (staging || r.nextPermission) ? t('permission.current') : undefined
            const enabled = draft ? canPickStart : !!value && c.permissions.canChoose(r, value, mode)
            const caution = info.tone === 'caution'
            const title = label(r.agent, mode, value)
            const color = caution ? p.caution : active && info.tone === 'info' ? p.info : p.sub
            return (
              <Pressable
                key={mode}
                accessibilityRole="radio"
                accessibilityLabel={title}
                accessibilityHint={status}
                accessibilityState={{ checked: active, disabled: !enabled }}
                disabled={!enabled}
                onPress={() => void request(mode)}
                style={({ pressed }) => [
                  u.line,
                  {
                    alignItems: 'flex-start',
                    padding: 10,
                    gap: 11,
                    borderRadius: 13,
                    backgroundColor: active
                      ? caution
                        ? p.cautionBg
                        : p.code
                      : staged || pressed
                        ? p.inset
                        : 'transparent',
                    opacity: active || staged || enabled ? 1 : 0.65,
                  },
                ]}
              >
                <View style={{ marginTop: 1 }}>
                  <Icon icon={info.icon} size={18} color={color} />
                </View>
                <View style={[u.fill, { gap: 2 }]}>
                  <Text
                    style={{
                      fontSize: 14,
                      lineHeight: 18,
                      fontWeight: active ? '600' : '500',
                      color: caution ? p.caution : p.text,
                    }}
                  >
                    {title}
                  </Text>
                  <Text
                    style={{
                      fontSize: 11.5,
                      lineHeight: 16,
                      color: caution && active ? p.caution : p.muted,
                    }}
                  >
                    {t(info.hint)}
                  </Text>
                </View>
                {(status || active) && (
                  <View style={{ ...u.line, gap: 4, alignSelf: 'center' }}>
                    {status && <Text style={[u.small, { color: staged ? color : p.muted }]}>{status}</Text>}
                    {active && <Icon
                      icon="checkOpen"
                      size={17}
                      color={caution ? p.caution : info.tone === 'info' ? p.info : p.text}
                    />}
                  </View>
                )}
              </Pressable>
            )
          })
        ) : (
          <View style={[u.line, { padding: 10, borderRadius: 13, gap: 11, backgroundColor: p.code }]}>
            <Icon icon="shield" size={18} color={p.sub} />
            <View style={[u.fill, { gap: 2 }]}>
              <Text style={{ fontSize: 14, fontWeight: '600', color: p.text }}>
                {t('chat.composer.managedOnDesktop')}
              </Text>
              <Text style={{ fontSize: 11.5, lineHeight: 16, color: p.muted }}>{hint}</Text>
            </View>
          </View>
        )}
      </View>
      {value && c.permissions.offersPlanExit(r) && (
        <Press
          label={t('permission.exitPlan')}
          disabled={!c.permissions.idle(r)}
          onPress={() => { if (visible.current) void c.permissions.requestPlanExit(r, value) }}
          style={{ ...u.line, paddingHorizontal: 10, gap: 11, borderRadius: 13, backgroundColor: p.code }}
        >
          <Text style={[u.fill, { fontSize: 14, fontWeight: '500', color: p.text }]}>
            {t('permission.exitPlan')}
          </Text>
          <Icon icon="chevR" size={14} color={p.sub} />
        </Press>
      )}
      {(!!value || draft && (!!choices.length || !!r.startPermission)) && !!hint && (
        <Text accessibilityLiveRegion="polite" style={[u.small, { color: p.sub, paddingHorizontal: 4 }]}>
          {hint}
        </Text>
      )}
      {r.agent !== 'agy' && (
        <Text style={[u.small, { color: p.muted, paddingHorizontal: 4 }]}>
          {r.agent === 'codex' && (staging || c.permissions.writable(r))
            ? t('permission.desktopOverride', { approval })
            : approval}
        </Text>
      )}
    </>
  )
}
