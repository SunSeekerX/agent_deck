import {
  Box,
  Check,
  ChevronDown,
  Download,
  Globe,
  Menu,
  Monitor,
  Moon,
  Palette,
  Sun,
  X,
} from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import {
  APP_LOCALES,
  APP_LOCALE_MAP,
  type AppLocaleCode,
  type LanguagePreference,
  type SiteCopyShape,
} from '../data/locales_16'
import { applyVersionText, GITHUB_REPO_URL } from '../data/release_info'
import { GitHubMark } from './github_mark'
import { getLocaleDetails } from '../data/locale_details'
import { LOCALE_LOAD_LABELS } from '../data/locale_load_labels'
import {
  getThemePreset,
  THEME_PRESETS,
  type AppearanceMode,
  type ThemeGroupId,
  type ThemePresetId,
} from '../data/theme_presets'

interface NavHeaderProps {
  localeCode: AppLocaleCode
  languagePref: LanguagePreference
  copy: SiteCopyShape
  appearance: AppearanceMode
  themePreset: ThemePresetId
  version: string | null
  onChangeAppearance: (mode: AppearanceMode) => void
  onChangePreset: (preset: ThemePresetId) => void
  onChangeLanguage: (lang: LanguagePreference) => Promise<boolean>
  languageLoading: boolean
  languageLoadFailed: boolean
  onEnterPure3D: () => void
}

const THEME_GROUPS: ThemeGroupId[] = ['modern', 'guofeng', 'classic']

