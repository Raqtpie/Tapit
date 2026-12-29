import type { Client, Room } from '../data/client.ts'
import { hasChanges } from './diffPresentation.ts'

const local = [
  ['/btw', 'slash.existingSide', 'side'],
  ['/model', 'slash.model', 'model'],
  ['/effort', 'slash.effort', 'model'],
  ['/reasoning', 'slash.effort', 'model'],
  ['/fast', 'model.fast', 'model'],
  ['/new', 'project.newSession', 'new'],
  ['/worktree', 'worktree.toggle', 'add'],
  ['/sessions', 'slash.sessions', 'tree'],
  ['/details', 'slash.details', 'info'],
  ['/diff', 'slash.diff', 'changes'],
  ['/permissions', 'slash.permissions', 'perm'],
  ['/status', 'slash.status', 'status'],
  ['/rename', 'session.rename', 'rename'],
  ['/archive', 'session.archive', 'archive'],
] as const

export type LocalCommand = typeof local[number]

export function localCommands(c: Client, r: Room, query: string, args: string) {
  if (!query || !c.canEdit(r) || r.question || r.pending || c.desktopApprovalPending(r)) return []
  const canPick = !r.uncertain && c.firstTurnOptions(r) && c.capability(r, 'message.model') &&
    !c.modelSettings.changing(r) && !c.permissions.changing(r) && c.availableModels(r).length > 0
  const codex = r.agent === 'codex' && !c.isCLI(r)
  return local.filter(([name, , action]) => {
    if (!name.startsWith(query)) return false
    if (action === 'side') return (!args || query === name) && c.slashCommands.canChooseSide(r)
    if (args) return false
    switch (action) {
      case 'model':
        if (name === '/fast') return canPick && codex && c.canFast(r)
        if (name === '/model') return canPick
        if (name === '/reasoning' && !codex || name === '/effort' && codex && query === '/') return false
        return canPick && c.capability(r, 'message.effort') && c.availableModels(r).some(m => m.efforts.length > 1)
      case 'add': return codex && !!c.worktree.snapshot(r)?.workspace && c.worktree.editable(r)
      case 'new': {
        const group = c.group(r.agent), project = c.project(r)
        return codex && !!r.id && !!group && !!project && c.canCreate(group, project)
      }
      case 'archive': return codex && !c.management.menu && c.management.available(r).includes('archive')
      case 'perm': return c.permissions.readable(r) || !!c.permissions.startChoices(r).length
      case 'changes': return !!r.id && hasChanges(r)
      case 'status': return !!r.id
      case 'rename': return !c.management.menu && c.management.available(r).includes('rename')
      default: return true
    }
  })
}
