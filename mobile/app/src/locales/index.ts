import { en } from './en.ts'
import { localeMeta } from './meta.ts'
import { zh } from './zh.ts'

export {
  isLang,
  localeMeta,
  primaryLanguages,
  resolveLang,
  type CopyKey,
  type Lang,
  type LanguageMode,
  type LocaleMeta,
} from './meta.ts'

export const locales = {
  zh: { ...localeMeta.zh, copy: zh },
  en: { ...localeMeta.en, copy: en },
} as const
