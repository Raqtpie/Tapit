import { t } from '../i18n.ts'
import type { Client, Room } from '../data/client.ts'
import { effortPreset } from '../data/modelSettings.ts'

export const level = (v: string) =>
  (
    ({
      none: 'None',
      off: 'Off',
      minimal: 'Minimal',
      low: 'Low',
      medium: 'Medium',
      standard: 'Standard',
      high: 'High',
      xhigh: 'Extra High',
      deep: 'Deep',
      max: 'Max',
      ultra: 'Ultra',
      persistent: 'Persistent',
    }) as Record<string, string>
  )[v] ?? v
export function effortTone(agent: string, frac: number, dark: boolean, effortId = '') {
  if (effortId === 'persistent') return dark ? '#C084FC' : '#5B21B6'
  if (effortId === 'none' || effortId === 'off') return dark ? '#94A3B8' : '#64748B'
  const clamped = Math.max(0, Math.min(1, frac))
  const stops =
    agent === 'cc'
      ? dark
        ? ['#FB923C', '#F97316', '#F43F5E']
        : ['#9A3412', '#C2410C', '#BE123C']
      : agent === 'agy'
        ? dark
          ? ['#38BDF8', '#60A5FA', '#A78BFA']
          : ['#0369A1', '#2563EB', '#4F46E5']
        : dark
          ? ['#38BDF8', '#818CF8', '#C084FC']
          : ['#1D4ED8', '#4F46E5', '#7C3AED']
  const i = clamped > 0.5 ? 1 : 0
  const local = clamped * 2 - i
  return (
    '#' +
    [1, 3, 5]
      .map((k) => {
        const a = parseInt(stops[i].slice(k, k + 2), 16),
          b = parseInt(stops[i + 1].slice(k, k + 2), 16)
        return Math.round(a + (b - a) * local)
          .toString(16)
          .padStart(2, '0')
      })
      .join('')
  )
}
// The picker and details keep the provider so duplicate display names
// remain distinguishable. The narrow composer reserves room for the tier.
export function displayRoute(agent: string, id: string, name: string) {
  if (agent === 'codex') {
    // Normalize only the version separator in native GPT display labels.
    return { name: name.replace(/^(GPT-\d+(?:\.\d+)?)-(?=[A-Z])/, '$1 '), provider: '' }
  }
  // Only the desktop bridge binds a verified label to a route. The phone
  // need not know which provider alias format produced that label.
  if (agent === 'cc' && name !== id && (id.includes('/') || id.includes('magpie-') || /^Claude (Opus|Sonnet|Haiku|Fable) \d/.test(name))) {
    const parts = name.split(' · ')
    if (parts.length === 2 && parts[0] && parts[1]) return { name: parts[0], provider: parts[1] }
  }
  return { name, provider: '' }
}

export function modelLabel(name: string, effort?: string) {
  const label = name.replace(/^(GPT-|Gemini |Claude )/, '')
  return effort ? label + ' · ' + (effort === 'persistent' ? '∞' : level(effort)) : label
}
export function modelInfo(c: Client, r: Room, isDark = false) {
  const m = c.availableModels(r)
  const current = c.selectedModel(r)
  const chosen = current?.model, effort = current?.effort
  const model = m.find((candidate) => candidate.id === chosen)
  const name = model?.name || chosen || t(c.isCLI(r) ? 'model.cliDefaults' : 'model.desktopDefaults')
  const efforts = model?.efforts ?? []
  const defaultEffort = r.agent === 'cc' && !!model && !effort && efforts.length > 0
  const idx = effort || defaultEffort ? Math.max(0, efforts.indexOf(effortPreset(efforts, effort))) : Math.max(0, efforts.length - 1)
  const frac = efforts.length > 1 ? idx / (efforts.length - 1) : 0.72
  const dotColor = effortTone(r.agent, frac, isDark, effort || '')
  return {
    model,
    effort,
    chosen,
    dotColor,
    label: modelLabel(displayRoute(r.agent, chosen ?? '', name).name, effort) + (defaultEffort ? ' · ' + t('model.default') : ''),
  }
}
