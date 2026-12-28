import { createInstance } from 'i18next'
import { initReactI18next, useTranslation } from 'react-i18next'
import {
  isLang,
  localeMeta,
  locales,
  primaryLanguages,
  resolveLang,
  type CopyKey,
  type Lang,
  type LanguageMode,
  type LocaleMeta,
} from './locales/index.ts'
import { resources } from './locales/resources.ts'

export {
  isLang,
  localeMeta,
  locales,
  primaryLanguages,
  resolveLang,
  type CopyKey,
  type Lang,
  type LanguageMode,
  type LocaleMeta,
}

declare module 'i18next' {
  interface CustomTypeOptions {
    keySeparator: false
    nsSeparator: false
    resources: { translation: Record<CopyKey, string> }
  }
}

export type CopyVars = Record<string, string | number>
type Placeholders<S extends string> =
  S extends `${string}{${infer Name}}${infer Rest}` ? Name | Placeholders<Rest> : never
type Names<K extends CopyKey> = Placeholders<(typeof locales.zh.copy)[K]>
type Args<K extends CopyKey> = CopyKey extends K
  ? [vars?: CopyVars]
  : [Names<K>] extends [never]
    ? []
    : [vars: { [P in Names<K>]: P extends 'count' ? number : string | number }]

// All resources are bundled. A synchronous init also makes the data client
// usable without React Native (e.g. in the offline protocol tests).
export const i18n = createInstance()
void i18n.use(initReactI18next).init({
  resources,
  initAsync: false,
  lng: 'zh',
  fallbackLng: 'en',
  supportedLngs: [...primaryLanguages],
  keySeparator: false,
  nsSeparator: false,
  interpolation: { prefix: '{', suffix: '}', escapeValue: false, skipOnVariables: true },
  react: { useSuspense: false },
})

export function setLanguage(mode: LanguageMode, systemLocale?: string): Lang {
  const lang = mode === 'system' ? resolveLang(systemLocale) : mode
  if (lang !== i18n.language) void i18n.changeLanguage(lang)
  return lang
}

export function currentLang(): Lang {
  return isLang(i18n.resolvedLanguage) ? i18n.resolvedLanguage : 'en'
}

export function uiLocale(): LocaleMeta['tag'] {
  return localeMeta[currentLang()].tag
}

export function isCopyKey(value: string): value is CopyKey {
  return Object.prototype.hasOwnProperty.call(locales.zh.copy, value)
}

export function formatCopy<K extends CopyKey>(lang: Lang, key: K, ...args: Args<K>): string
export function formatCopy(lang: Lang, key: CopyKey, vars?: CopyVars) {
  return i18n.t(key, { ...vars, lng: lang })
}

// For non-React actions (receipts, model labels, error messages).
export function t<K extends CopyKey>(key: K, ...args: Args<K>): string
export function t(key: CopyKey, vars?: CopyVars) {
  return i18n.t(key, vars ?? {})
}

export function useCopy(): typeof t {
  const { t: translate } = useTranslation()
  return (key: CopyKey, vars?: CopyVars) => translate(key, vars ?? {})
}
