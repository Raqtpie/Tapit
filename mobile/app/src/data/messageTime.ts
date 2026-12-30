import type { Entry, Phase } from './client.ts'
import { formatCopy, uiLocale, type Lang, type LocaleMeta } from '../i18n.ts'

export type Locale = LocaleMeta['tag']

function createFormats(locale: Locale) {
  return {
    clock: new Intl.DateTimeFormat(locale, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }),
    date: new Intl.DateTimeFormat(locale, { month: 'short', day: 'numeric' }),
    relative: typeof Intl.RelativeTimeFormat === 'function'
      ? new Intl.RelativeTimeFormat(locale, { numeric: 'always' })
      : undefined,
  }
}

const formatters = new Map<Locale, ReturnType<typeof createFormats>>()
function formats(locale: Locale) {
  let value = formatters.get(locale)
  if (!value) {
    value = createFormats(locale)
    formatters.set(locale, value)
  }
  return value
}

// Local timezone can change while the app is in the background.
export function resetTimeFormats() {
  formatters.clear()
}

const langOf = (locale: Locale): Lang => (locale === 'zh-CN' ? 'zh' : 'en')

// Use the device's local calendar, including DST and changes of year. Match
// protocol/session.ValidMessageTime to avoid displaying seconds as milliseconds.
export function clockLabel(ms: number | undefined, locale: Locale, now = Date.now()) {
  if (ms === undefined || !Number.isSafeInteger(ms) || ms < 946684800000 || ms >= 4102444800000) return ''
  const date = new Date(ms)
  const today = new Date(now)
  const local = formats(locale)
  const time = local.clock.format(date)
  if (date.toDateString() === today.toDateString()) return time
  today.setDate(today.getDate() - 1)
  const day =
    date.toDateString() === today.toDateString()
      ? formatCopy(langOf(locale), 'time.yesterday')
      : local.date.format(date)
  return day + ' ' + time
}

function usagePeriod(minutes: number, lang: Lang) {
  if (!minutes) return ''
  if (minutes === 10080) return formatCopy(lang, 'device.usageWeekly')
  if (minutes % 1440 === 0) return formatCopy(lang, 'device.usageDays', { count: minutes / 1440 })
  if (minutes % 60 === 0) return formatCopy(lang, 'device.usageHours', { count: minutes / 60 })
  return formatCopy(lang, 'device.usageMinutes', { count: minutes })
}

export function usageLabels(minutes: number, percent: number, resetsAt: number, locale = uiLocale(), now = Date.now()) {
  const lang = langOf(locale)
  const period = usagePeriod(minutes, lang)
  const remaining = formatCopy(lang, 'device.usageRemaining', { percent })
  if (!resetsAt) return { period, remaining, reset: '' }
  const local = formats(locale)
  const date = new Date(resetsAt)
  // Android can fall back to the system language for month names even
  // when the app language is set explicitly.
  const day = date.toDateString() === new Date(now).toDateString() ? ''
    : formatCopy(lang, 'device.usageDate', { month: date.getMonth() + 1, day: date.getDate() }) + ' '
  return {
    period, remaining,
    reset: formatCopy(lang, 'device.usageReset', { time: day + local.clock.format(date) }),
  }
}

// Keep the prototype's compact units on screen. Screen readers get a full
// localized relative time instead of having to pronounce "3m" or "1h".
export function ageLabel(last: number, now = Date.now(), locale = uiLocale(), spoken = false) {
  const lang = langOf(locale)
  const minutes = Math.floor((now - last) / 60000)
  if (minutes < 1) return formatCopy(lang, 'time.justNow')
  const value = minutes < 60 ? minutes : Math.floor(minutes / (minutes < 1440 ? 60 : 1440))
  const unit = minutes < 60 ? 'minute' : minutes < 1440 ? 'hour' : 'day'
  if (spoken) {
    const formatter = formats(locale).relative
    if (formatter) return formatter.format(-value, unit)
  }
  const key = minutes < 60 ? 'time.compact.minutes' : minutes < 1440 ? 'time.compact.hours' : 'time.compact.days'
  return formatCopy(lang, key, { value })
}

