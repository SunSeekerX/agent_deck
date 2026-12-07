import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { App } from './app'
import { LOCALE_LOAD_LABELS } from './data/locale_load_labels'
import { loadLocaleResources, resolveLanguageCode } from './data/locales_16'
import { loadSavedPreferences } from './data/theme_presets'
import './styles/theme.css'

const root = createRoot(document.getElementById('root')!)
const initialPreferences = loadSavedPreferences()
const locale = resolveLanguageCode(initialPreferences.language)

root.render(<div className="flex min-h-screen items-center justify-center" aria-busy="true">
  <img src="./brand_nexus.svg" width={48} height={48} alt="AgentDeck" />
</div>)

loadLocaleResources(locale).then(() => {
  root.render(<StrictMode><App initialPreferences={initialPreferences} initialLocale={locale} /></StrictMode>)
}).catch(() => {
  const labels = LOCALE_LOAD_LABELS[locale]
  root.render(<div className="flex min-h-screen flex-col items-center justify-center gap-4 p-6 text-center" dir={locale === 'ar' ? 'rtl' : 'ltr'}>
    <p role="alert">{labels.error}</p>
    <button type="button" className="btn-brand rounded-xl px-4 py-2" onClick={() => window.location.reload()}>{labels.reload}</button>
  </div>)
})
