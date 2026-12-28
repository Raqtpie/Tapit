import { isLiveApproval, type Approval, type ApprovalChoice, type Details } from '../data/approval.ts'
import type { Client, Room } from '../data/client.ts'

export type ApprovalProps = { c: Client; r: Room; q: Approval }
type Copy = typeof import('../i18n.ts').t
export type ScopeChoice = Extract<ApprovalChoice, 'session' | 'directory_session' | 'persistent'>
export type Offer = {
  choice: ScopeChoice
  label: string
  hint: string
  target?: string
  command?: string
  rule?: string
  ruleLabel?: string
}

export function approvalState({ c, r, q }: ApprovalProps, info: Details | null, now: number) {
  if (!isLiveApproval(q, now)) return 'expired'
  if (!info || !c.capability(r, 'approval.decision')) return 'desktop'
  // The transcript already shows progress and uncertain results. A disabled
  // choice alone says nothing about whether this phone submitted a decision.
  if (r.action || r.uncertain) return 'busy'
  if (c.canDecide(r, q)) return 'enabled'
  return c.approvalBlocked(r, q) ? 'duplicate' : 'desktop'
}

export function operationTitle(info: Details | null, t: Copy) {
  switch (info?.operation) {
    case 'command_file_write': return t('approval.op.commandFile')
    case 'command': return t('approval.op.command')
    case 'network': return t('approval.op.network')
    case 'web_fetch': return t('approval.op.webFetch')
    case 'directory_read': return t('approval.op.directoryRead')
    case 'directory_write': return t('approval.op.directoryWrite')
    case 'read': return t('approval.op.read')
    case 'create': return t('approval.op.create')
    case 'overwrite': return t('approval.op.overwrite')
    case 'replace': return t('approval.op.replace')
    case 'patch': return t('approval.op.patch', { count: info.changes!.length })
    default: return t('approval.op.desktop')
  }
}

function directoryOffer(choice: 'session' | 'directory_session', target: string, readOnly: boolean, t: Copy): Offer {
  // Codex directory_write also grants recursive reads.
  return {
    choice, target,
    label: readOnly ? t('approval.directoryReadSession') : t('approval.directorySession'),
    hint: readOnly ? t('approval.confirmDirectoryRead') : t('approval.confirmDirectory'),
  }
}

// Start with the exact host offer. An explicit change in the confirmation
// dialog only selects a parent if the active adapter supports it.
export function scopeOffers({ c, r, q }: ApprovalProps, info: Details, t: Copy): Offer[] {
  const offers: Offer[] = []
  const command = r.agent === 'codex' && info.operation === 'command' ? info.content : undefined
  if (info.sessionDirectory && c.canOfferDirectory(r, q)) {
    offers.push(directoryOffer('directory_session', info.sessionDirectory, info.directoryAccess === 'read', t))
  }
  if (c.canOfferSession(r, q)) {
    if (info.operation === 'directory_read' || info.operation === 'directory_write') {
      offers.push(directoryOffer('session', info.path, info.operation === 'directory_read', t))
    } else {
      offers.push({
        choice: 'session', label: t('approval.allowSession'), command,
        hint: info.operation === 'network' ? t('approval.confirmNetworkSession') : t('approval.confirmSession'),
        target: info.operation === 'network' ? info.path : undefined,
        rule: info.sessionRule, ruleLabel: t('approval.ruleSession'),
      })
    }
  }
  if (info.persistentRule && info.persistentScope && c.canOfferPersistent(r, q)) {
    const project = info.persistentScope === 'project'
    offers.push({
      choice: 'persistent', command,
      label: info.operation === 'read' ? t('approval.allowFileRead')
        : project ? t('approval.allowProject') : t('approval.allowUser'),
      hint: info.operation === 'read' ? t('approval.confirmFileRead')
        : info.operation === 'web_fetch' ? t('approval.confirmWebFetch')
        : project ? t('approval.confirmProject') : t('approval.confirmUser'),
      target: info.operation === 'web_fetch' ? info.path : undefined,
      rule: info.persistentRule,
      ruleLabel: project ? t('approval.ruleProject') : command ? t('approval.ruleUserPrefix') : t('approval.ruleUser'),
    })
  }
  return offers
}