export function waitLabel(since: number, now = Date.now(), locale = uiLocale()) {
  const lang = langOf(locale)
  const seconds = Math.max(0, Math.floor((now - since) / 1000))
  const duration = seconds < 60
    ? formatCopy(lang, 'time.compact.seconds', { value: seconds })
    : seconds < 3600
      ? formatCopy(lang, 'time.compact.minutes', { value: Math.floor(seconds / 60) })
      : formatCopy(lang, 'time.compact.hours', { value: Math.floor(seconds / 3600) })
  return formatCopy(lang, 'filter.waitElapsed', { duration })
}

export function expiryLabel(until: number, now = Date.now(), locale = uiLocale()) {
  const lang = langOf(locale)
  const seconds = Math.ceil((until - now) / 1000)
  if (seconds <= 0) return formatCopy(lang, 'approval.expired')
  const duration = seconds < 60
    ? formatCopy(lang, 'time.compact.seconds', { value: seconds })
    : formatCopy(lang, 'time.compact.minutes', { value: Math.ceil(seconds / 60) })
  return formatCopy(lang, 'approval.expiresIn', { duration })
}

function durationValue(entry: Pick<Entry, 'role' | 'duration_ms'>, locale: Locale) {
  const ms = entry.duration_ms
  if (
    entry.role !== 'assistant' ||
    ms === undefined ||
    !Number.isSafeInteger(ms) ||
    ms <= 0 ||
    ms > 604800000
  )
    return ''
  const lang = langOf(locale)
  const seconds = Math.floor(ms / 1000)
  const minutes = Math.floor(seconds / 60)
  const hours = Math.floor(minutes / 60)
  const label = hours
    ? [
        formatCopy(lang, 'time.unit.hours', { value: hours }),
        minutes % 60 ? formatCopy(lang, 'time.unit.minutes', { value: minutes % 60 }) : '',
      ]
    : minutes
      ? [
          formatCopy(lang, 'time.unit.minutes', { value: minutes }),
          seconds % 60 ? formatCopy(lang, 'time.unit.seconds', { value: seconds % 60 }) : '',
        ]
      : seconds
        ? [formatCopy(lang, 'time.unit.seconds', { value: Math.floor(ms / 100) / 10 })]
        : [formatCopy(lang, 'time.unit.ms', { value: ms })]
  return label.filter(Boolean).join(' ')
}

// Use the whole visible transcript, before splitting it between FlatList
// and the pinned tail. A user row can be an in-turn steering message.
export function replyFooters(messages: readonly Entry[], closeLast: boolean) {
  const ends = new Set<Entry>()
  for (let i = 0; i < messages.length; i++) {
    const row = messages[i]
    if (row.role !== 'assistant' || row.intermediate) continue
    const next = messages[i + 1]
    // Neither a local steer nor an answer to an in-turn question ends the turn.
    if (next ? next.role === 'user' && next.step >= 0 && !next.replies?.length && !next.steer : closeLast) ends.add(row)
  }
  return ends
}

// A final reply can arrive without timing. Live completion is shown by the
// turn header until a persisted reply takes over, never by an optimistic row.
export function completionLabel(entry: Entry, locale: Locale, latestPhase?: Phase, activity = '') {
  if (entry.role !== 'assistant' || entry.intermediate || entry.step < 0 ||
      (latestPhase !== undefined && latestPhase !== 'completed')) return ''
  const elapsed = durationValue(entry, locale)
  const lang = langOf(locale)
  if (!elapsed) return [formatCopy(lang, 'phase.completed'), activity].filter(Boolean).join(' · ')
  return activity
    ? formatCopy(lang, 'time.completedActivityIn', { activity, duration: elapsed })
    : formatCopy(lang, 'time.completedIn', { duration: elapsed })
}
