import { getLocaleDetails, type LocaleDetails } from './locale_details'
import type { AppLocaleCode } from './locales_16'

export type SectionUiExtras = LocaleDetails['ui']

export function getSectionUiExtras(code: AppLocaleCode): SectionUiExtras {
  return getLocaleDetails(code).ui
}
