import type { DeviceSnapshot } from './session.ts'

export type UsageRow = { agent: string; model?: string; minutes: number; remaining: number; resetsAt: number }

const validModel = (s: string) => typeof s === 'string' && !!s && s.length <= 160 && [...s].length <= 80 &&
  s.trim() === s && !s.includes('://') && !/[@\p{Cc}\p{Cf}\p{Cs}\u2028\u2029\ufffd]/u.test(s)

// Keep only native labels and public measurements. AGY can report one
// balance per model without a named period or known reset (encoded as 0).
export function deviceUsage(agents: DeviceSnapshot['agents'], now = Date.now()): UsageRow[] {
  return agents.flatMap(({ name, available, capabilities, usage }) => {
    const windows = usage?.windows
    const grouped = name === 'agy'
    if (!available || !capabilities.includes('session.list') || !capabilities.includes('agent.usage') ||
        !Array.isArray(windows) || !windows.length || windows.length > (grouped ? 32 : 3)) return []
    const groups = new Map<string, UsageRow[]>()
    for (const window of windows) {
      if (!window) return []
      const { model = '', window_minutes: minutes, remaining, resets_at: seconds } = window
      if ((grouped ? !validModel(model) : model !== '') ||
          !Number.isSafeInteger(minutes) || minutes < (grouped ? 0 : 1) || minutes > 365 * 24 * 60 ||
          !Number.isSafeInteger(remaining) || remaining < 0 || remaining > 100 ||
          !Number.isSafeInteger(seconds) || seconds < (grouped ? 0 : 1) || seconds > 253402300799) return []
      const rows = groups.get(model) ?? []
      if (rows.some(row => row.minutes === minutes)) return []
      rows.push({ agent: name, ...(model && { model }), minutes, remaining, resetsAt: seconds * 1000 })
      groups.set(model, rows)
    }
    return [...groups.values()].flatMap(rows => rows
      .filter(row => !row.resetsAt || row.resetsAt > now)
      .sort((a, b) => grouped ? b.minutes - a.minutes : a.minutes - b.minutes))
  })
}
