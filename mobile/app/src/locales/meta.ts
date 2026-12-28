import type { CopyKey } from './zh.ts'

export type { CopyKey }

export interface LocaleMeta {
  readonly name: string
  readonly short: string
  readonly tag: 'zh-CN' | 'en-US'
}

// One registration supplies the language picker, system-locale matching,
// and Intl formatting tags.
export const localeMeta = {
  zh: { name: '简体中文', short: '中', tag: 'zh-CN' },
  en: { name: 'English', short: 'EN', tag: 'en-US' },
} as const satisfies Record<string, LocaleMeta>

export type Lang = keyof typeof localeMeta
export type LanguageMode = 'system' | Lang

export const primaryLanguages = ['zh', 'en'] as const

export function isLang(value: unknown): value is Lang {
  return typeof value === 'string' && Object.prototype.hasOwnProperty.call(localeMeta, value)
}

export function resolveLang(language?: string): Lang {
  if (!language) return 'en'
  try {
    if (typeof Intl !== 'undefined' && typeof Intl.Locale === 'function') {
      const requested = new Intl.Locale(language)
      const keys = Object.keys(localeMeta) as Lang[]
      const exact = keys.find(
        (key) =>
          key.toLowerCase() === requested.baseName.toLowerCase() ||
          localeMeta[key].tag.toLowerCase() === requested.baseName.toLowerCase(),
      )
      if (exact) return exact
      const candidates = keys.filter(
        (key) => new Intl.Locale(localeMeta[key].tag).language === requested.language,
      )
      if (candidates.length) {
        const script = requested.maximize().script
        return (
          candidates.find((key) => new Intl.Locale(localeMeta[key].tag).maximize().script === script) ??
          candidates[0]
        )
      }
      return 'en'
    }
  } catch {
    // Fall through to simple BCP 47 primary-subtag matching when Intl.Locale rejects a tag.
  }
  const normalized = language.trim().toLowerCase()
  if (normalized === 'zh' || normalized.startsWith('zh-') || normalized.startsWith('zh_')) return 'zh'
  return 'en'
}
