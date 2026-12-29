import type { Client, Room } from '../data/client.ts'
import { hasChanges } from './diffPresentation.ts'

const local = [
  ['/btw', 'slash.existingSide', 'side'],
  ['/model', 'slash.model', 'model'],
  ['/effort', 'slash.effort', 'model'],
  ['/sessions', 'slash.sessions', 'tree'],
  ['/details', 'slash.details', 'info'],
  ['/diff', 'slash.diff', 'changes'],
  ['/permissions', 'slash.permissions', 'perm'],
  ['/status', 'slash.status', 'status'],
  ['/rename', 'session.rename', 'rename'],
] as const

export type LocalCommand = typeof local[number]

export function localCommands(c: Client, r: Room, query: string, args: string) {
  if (!query || !c.canEdit(r) || r.question || r.pending || c.desktopApprovalPending(r)) return []
  const canPick = !r.uncertain && c.firstTurnOptions(r) && c.capability(r, 'message.model') &&
    !c.modelSettings.changing(r) && !c.permissions.changing(r) && c.availableModels(r).length > 0
  return local.filter(([name, , action]) => {
    if (!name.startsWith(query)) return false
    if (action === 'side') return (!args || query === name) && c.slashCommands.canChooseSide(r)
    if (args) return false
    switch (action) {
      case 'model':
        return canPick && (name !== '/effort' || c.capability(r, 'message.effort') &&
          c.availableModels(r).some(m => m.efforts.length > 1))
      case 'perm': return c.permissions.readable(r) || !!c.permissions.startChoices(r).length
      case 'changes': return !!r.id && hasChanges(r)
      case 'status': return !!r.id
      case 'rename': return !c.management.menu && c.management.available(r).includes('rename')
      default: return true
    }
  })
}
