import { locales } from './index.ts'
import type { CopyKey, Lang } from './meta.ts'

// The flat catalogs remain the contract for both UI and native strings.
// Keep i18next's CLDR suffixes in the resource layer, outside the public keys.
const { en, zh } = locales
type Plurals = Partial<Record<`${CopyKey}_${'one' | 'other'}`, string>>
export const plurals = {
  en: {
    'device.usageDays_one': '{count} day',
    'device.usageDays_other': en.copy['device.usageDays'],
    'device.usageHours_one': '{count} hour',
    'device.usageHours_other': en.copy['device.usageHours'],
    'device.usageMinutes_one': '{count} minute',
    'device.usageMinutes_other': en.copy['device.usageMinutes'],
    'project.sessionCount_one': '{count} session',
    'project.sessionCount_other': en.copy['project.sessionCount'],
  },
  zh: {
    'project.sessionCount_other': zh.copy['project.sessionCount'],
  },
} satisfies Record<Lang, Plurals>

export const resources = {
  en: { translation: { ...en.copy, ...plurals.en } },
  zh: { translation: { ...zh.copy, ...plurals.zh } },
}
