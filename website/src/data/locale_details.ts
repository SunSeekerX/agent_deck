import type { AppLocaleCode } from './locales_16'
import type en from './locale_details/en.json'

export type LocaleDetails = typeof en

const loaders: Record<AppLocaleCode, () => Promise<{ default: LocaleDetails }>> = {
  'zh-Hans': () => import('./locale_details/zh-Hans.json'),
  en: () => import('./locale_details/en.json'),
  'zh-Hant': () => import('./locale_details/zh-Hant.json'),
  ja: () => import('./locale_details/ja.json'),
  ko: () => import('./locale_details/ko.json'),
  de: () => import('./locale_details/de.json'),
  fr: () => import('./locale_details/fr.json'),
  es: () => import('./locale_details/es.json'),
  'pt-BR': () => import('./locale_details/pt-BR.json'),
  ru: () => import('./locale_details/ru.json'),
  it: () => import('./locale_details/it.json'),
  pl: () => import('./locale_details/pl.json'),
  vi: () => import('./locale_details/vi.json'),
  id: () => import('./locale_details/id.json'),
  tr: () => import('./locale_details/tr.json'),
  ar: () => import('./locale_details/ar.json'),
}

const loaded = new Map<AppLocaleCode, LocaleDetails>()
const pending = new Map<AppLocaleCode, Promise<LocaleDetails>>()

export function loadLocaleDetails(locale: AppLocaleCode): Promise<LocaleDetails> {
  const cached = loaded.get(locale)
  if (cached) return Promise.resolve(cached)
  const request = pending.get(locale)
  if (request) return request
  const next = loaders[locale]().then((module) => {
    loaded.set(locale, module.default)
    return module.default
  }).finally(() => pending.delete(locale))
  pending.set(locale, next)
  return next
}

export function getLocaleDetails(locale: AppLocaleCode): LocaleDetails {
  const result = loaded.get(locale)
  if (!result) throw new Error(`Locale ${locale} has not finished loading`)
  return result
}
