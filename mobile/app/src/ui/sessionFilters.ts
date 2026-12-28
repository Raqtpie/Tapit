import { t } from '../i18n.ts'
import { isLiveApproval, type Client } from '../data/client'

export type Filter = 'pending' | 'running' | 'unread'

export const cards = () =>
  [
    ['pending', t('home.card.pending'), 'warn', 'shield'],
    ['running', t('home.card.running'), 'live', 'bolt'],
    ['unread', t('home.card.unread'), 'info', 'inbox'],
  ] as const

export function filtered(c: Client, f: Filter) {
  return c.all.filter((r) =>
    f === 'pending'
      ? r.phase === 'pending' && (!r.pending || isLiveApproval(r.pending))
      : f === 'running'
        ? ['running', 'waiting'].includes(r.phase)
        : c.unread(r),
  )
}
