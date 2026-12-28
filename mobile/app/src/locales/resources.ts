import { locales } from './index.ts'
import type { CopyKey, Lang } from './meta.ts'

// The flat catalogs remain the contract for both UI and native strings.
// Keep i18next's CLDR suffixes in the resource layer, outside the public keys.
const { en, zh } = locales
type Plurals = Partial<Record<`${CopyKey}_${'one' | 'other'}`, string>>
export const plurals = {
  en: {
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
