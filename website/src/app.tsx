import { useEffect, useMemo, useRef, useState } from 'react'
import { ArchitectureRings } from './components/architecture_rings'
import { DesktopShowcase } from './components/desktop_showcase'
import { DownloadSection } from './components/download_section'
import { EcosystemWall } from './components/ecosystem_wall'
import { FeatureBento } from './components/feature_bento'
import { HeroStage, type StageCommandHandle } from './components/hero_stage'
import { NavHeader } from './components/nav_header'
import { SiteFooter } from './components/site_footer'
import { StorageEngineBand } from './components/storage_engine_band'
import {
  APP_LOCALE_MAP,
  getLocalizedCopy,
  resolveLanguageCode,
  type LanguagePreference,
} from './data/locales_16'
import {
  fetchLatestReleaseManifest,
  type ReleaseFeedState,
} from './data/release_info'
import {
  applyThemeTokensToDocument,
  loadSavedPreferences,
  resolveAppearance,
  savePreferences,
  type AppearanceMode,
  type ResolvedTheme,
  type ThemePresetId,
} from './data/theme_presets'
import type { DisplayScreenId } from './scene/types'

export function App() {
  const initialPrefs = useMemo(() => loadSavedPreferences(), [])
  const [appearance, setAppearance] = useState<AppearanceMode>(initialPrefs.appearance)
  const [themePreset, setThemePreset] = useState<ThemePresetId>(initialPrefs.preset)
  const [languagePref, setLanguagePref] = useState<LanguagePreference>(
    initialPrefs.language as LanguagePreference
  )
  const [systemTheme, setSystemTheme] = useState<ResolvedTheme>(() => resolveAppearance('system'))
  const [releaseState, setReleaseState] = useState<ReleaseFeedState>({ status: 'loading' })
  const [reloadNonce, setReloadNonce] = useState(0)
  const stageCommandRef = useRef<StageCommandHandle | null>(null)

  const resolvedTheme: ResolvedTheme = appearance === 'system' ? systemTheme : appearance
  const resolvedLocale = useMemo(() => resolveLanguageCode(languagePref), [languagePref])
  const copy = useMemo(() => getLocalizedCopy(resolvedLocale), [resolvedLocale])
  const displayVersion = releaseState.status === 'ready' ? releaseState.manifest.version : null

  // Track OS dark/light preference dynamically when appearance === 'system'
  useEffect(() => {
    if (!window.matchMedia) return
    const mq = window.matchMedia('(prefers-color-scheme: light)')
    const onChange = () => setSystemTheme(mq.matches ? 'light' : 'dark')
    mq.addEventListener('change', onChange)
    return () => mq.removeEventListener('change', onChange)
  }, [])

  // Persist user preferences immediately to localStorage
  useEffect(() => {
    savePreferences({
      appearance,
      preset: themePreset,
      language: languagePref,
    })
  }, [appearance, themePreset, languagePref])

  // Apply full 17-theme CSS tokens + light/dark class synchronously
  useEffect(() => {
    applyThemeTokensToDocument(resolvedTheme, themePreset)
  }, [resolvedTheme, themePreset])

  // Apply language & RTL direction to <html>
  useEffect(() => {
    const meta = APP_LOCALE_MAP[resolvedLocale]
    document.documentElement.lang = resolvedLocale
    document.documentElement.dir = meta.dir
  }, [resolvedLocale])

  // Hydrate latest release feed from ossacc.itssx.com/releases/agent_deck/update-windows-amd64.json
  useEffect(() => {
    const controller = new AbortController()
    setReleaseState({ status: 'loading' })
    fetchLatestReleaseManifest(controller.signal).then((result) => {
      if (!controller.signal.aborted) {
        setReleaseState(result)
      }
    })
    return () => controller.abort()
  }, [reloadNonce])

  // Keep browser tab title synchronized with latest published version and locale
  useEffect(() => {
    const suffix = copy.brandSub
    document.title = displayVersion ? `AgentDeck v${displayVersion} — ${suffix}` : `AgentDeck — ${suffix}`
  }, [displayVersion, copy.brandSub])

  const handleOpenIn3DDisplay = (screenId: DisplayScreenId) => {
    stageCommandRef.current?.showDisplayScreen(screenId)
  }

  const handleQuickToggleLightDark = () => {
    setAppearance(resolvedTheme === 'dark' ? 'light' : 'dark')
  }

  return (
    <div className="min-h-screen overflow-x-clip bg-[var(--bg-void)] text-[var(--text-primary)]">
      <NavHeader
        localeCode={resolvedLocale}
        languagePref={languagePref}
        copy={copy}
        appearance={appearance}
        themePreset={themePreset}
        version={displayVersion}
        onChangeAppearance={setAppearance}
        onChangePreset={setThemePreset}
        onChangeLanguage={setLanguagePref}
        onEnterPure3D={() => stageCommandRef.current?.enterPureMode()}
      />

      <main>
        <HeroStage
          localeCode={resolvedLocale}
          copy={copy}
          theme={resolvedTheme}
          themePreset={themePreset}
          version={displayVersion}
          onToggleTheme={handleQuickToggleLightDark}
          commandRef={stageCommandRef}
        />

        <DesktopShowcase
          localeCode={resolvedLocale}
          copy={copy}
          onOpenIn3DDisplay={handleOpenIn3DDisplay}
        />

        <FeatureBento localeCode={resolvedLocale} copy={copy} />

        <StorageEngineBand
          localeCode={resolvedLocale}
          copy={copy}
          onInspectWaferIn3D={(waferIdx) => stageCommandRef.current?.focusStorageWafer(waferIdx)}
        />

        <EcosystemWall localeCode={resolvedLocale} copy={copy} />

        <ArchitectureRings localeCode={resolvedLocale} copy={copy} />

        <DownloadSection
          localeCode={resolvedLocale}
          copy={copy}
          releaseState={releaseState}
          onRetryManifest={() => setReloadNonce((n) => n + 1)}
        />
      </main>

      <SiteFooter copy={copy} version={displayVersion} />
    </div>
  )
}
