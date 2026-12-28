import { t } from '../i18n.ts'
import type { Client, Group, Room, Thread } from './client.ts'

export const GENERAL = '@general'

export function hasHostTitle(title: string) {
  const clean = title.trim()
  return (
    !!clean &&
    !/^(?:未命名|无标题|新建|新)(?:会话|对话|聊天)?$|^(?:untitled|unnamed|new)(?: (?:chat|conversation|thread|session))?$/i.test(
      clean,
    )
  )
}
// A session title is public metadata selected by the host, possibly redacted.
// The first prompt is never a substitute for an empty or delayed title.
export function confirmedTitle(row: Thread) {
  return row.title?.trim() || t('chat.newDraftTitle')
}
export const isGeneral = (id: string) => id === '' || id === GENERAL
type ProjectRows = { id: string; name: string; rooms: Room[] }

// Build both trees from the existing device snapshot. Do not load a session
// merely to populate a project or find a time for a row.
export function projectRows(c: Client, group: Group, activeOnly = false, includeDraft = false) {
  const byId = new Map<string, ProjectRows>()
  // This visible group grants nothing. Only the host's own project record can authorize creation.
  byId.set(GENERAL, { id: GENERAL, name: t('project.general'), rooms: [] })
  for (const project of group.projects) {
    if (!isGeneral(project.id)) byId.set(project.id, { id: project.id, name: project.name, rooms: [] })
  }
  // Only the drawer reflects the blank page being viewed. It is not a real session.
  const current = c.active
  if (includeDraft && !activeOnly && current && !current.id && current.agent === group.name) {
    byId.get(current.project)?.rooms.push(current)
  }
  for (const item of group.sessions) {
    const room = c.find(group, item)
    if (!room || (activeOnly && !['pending', 'running', 'waiting'].includes(room.phase))) continue
    const key = isGeneral(item.project) ? GENERAL : item.project
    const project = byId.get(key) ?? { id: key, name: t('project.fallback'), rooms: [] as Room[] }
    project.rooms.push(room)
    byId.set(key, project)
  }
  return [...byId.values()].filter((p) => !activeOnly || p.rooms.length > 0)
}

export function priority(c: Client, rows: Room[]) {
  return (
    rows.find((r) => r.phase === 'pending') ??
    rows.find((r) => r.phase === 'running' || r.phase === 'waiting') ??
    rows.find((r) => c.unread(r))
  )
}