export function NavHeader({
  localeCode,
  languagePref,
  copy,
  appearance,
  themePreset,
  version,
  onChangeAppearance,
  onChangePreset,
  onChangeLanguage,
  languageLoading,
  languageLoadFailed,
  onEnterPure3D,
}: NavHeaderProps) {
  const [mobileOpen, setMobileOpen] = useState(false)
  const [openMenu, setOpenMenu] = useState<'none' | 'theme' | 'lang'>('none')
  const menuHostRef = useRef<HTMLDivElement | null>(null)

  const activePresetSpec = getThemePreset(themePreset)
  const activeLocaleMeta = APP_LOCALE_MAP[localeCode]
  const details = getLocaleDetails(localeCode)

  useEffect(() => {
    const onPointerDown = (ev: MouseEvent) => {
      if (menuHostRef.current && !menuHostRef.current.contains(ev.target as Node)) {
        setOpenMenu('none')
      }
    }
    const onKeyDown = (ev: KeyboardEvent) => {
      if (ev.key === 'Escape') setOpenMenu('none')
    }
    document.addEventListener('mousedown', onPointerDown)
    window.addEventListener('keydown', onKeyDown)
    return () => {
      document.removeEventListener('mousedown', onPointerDown)
      window.removeEventListener('keydown', onKeyDown)
    }
  }, [])

  const navItems = [
    { href: '#stage', label: copy.nav.stage },
    { href: '#previews', label: copy.nav.previews },
    { href: '#features', label: copy.nav.features },
    { href: '#storage', label: copy.nav.storage },
    { href: '#ecosystem', label: copy.nav.ecosystem },
    { href: '#architecture', label: copy.nav.architecture },
  ]

  const groupTitle = (g: ThemeGroupId) => {
    if (g === 'modern') return copy.appearancePanel.modern
    if (g === 'guofeng') return copy.appearancePanel.guofeng
    return copy.appearancePanel.classic
  }

  return (
    <header className="fixed inset-x-0 top-0 z-50 px-3 pt-3 sm:px-6 xl:px-10">
      <div ref={menuHostRef} className="relative mx-auto max-w-[1760px]">
        <div className="glass-panel-strong flex h-14 items-center justify-between gap-1.5 rounded-2xl px-2.5 shadow-lg sm:gap-2 sm:px-4">
          {/* Brand identity (pure vector SVG) */}
          <a href="#stage" className="flex min-w-0 shrink items-center gap-2 transition-opacity hover:opacity-90 sm:gap-3">
            <img
              src="./brand_nexus.svg"
              alt="AgentDeck"
              width={32}
              height={32}
              className="h-7 w-7 shrink-0 rounded-lg shadow-sm sm:h-8 sm:w-8"
            />
            <div className="flex min-w-0 items-baseline gap-1.5 sm:gap-2">
              <span className="truncate text-[13.5px] font-extrabold tracking-tight text-[var(--text-primary)] sm:text-[15px]">
                AGENTDECK
              </span>
              {version && (
                <span className="font-mono-tech hidden rounded-md border border-[var(--border-hover)] bg-[var(--bg-pill)] px-1.5 py-0.5 text-[11px] font-semibold text-[var(--accent-cyan)] min-[420px]:inline-block">
                  v{version}
                </span>
              )}
            </div>
          </a>

          {/* Desktop links */}
          <nav className="hidden items-center gap-1 xl:flex" aria-label={details.accessibility.navigation}>
            {navItems.map((item) => (
              <a
                key={item.href}
                href={item.href}
                className="rounded-lg px-3 py-1.5 text-[13px] font-semibold text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-pill)] hover:text-[var(--text-primary)]"
              >
                {item.label}
              </a>
            ))}
          </nav>

          {/* Actions */}
          <div className="flex shrink-0 items-center gap-1 sm:gap-2">
            <button
              type="button"
              onClick={onEnterPure3D}
              className="hidden h-9 items-center gap-1.5 rounded-xl border border-[var(--border-hover)] bg-[var(--bg-pill)] px-3 text-[12px] font-bold text-[var(--accent-cyan)] transition-colors hover:border-[var(--border-active)] md:inline-flex"
            >
              <Box className="h-3.5 w-3.5" />
              <span>{copy.actions.enterPureMode}</span>
            </button>

            {/* 17-Theme & 3-Mode Appearance Picker Trigger */}
            <button
              type="button"
              onClick={() => setOpenMenu((m) => (m === 'theme' ? 'none' : 'theme'))}
              aria-expanded={openMenu === 'theme'}
              aria-label={copy.appearancePanel.buttonLabel}
              className={`inline-flex h-9 shrink-0 items-center gap-1 rounded-xl border px-2 text-[12px] font-semibold transition-colors sm:gap-1.5 sm:px-2.5 ${
                openMenu === 'theme'
                  ? 'border-[var(--border-active)] bg-[var(--bg-elevated)] text-[var(--accent-cyan)]'
                  : 'border-[var(--border-subtle)] bg-[var(--bg-pill)] text-[var(--text-primary)] hover:border-[var(--border-hover)]'
              }`}
            >
              <Palette className="h-3.5 w-3.5 shrink-0 text-[var(--accent-cyan)]" />
              <span className="hidden sm:inline">
                {details.themes[activePresetSpec.id]}
              </span>
              <span
                className="h-2.5 w-2.5 shrink-0 rounded-full ring-1 ring-white/30"
                style={{ backgroundColor: activePresetSpec.previewAccent }}
              />
              <ChevronDown className="hidden h-3 w-3 opacity-70 sm:block" />
            </button>

            {/* 16-Language Picker Trigger */}
            <button
              type="button"
              onClick={() => setOpenMenu((m) => (m === 'lang' ? 'none' : 'lang'))}
              aria-expanded={openMenu === 'lang'}
              aria-label={details.accessibility.language}
              data-action="language"
              aria-busy={languageLoading}
              className={`inline-flex h-9 shrink-0 items-center gap-1 rounded-xl border px-2 text-[12px] font-semibold transition-colors sm:gap-1.5 sm:px-2.5 ${
                openMenu === 'lang'
                  ? 'border-[var(--border-active)] bg-[var(--bg-elevated)] text-[var(--accent-cyan)]'
                  : 'border-[var(--border-subtle)] bg-[var(--bg-pill)] text-[var(--text-primary)] hover:border-[var(--border-hover)]'
              }`}
            >
              <Globe className="h-3.5 w-3.5 shrink-0 text-[var(--accent-cyan)]" />
              <span className="max-w-[54px] truncate sm:max-w-[82px]">{activeLocaleMeta.nativeName}</span>
              <ChevronDown className="hidden h-3 w-3 opacity-70 sm:block" />
            </button>

            <a
              href={GITHUB_REPO_URL}
              target="_blank"
              rel="noopener noreferrer"
              className="hidden h-9 shrink-0 items-center gap-1.5 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-pill)] px-2.5 text-[12px] font-semibold text-[var(--text-primary)] transition-colors hover:border-[var(--border-hover)] hover:text-[var(--accent-cyan)] lg:inline-flex"
            >
              <GitHubMark className="h-3.5 w-3.5 shrink-0" />
              <span>GitHub</span>
            </a>

            <a
              href="#download"
              className="btn-brand hidden h-9 items-center gap-1.5 rounded-xl px-3.5 text-[13px] font-bold sm:inline-flex"
            >
              <Download className="h-3.5 w-3.5" />
              <span>{applyVersionText(copy.nav.download, version)}</span>
            </a>

            <button
              type="button"
              onClick={() => {
                setOpenMenu('none')
                setMobileOpen((prev) => !prev)
              }}
              aria-label={details.accessibility.menu}
              data-action="menu"
              className="inline-flex h-9 shrink-0 items-center gap-1 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-pill)] px-2 text-[12px] font-semibold text-[var(--text-primary)] sm:px-2.5 xl:hidden"
            >
              {mobileOpen ? <X className="h-4 w-4 shrink-0" /> : <Menu className="h-4 w-4 shrink-0" />}
              <span>{copy.appearancePanel.menuLabel}</span>
            </button>
          </div>
        </div>

        {/* 17-Theme & 3-Mode Appearance Popover */}
        {openMenu === 'theme' && (
          <div className="glass-panel-strong absolute end-0 mt-2 w-[calc(100vw-1.5rem)] max-w-[440px] rounded-2xl border border-[var(--border-hover)] p-4 shadow-2xl">
            {/* Appearance mode 3-way switch */}
            <div className="grid grid-cols-3 gap-1.5 rounded-xl bg-[var(--bg-void)]/65 p-1">
              {(
                [
                  ['system', copy.appearancePanel.system, Monitor],
                  ['dark', copy.appearancePanel.dark, Moon],
                  ['light', copy.appearancePanel.light, Sun],
                ] as const
              ).map(([mode, label, Icon]) => {
                const active = appearance === mode
                return (
                  <button
                    key={mode}
                    type="button"
                    onClick={() => onChangeAppearance(mode)}
                    className={`inline-flex h-8 items-center justify-center gap-1.5 rounded-lg text-[12px] font-bold transition-all ${
                      active
                        ? 'btn-brand'
                        : 'text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                    }`}
                  >
                    <Icon className="h-3.5 w-3.5" />
                    <span>{label}</span>
                  </button>
                )
              })}
            </div>

            {/* 17 AgentDeck Themes grouped into Modern / Guofeng / Classic */}
            <div className="mt-3.5 max-h-[62vh] space-y-3 overflow-y-auto pr-1">
              {THEME_GROUPS.map((grp) => {
                const list = THEME_PRESETS.filter((p) => p.group === grp)
                return (
                  <div key={grp}>
                    <div className="mb-1.5 flex items-center justify-between text-[11px] font-bold tracking-wider text-[var(--text-muted)] uppercase">
                      <span>{groupTitle(grp)}</span>
                      <span className="font-mono-tech">{list.length}</span>
                    </div>
                    <div className="grid grid-cols-2 gap-1.5">
                      {list.map((p) => {
                        const active = themePreset === p.id
                        return (
                          <button
                            key={p.id}
                            type="button"
                            onClick={() => onChangePreset(p.id)}
                            className={`flex items-center justify-between rounded-xl border px-2.5 py-2 text-left transition-all ${
                              active
                                ? 'border-[var(--border-active)] bg-[var(--bg-elevated)] shadow-sm'
                                : 'border-[var(--border-subtle)] bg-[var(--bg-void)]/45 hover:border-[var(--border-hover)]'
                            }`}
                          >
                            <div className="flex min-w-0 items-center gap-2">
                              <span className="flex shrink-0 items-center -space-x-1">
                                <span
                                  className="h-3.5 w-3.5 rounded-full ring-1 ring-black/20"
                                  style={{ backgroundColor: p.previewBg }}
                                />
                                <span
                                  className="h-3.5 w-3.5 rounded-full ring-1 ring-black/20"
                                  style={{ backgroundColor: p.previewAccent }}
                                />
                              </span>
                              <span className="truncate text-[12px] font-bold text-[var(--text-primary)]">
                                {details.themes[p.id]}
                              </span>
                            </div>
                            {active && <Check className="h-3.5 w-3.5 shrink-0 text-[var(--accent-cyan)]" />}
                          </button>
                        )
                      })}
                    </div>
                  </div>
                )
              })}
            </div>

            <div className="mt-3 border-t border-[var(--border-subtle)] pt-2.5 text-[11px] text-[var(--text-muted)]">
              {copy.appearancePanel.syncHint}
            </div>
          </div>
        )}

        {/* 16-Language Native Picker Popover */}
        {openMenu === 'lang' && (
          <div className="glass-panel-strong absolute end-0 mt-2 w-[calc(100vw-1.5rem)] max-w-[390px] rounded-2xl border border-[var(--border-hover)] p-3.5 shadow-2xl">
            {languageLoadFailed && (
              <div role="alert" className="mb-3 text-sm text-[var(--text-primary)]">
                <p>{LOCALE_LOAD_LABELS[localeCode].error}</p>
                <button type="button" className="btn-brand mt-2 rounded-lg px-3 py-2" onClick={() => window.location.reload()}>
                  {LOCALE_LOAD_LABELS[localeCode].reload}
                </button>
              </div>
            )}
            <button
              type="button"
              onClick={async () => {
                if (await onChangeLanguage('auto')) setOpenMenu('none')
              }}
              className={`mb-2.5 flex w-full items-center justify-between rounded-xl border px-3 py-2 text-[12.5px] font-bold transition-colors ${
                languagePref === 'auto'
                  ? 'border-[var(--border-active)] bg-[var(--bg-elevated)] text-[var(--accent-cyan)]'
                  : 'border-[var(--border-subtle)] bg-[var(--bg-void)]/45 text-[var(--text-primary)] hover:border-[var(--border-hover)]'
              }`}
            >
              <span>{copy.appearancePanel.autoLang}</span>
              {languagePref === 'auto' && <Check className="h-3.5 w-3.5 text-[var(--accent-cyan)]" />}
            </button>

            <div className="grid max-h-[55vh] grid-cols-2 gap-1.5 overflow-y-auto pr-0.5">
              {APP_LOCALES.map((loc) => {
                const active = languagePref === loc.code
                return (
                  <button
                    key={loc.code}
                    type="button"
                    onClick={async () => {
                      if (await onChangeLanguage(loc.code)) setOpenMenu('none')
                    }}
                    className={`flex items-center justify-between rounded-xl border px-2.5 py-2 text-left transition-all ${
                      active
                        ? 'border-[var(--border-active)] bg-[var(--bg-elevated)] text-[var(--accent-cyan)]'
                        : 'border-[var(--border-subtle)] bg-[var(--bg-void)]/45 text-[var(--text-primary)] hover:border-[var(--border-hover)]'
                    }`}
                  >
                    <div className="min-w-0">
                      <div className="flex items-center gap-1.5 truncate text-[12.5px] font-bold">
                        <span>{loc.nativeName}</span>
                        {loc.dir === 'rtl' && (
                          <span className="font-mono-tech rounded bg-sky-500/15 px-1 text-[9.5px] font-bold text-[var(--accent-cyan)]">
                            RTL
                          </span>
                        )}
                      </div>
                      <div className="font-mono-tech truncate text-[10px] text-[var(--text-muted)]">
                        {loc.code}
                      </div>
                    </div>
                    {active && <Check className="h-3.5 w-3.5 shrink-0 text-[var(--accent-cyan)]" />}
                  </button>
                )
              })}
            </div>
          </div>
        )}

        {/* Mobile menu dropdown */}
        {mobileOpen && (
          <div className="glass-panel-strong mt-2 rounded-2xl p-3 shadow-xl xl:hidden">
            <div className="grid grid-cols-2 gap-1.5">
              {navItems.map((item) => (
                <a
                  key={item.href}
                  href={item.href}
                  onClick={() => setMobileOpen(false)}
                  className="rounded-xl px-3 py-2 text-[13px] font-semibold text-[var(--text-primary)] hover:bg-[var(--bg-pill)]"
                >
                  {item.label}
                </a>
              ))}
            </div>
            <div className="mt-2.5 grid grid-cols-2 gap-2">
              <button
                type="button"
                onClick={() => {
                  setMobileOpen(false)
                  onEnterPure3D()
                }}
                className="flex h-10 items-center justify-center gap-1.5 rounded-xl border border-[var(--border-hover)] bg-[var(--bg-pill)] text-[13px] font-bold text-[var(--accent-cyan)]"
              >
                <Box className="h-4 w-4" />
                <span>{copy.actions.enterPureMode}</span>
              </button>
              <a
                href="#download"
                onClick={() => setMobileOpen(false)}
                className="btn-brand flex h-10 items-center justify-center gap-1.5 rounded-xl text-[13px] font-bold"
              >
                <Download className="h-4 w-4" />
                <span>{applyVersionText(copy.nav.download, version)}</span>
              </a>
              <a
                href={GITHUB_REPO_URL}
                target="_blank"
                rel="noopener noreferrer"
                onClick={() => setMobileOpen(false)}
                className="col-span-2 flex h-10 items-center justify-center gap-1.5 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-pill)] text-[13px] font-bold text-[var(--text-primary)] transition-colors hover:border-[var(--border-hover)] hover:text-[var(--accent-cyan)]"
              >
                <GitHubMark className="h-4 w-4" />
                <span dir="ltr">GitHub · SunSeekerX/agent_deck</span>
              </a>
            </div>
          </div>
        )}
      </div>
    </header>
  )
}
