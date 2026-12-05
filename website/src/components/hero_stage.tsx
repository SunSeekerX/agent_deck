import {
  Camera,
  Check,
  Cpu,
  Download,
  Eye,
  EyeOff,
  Layers,
  Maximize2,
  Minimize2,
  MousePointerClick,
  X,
  ZoomIn,
  ZoomOut,
} from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { toZhHant, type AppLocaleCode, type SiteCopyShape } from '../data/locales_16'
import { getSectionUiExtras } from '../data/locale_ui_extras'
import { applyVersionText } from '../data/release_info'
import { getThemePreset, type ThemePresetId } from '../data/theme_presets'
import { DeckStageEngine } from '../scene/deck_stage_engine'
import {
  HOTSPOT_DEFINITIONS,
  type CameraPresetId,
  type DisplayScreenId,
  type EngineTelemetry,
  type MaterialModeId,
  type ProjectedHotspot,
  type SiteTheme,
} from '../scene/types'
import { ShowroomControls } from './showroom_controls'

export interface StageCommandHandle {
  focusStorageWafer: (waferIdx: number) => void
  selectPreset: (preset: CameraPresetId) => void
  showDisplayScreen: (screenId: DisplayScreenId) => void
  enterPureMode: () => void
}

interface HeroStageProps {
  localeCode: AppLocaleCode
  copy: SiteCopyShape
  theme: SiteTheme
  themePreset: ThemePresetId
  version: string | null
  onToggleTheme: () => void
  commandRef: React.MutableRefObject<StageCommandHandle | null>
}

export function HeroStage({
  localeCode,
  copy,
  theme,
  themePreset,
  version,
  onToggleTheme,
  commandRef,
}: HeroStageProps) {
  const mountRef = useRef<HTMLDivElement | null>(null)
  const engineRef = useRef<DeckStageEngine | null>(null)

  const [preset, setPreset] = useState<CameraPresetId>('overview')
  const [materialMode, setMaterialMode] = useState<MaterialModeId>('obsidian')
  const [explode, setExplode] = useState<number>(0.08)
  const [timeScale, setTimeScale] = useState<number>(1.0)
  const [autoRotate, setAutoRotate] = useState<boolean>(true)
  const [showHotspots, setShowHotspots] = useState<boolean>(true)
  const [pureMode, setPureMode] = useState<boolean>(false)
  const [hudHidden, setHudHidden] = useState<boolean>(false)
  const [isBrowserFs, setIsBrowserFs] = useState<boolean>(false)
  const [snapshotToast, setSnapshotToast] = useState<boolean>(false)
  const [displayScreen, setDisplayScreen] = useState<DisplayScreenId>(
    theme === 'light' ? 'agents_light' : 'agents_dark'
  )
  const [activeHotspotId, setActiveHotspotId] = useState<string | null>(null)
  const [projectedHotspots, setProjectedHotspots] = useState<ProjectedHotspot[]>([])
  const [telemetry, setTelemetry] = useState<EngineTelemetry>({
    fps: 60,
    triangles: 0,
    drawCalls: 0,
    rendererLabel: 'WebGL2 ACES PBR',
    webglSupported: true,
  })

  const extras = getSectionUiExtras(localeCode)
  const formatMetricValue = (val: string) => (localeCode === 'zh-Hant' ? toZhHant(val) : val)

  // Mount Three.js engine once
  useEffect(() => {
    const el = mountRef.current
    if (!el) return

    const engine = new DeckStageEngine(el, theme, {
      onTelemetry: (snap) => setTelemetry(snap),
      onHotspots: (pins) => setProjectedHotspots(pins),
    })
    engineRef.current = engine

    // Immediately sync saved 17-theme palette & default Home screen capture
    const spec = getThemePreset(themePreset)
    const pal = theme === 'light' ? spec.light : spec.dark
    engine.setThemePalette(theme, spec.gl.primary, spec.gl.secondary, pal.void)
    engine.setDisplayScreen(theme === 'light' ? 'agents_light' : 'agents_dark')

    return () => {
      engine.dispose()
      engineRef.current = null
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // Sync theme + 17-theme palette live to 3D studio lighting, rig accents & default home display
  useEffect(() => {
    const spec = getThemePreset(themePreset)
    const pal = theme === 'light' ? spec.light : spec.dark
    engineRef.current?.setThemePalette(theme, spec.gl.primary, spec.gl.secondary, pal.void)
  }, [theme, themePreset])

  useEffect(() => {
    const nextScreen: DisplayScreenId = theme === 'light' ? 'agents_light' : 'agents_dark'
    setDisplayScreen(nextScreen)
    engineRef.current?.setDisplayScreen(nextScreen)
  }, [theme])

  // Sync Pure 3D Studio mode
  useEffect(() => {
    engineRef.current?.setPureMode(pureMode)
    if (pureMode) {
      document.body.style.overflow = 'hidden'
    } else {
      document.body.style.overflow = ''
      setHudHidden(false)
      if (document.fullscreenElement) {
        document.exitFullscreen().catch(() => {})
      }
    }
    return () => {
      document.body.style.overflow = ''
    }
  }, [pureMode])

  useEffect(() => {
    const onFsChange = () => setIsBrowserFs(Boolean(document.fullscreenElement))
    document.addEventListener('fullscreenchange', onFsChange)
    return () => document.removeEventListener('fullscreenchange', onFsChange)
  }, [])

  useEffect(() => {
    const onKeyDown = (ev: KeyboardEvent) => {
      const target = ev.target as HTMLElement | null
      if (target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.isContentEditable)) {
        return
      }
      if (ev.key === 'Escape' && pureMode) {
        setPureMode(false)
      } else if ((ev.key === 'h' || ev.key === 'H') && pureMode) {
        setHudHidden((prev) => !prev)
      } else if ((ev.key === 'f' || ev.key === 'F') && !ev.ctrlKey && !ev.metaKey && !ev.altKey) {
        setPureMode((prev) => !prev)
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [pureMode])

  const handleSelectPreset = (next: CameraPresetId) => {
    setPreset(next)
    engineRef.current?.setFocusedWafer(null)
    const syncedExplode = engineRef.current?.setPreset(next)
    if (typeof syncedExplode === 'number') {
      setExplode(syncedExplode)
    } else if (next === 'storage') {
      setExplode(0.86)
    } else if (next === 'overview') {
      setExplode(0.08)
    } else if (next === 'workstation') {
      setExplode(0.12)
    }
  }

  const handleSelectMaterial = (next: MaterialModeId) => {
    setMaterialMode(next)
    engineRef.current?.setMaterialMode(next)
  }

  const handleChangeExplode = (val: number) => {
    setExplode(val)
    engineRef.current?.setExplode(val)
  }

  const handleChangeTimeScale = (val: number) => {
    setTimeScale(val)
    engineRef.current?.setTimeScale(val)
  }

  const handleToggleAutoRotate = () => {
    setAutoRotate((prev) => {
      const next = !prev
      engineRef.current?.setAutoRotate(next)
      return next
    })
  }

  const handleSelectScreen = (screen: DisplayScreenId) => {
    setDisplayScreen(screen)
    engineRef.current?.setDisplayScreen(screen)
    if (preset !== 'workstation') {
      setPreset('workstation')
      const syncedExplode = engineRef.current?.setPreset('workstation')
      setExplode(typeof syncedExplode === 'number' ? syncedExplode : 0.12)
    }
  }

  const handleReset = () => {
    setActiveHotspotId(null)
    setPreset('overview')
    setMaterialMode('obsidian')
    setExplode(0.08)
    setTimeScale(1.0)
    engineRef.current?.setTimeScale(1.0)
    engineRef.current?.setMaterialMode('obsidian')
    engineRef.current?.resetView()
  }

  const handleClickHotspot = (hotspotId: string) => {
    const def = HOTSPOT_DEFINITIONS.find((h) => h.id === hotspotId)
    if (!def) return
    setActiveHotspotId(hotspotId)
    setPreset(def.preset)
    const syncedExplode = engineRef.current?.setPreset(def.preset)
    if (typeof def.waferIndex === 'number') {
      setExplode(0.88)
      engineRef.current?.setExplode(0.88)
    } else if (typeof syncedExplode === 'number') {
      setExplode(syncedExplode)
    }
  }

  const handleToggleBrowserFullscreen = () => {
    if (document.fullscreenElement) {
      document.exitFullscreen().catch(() => {})
    } else {
      document.documentElement.requestFullscreen?.().catch(() => {})
    }
  }

  const handleExportSnapshot = () => {
    const dataUrl = engineRef.current?.captureSnapshot()
    if (!dataUrl) return
    const link = document.createElement('a')
    link.href = dataUrl
    link.download = version ? `agentdeck_nexus_3d_v${version}.png` : 'agentdeck_nexus_3d.png'
    document.body.appendChild(link)
    link.click()
    document.body.removeChild(link)
    setSnapshotToast(true)
    window.setTimeout(() => setSnapshotToast(false), 1800)
  }

  useEffect(() => {
    commandRef.current = {
      focusStorageWafer: (waferIdx: number) => {
        setPreset('storage')
        setExplode(0.92)
        setActiveHotspotId('storage_stack')
        engineRef.current?.setFocusedWafer(waferIdx)
        document.getElementById('stage')?.scrollIntoView({ behavior: 'smooth', block: 'start' })
      },
      selectPreset: (p: CameraPresetId) => {
        handleSelectPreset(p)
        document.getElementById('stage')?.scrollIntoView({ behavior: 'smooth', block: 'start' })
      },
      showDisplayScreen: (screenId: DisplayScreenId) => {
        handleSelectScreen(screenId)
        setActiveHotspotId('gpu_display')
        document.getElementById('stage')?.scrollIntoView({ behavior: 'smooth', block: 'start' })
      },
      enterPureMode: () => {
        setPureMode(true)
      },
    }
  })

  const activeHotspot = HOTSPOT_DEFINITIONS.find((h) => h.id === activeHotspotId) || null
  const activePresetSpec = getThemePreset(themePreset)
  const scrimHex = theme === 'light' ? activePresetSpec.light.void : activePresetSpec.dark.void

  return (
    <section id="stage" className="relative overflow-hidden">
      <div className="ambient-halo-dark pointer-events-none absolute inset-x-0 top-0 h-[680px]" />

      {/* Full-Bleed 100% Width Hero 3D Stage */}
      <div
        className={
          pureMode
            ? 'fixed inset-0 z-[100] flex h-screen w-screen flex-col bg-[var(--bg-void)]'
            : 'relative w-full border-b border-[var(--border-subtle)] bg-[var(--bg-surface)] pt-16'
        }
      >
        {/* Mobile Editorial Copy above 3D canvas */}
        {!pureMode && (
          <div className="border-b border-[var(--border-subtle)] px-5 pt-7 pb-6 sm:px-8 lg:hidden">
            <div className="inline-flex items-center gap-2 rounded-full border border-[var(--border-hover)] bg-[var(--bg-glass)] px-3 py-1">
              <span className="h-2 w-2 rounded-full bg-emerald-400 shadow-[0_0_8px_#10b981]" />
              <span className="font-mono-tech text-[10.5px] font-bold tracking-wide text-[var(--accent-cyan)]">
                {applyVersionText(copy.hero.eyebrow, version)}
              </span>
            </div>

            <h1 className="mt-4 text-[30px] leading-[1.15] font-extrabold tracking-tight text-[var(--text-primary)] sm:text-[38px]">
              <span className="block">{copy.hero.titleLine1}</span>
              <span className="text-brand-gradient mt-1 block">{copy.hero.titleLine2}</span>
            </h1>

            <p className="mt-3 text-[13.5px] leading-relaxed text-[var(--text-secondary)]">
              {copy.hero.subtitle}
            </p>

            <div className="mt-5 flex flex-wrap items-center gap-2.5">
              <a
                href="#download"
                className="btn-brand inline-flex h-10 items-center gap-2 rounded-xl px-4 text-[13.5px] font-bold"
              >
                <Download className="h-4 w-4" />
                <span>{applyVersionText(copy.actions.downloadNow, version)}</span>
              </a>

              <button
                type="button"
                onClick={() => setPureMode(true)}
                className="glass-panel-strong inline-flex h-10 items-center gap-2 rounded-xl border border-[var(--border-hover)] px-3.5 text-[13.5px] font-bold text-[var(--accent-cyan)]"
              >
                <Maximize2 className="h-4 w-4" />
                <span>{copy.actions.enterPureMode}</span>
              </button>

              <button
                type="button"
                onClick={() => {
                  handleSelectPreset('storage')
                  setActiveHotspotId('storage_stack')
                }}
                className="glass-panel-strong inline-flex h-10 items-center gap-2 rounded-xl border border-[var(--border-subtle)] px-3.5 text-[13.5px] font-bold text-[var(--text-primary)]"
              >
                <Layers className="h-4 w-4 text-[var(--accent-cyan)]" />
                <span>{copy.actions.enterExplode}</span>
              </button>
            </div>
          </div>
        )}

        {/* Full-Bleed Interactive WebGL Viewport (explicitly LTR so 3D projected coordinates stay exact in Arabic RTL) */}
        <div
          dir="ltr"
          className={
            pureMode
              ? 'relative flex-1 w-full overflow-hidden'
              : 'relative h-[440px] w-full overflow-hidden sm:h-[540px] lg:h-[calc(100vh-176px)] lg:min-h-[640px] lg:max-h-[920px]'
          }
        >
          <div ref={mountRef} className="absolute inset-0 h-full w-full" />

          {!telemetry.webglSupported && (
            <div className="absolute inset-0 flex flex-col items-center justify-center bg-[var(--bg-surface)] p-8 text-center">
              <img
                src={theme === 'light' ? './previews/agents_light.webp' : './previews/agents_dark.webp'}
                alt="AgentDeck Preview"
                className="max-h-[420px] rounded-2xl border border-[var(--border-subtle)] shadow-2xl"
              />
            </div>
          )}

          {/* Desktop Left Editorial Gradient Scrim */}
          {!pureMode && (
            <div
              className="pointer-events-none absolute inset-y-0 left-0 hidden lg:block lg:w-[44%]"
              style={{
                background: `linear-gradient(90deg, ${scrimHex}eb 0%, ${scrimHex}9e 58%, transparent 100%)`,
              }}
            />
          )}

          {/* PURE 3D STUDIO TOP HUD */}
          {pureMode && !hudHidden && (
            <div className="pointer-events-none absolute inset-x-0 top-0 z-30 flex flex-wrap items-start justify-between gap-3 p-4 sm:p-6">
              <div className="pointer-events-auto glass-panel-strong flex flex-wrap items-center gap-3 rounded-2xl px-4 py-2.5 shadow-xl">
                <img src="./brand_nexus.svg" alt="AgentDeck" width={26} height={26} className="h-6 w-6 rounded-md" />
                <div>
                  <div className="flex items-center gap-2">
                    <span className="text-[13.5px] font-extrabold text-[var(--text-primary)]">
                      {copy.hero.pureStudioTitle}
                    </span>
                    <span className="font-mono-tech rounded bg-[var(--bg-pill)] px-1.5 py-0.5 text-[10.5px] font-bold text-[var(--accent-cyan)]">
                      {telemetry.fps} FPS
                    </span>
                  </div>
                  <div className="mt-0.5 text-[11px] font-medium text-[var(--text-secondary)]">
                    {copy.hero.pureStudioHint}
                  </div>
                </div>
              </div>

              <div className="pointer-events-auto flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  onClick={handleExportSnapshot}
                  className="glass-panel-strong inline-flex h-10 items-center gap-1.5 rounded-xl border border-[var(--border-subtle)] px-3 text-[12px] font-bold text-[var(--text-primary)] transition-colors hover:border-[var(--border-hover)] hover:text-[var(--accent-cyan)]"
                >
                  {snapshotToast ? (
                    <Check className="h-4 w-4 text-emerald-400" />
                  ) : (
                    <Camera className="h-4 w-4 text-[var(--accent-cyan)]" />
                  )}
                  <span>{snapshotToast ? copy.actions.snapshotSaved : copy.actions.exportSnapshot}</span>
                </button>

                <button
                  type="button"
                  onClick={handleToggleBrowserFullscreen}
                  className="glass-panel-strong hidden h-10 items-center gap-1.5 rounded-xl border border-[var(--border-subtle)] px-3 text-[12px] font-bold text-[var(--text-primary)] transition-colors hover:border-[var(--border-hover)] sm:inline-flex"
                >
                  {isBrowserFs ? <Minimize2 className="h-4 w-4" /> : <Maximize2 className="h-4 w-4 text-[var(--accent-cyan)]" />}
                  <span>{isBrowserFs ? copy.actions.exitBrowserFullscreen : copy.actions.browserFullscreen}</span>
                </button>

                <button
                  type="button"
                  onClick={() => setHudHidden(true)}
                  className="glass-panel-strong inline-flex h-10 items-center gap-1.5 rounded-xl border border-[var(--border-subtle)] px-3 text-[12px] font-bold text-[var(--text-primary)] transition-colors hover:border-[var(--border-hover)]"
                >
                  <EyeOff className="h-4 w-4" />
                  <span>{copy.actions.hideHud}</span>
                </button>

                <button
                  type="button"
                  onClick={() => setPureMode(false)}
                  className="btn-brand inline-flex h-10 items-center gap-1.5 rounded-xl px-3.5 text-[12px] font-bold"
                >
                  <X className="h-4 w-4" />
                  <span>{copy.actions.exitPureMode}</span>
                </button>
              </div>
            </div>
          )}

          {/* PURE 3D HUD-HIDDEN RECOVERY PILL */}
          {pureMode && hudHidden && (
            <div className="absolute right-5 bottom-5 z-30 flex items-center gap-2 opacity-60 transition-opacity hover:opacity-100">
              <button
                type="button"
                onClick={() => setHudHidden(false)}
                className="glass-panel-strong inline-flex h-9 items-center gap-1.5 rounded-xl border border-[var(--border-hover)] px-3 text-[12px] font-bold text-[var(--text-primary)]"
              >
                <Eye className="h-3.5 w-3.5 text-[var(--accent-cyan)]" />
                <span>{copy.actions.showHud}</span>
              </button>
              <button
                type="button"
                onClick={() => setPureMode(false)}
                className="glass-panel-strong inline-flex h-9 items-center gap-1.5 rounded-xl border border-[var(--border-subtle)] px-3 text-[12px] font-bold text-[var(--text-primary)]"
              >
                <X className="h-3.5 w-3.5" />
                <span>{copy.actions.exitPureMode}</span>
              </button>
            </div>
          )}

          {/* LANDING MODE TOP-RIGHT TELEMETRY, ZOOM & PURE STUDIO TRIGGER */}
          {!pureMode && (
            <div className="absolute top-4 right-4 z-20 flex flex-wrap items-center justify-end gap-2 sm:right-6 xl:right-10">
              <div className="glass-panel hidden items-center gap-2.5 rounded-xl px-3 py-1.5 text-[11px] font-semibold text-[var(--text-secondary)] md:flex">
                <span className="inline-flex items-center gap-1.5 text-[var(--accent-emerald)]">
                  <span className="h-2 w-2 rounded-full bg-emerald-400" />
                  <span className="font-mono-tech">{telemetry.fps} FPS</span>
                </span>
                <span className="opacity-30">|</span>
                <span className="font-mono-tech">{telemetry.rendererLabel}</span>
                {telemetry.triangles > 0 && (
                  <>
                    <span className="opacity-30">|</span>
                    <span className="font-mono-tech">
                      {(telemetry.triangles / 1000).toFixed(1)}K tris
                    </span>
                  </>
                )}
              </div>

              <div className="glass-panel flex items-center gap-1 rounded-xl p-1">
                <button
                  type="button"
                  onClick={() => engineRef.current?.zoomBy(-0.9)}
                  className="inline-flex items-center gap-1 rounded-lg px-2 py-1 text-[11px] font-semibold text-[var(--text-primary)] transition-colors hover:bg-[var(--bg-pill)]"
                >
                  <ZoomIn className="h-3.5 w-3.5 text-[var(--accent-cyan)]" />
                  <span>{copy.actions.zoomIn}</span>
                </button>
                <button
                  type="button"
                  onClick={() => engineRef.current?.zoomBy(0.9)}
                  className="inline-flex items-center gap-1 rounded-lg px-2 py-1 text-[11px] font-semibold text-[var(--text-primary)] transition-colors hover:bg-[var(--bg-pill)]"
                >
                  <ZoomOut className="h-3.5 w-3.5 text-[var(--accent-cyan)]" />
                  <span>{copy.actions.zoomOut}</span>
                </button>
                <button
                  type="button"
                  onClick={() => setPureMode(true)}
                  className="inline-flex items-center gap-1 rounded-lg bg-[var(--bg-elevated)] px-2.5 py-1 text-[11px] font-bold text-[var(--accent-cyan)] ring-1 ring-[var(--border-hover)] transition-colors hover:ring-[var(--border-active)]"
                >
                  <Maximize2 className="h-3.5 w-3.5" />
                  <span>{copy.actions.enterPureMode}</span>
                </button>
              </div>
            </div>
          )}

          {/* 3D Projected Interactive Spatial Hotspots */}
          {showHotspots &&
            !hudHidden &&
            telemetry.webglSupported &&
            projectedHotspots.map((pin) => {
              if (!pin.visible) return null
              if (preset === 'workstation' && pin.id !== 'gpu_display') return null
              const def = HOTSPOT_DEFINITIONS.find((h) => h.id === pin.id)
              if (!def) return null
              const isSelected = activeHotspotId === pin.id
              return (
                <button
                  key={pin.id}
                  type="button"
                  onClick={() => handleClickHotspot(pin.id)}
                  style={{
                    transform: `translate3d(${pin.x}px, ${pin.y}px, 0) translate(-50%, -50%)`,
                  }}
                  className={`group absolute top-0 left-0 z-10 flex items-center gap-2 rounded-full border px-2.5 py-1 text-[11px] font-bold shadow-lg transition-colors will-change-transform ${
                    isSelected
                      ? 'btn-brand border-transparent'
                      : 'glass-panel-strong border-[var(--border-hover)] text-[var(--text-primary)] hover:border-[var(--border-active)]'
                  }`}
                >
                  <span className="relative flex h-2.5 w-2.5">
                    <span
                      className="hotspot-pulse absolute inline-flex h-full w-full rounded-full opacity-75"
                      style={{ backgroundColor: 'var(--accent-cyan)' }}
                    />
                    <span
                      className="relative inline-flex h-2.5 w-2.5 rounded-full"
                      style={{ backgroundColor: isSelected ? '#ffffff' : 'var(--accent-cyan)' }}
                    />
                  </span>
                  <span className="whitespace-nowrap">
                    {extras.hotspots[def.id as keyof typeof extras.hotspots]?.label ?? def.labelEn}
                  </span>
                </button>
              )
            })}

          {/* Desktop Left Hero Editorial Overlay */}
          {!pureMode && (
            <div
              dir={localeCode === 'ar' ? 'rtl' : 'ltr'}
              className="pointer-events-none relative z-20 mx-auto hidden h-full max-w-[1760px] px-8 lg:flex xl:px-12"
            >
              <div className="flex h-full max-w-[540px] flex-col justify-between py-10">
                <div className="pointer-events-auto mt-3">
                  <div className="inline-flex items-center gap-2 rounded-full border border-[var(--border-hover)] bg-[var(--bg-glass)] px-3.5 py-1.5 backdrop-blur-md">
                    <span className="h-2 w-2 rounded-full bg-emerald-400 shadow-[0_0_8px_#10b981]" />
                    <span className="font-mono-tech text-[11px] font-bold tracking-wide text-[var(--accent-cyan)]">
                      {applyVersionText(copy.hero.eyebrow, version)}
                    </span>
                  </div>

                  <h1 className="mt-5 text-[46px] leading-[1.12] font-extrabold tracking-tight text-[var(--text-primary)] xl:text-[52px]">
                    <span className="block">{copy.hero.titleLine1}</span>
                    <span className="text-brand-gradient mt-1.5 block">{copy.hero.titleLine2}</span>
                  </h1>

                  <p className="mt-4 max-w-[485px] text-[15px] leading-relaxed text-[var(--text-secondary)]">
                    {copy.hero.subtitle}
                  </p>

                  <div className="mt-7 flex flex-wrap items-center gap-3">
                    <a
                      href="#download"
                      className="btn-brand inline-flex h-11 items-center gap-2 rounded-xl px-5 text-[14px] font-bold hover:translate-y-[-1px]"
                    >
                      <Download className="h-4 w-4" />
                      <span>{applyVersionText(copy.actions.downloadNow, version)}</span>
                    </a>

                    <button
                      type="button"
                      onClick={() => setPureMode(true)}
                      className="glass-panel-strong inline-flex h-11 items-center gap-2 rounded-xl border border-[var(--border-active)] px-4 text-[14px] font-bold text-[var(--accent-cyan)] transition-all hover:bg-[var(--bg-elevated)]"
                    >
                      <Maximize2 className="h-4 w-4" />
                      <span>{copy.actions.enterPureMode}</span>
                    </button>

                    <button
                      type="button"
                      onClick={() => {
                        handleSelectPreset('storage')
                        setActiveHotspotId('storage_stack')
                      }}
                      className="glass-panel-strong inline-flex h-11 items-center gap-2 rounded-xl border border-[var(--border-subtle)] px-4 text-[14px] font-bold text-[var(--text-primary)] transition-all hover:border-[var(--border-hover)]"
                    >
                      <Layers className="h-4 w-4 text-[var(--accent-cyan)]" />
                      <span>{copy.actions.enterExplode}</span>
                    </button>
                  </div>
                </div>

                <div className="pointer-events-auto inline-flex items-center gap-2 text-[12px] font-medium text-[var(--text-secondary)]">
                  <MousePointerClick className="h-4 w-4 text-[var(--accent-cyan)]" />
                  <span>{copy.hero.dragHint}</span>
                </div>
              </div>
            </div>
          )}

          {/* Right Floating Component Inspection Card */}
          {activeHotspot && !hudHidden && (
            <div
              dir={localeCode === 'ar' ? 'rtl' : 'ltr'}
              className={`glass-panel-strong absolute right-4 z-30 w-[calc(100%-2rem)] max-w-[360px] rounded-2xl border border-[var(--border-active)] p-4 shadow-2xl sm:right-6 xl:right-10 ${
                pureMode ? 'bottom-36' : 'bottom-4'
              }`}
            >
              <div className="flex items-start justify-between gap-2">
                <div>
                  <span className="font-mono-tech inline-flex items-center gap-1.5 rounded-md bg-[var(--bg-pill)] px-2 py-0.5 text-[11px] font-bold text-[var(--accent-cyan)]">
                    <Cpu className="h-3 w-3" />
                    {activeHotspot.badgeEn}
                  </span>
                  <h3 className="mt-2 text-[16px] font-extrabold text-[var(--text-primary)]">
                    {extras.hotspots[activeHotspot.id as keyof typeof extras.hotspots]?.title ?? activeHotspot.titleEn}
                  </h3>
                </div>
                <button
                  type="button"
                  onClick={() => setActiveHotspotId(null)}
                  aria-label="Close inspector"
                  className="rounded-lg p-1 text-[var(--text-secondary)] hover:bg-[var(--bg-pill)] hover:text-[var(--text-primary)]"
                >
                  <X className="h-4 w-4" />
                </button>
              </div>

              <p className="mt-2 text-[12.5px] leading-relaxed text-[var(--text-secondary)]">
                {extras.hotspots[activeHotspot.id as keyof typeof extras.hotspots]?.desc ?? activeHotspot.descEn}
              </p>

              <div className="mt-3 grid grid-cols-3 gap-2 border-t border-[var(--border-subtle)] pt-3">
                {activeHotspot.metrics.map((m, mIdx) => {
                  const locHotspot = extras.hotspots[activeHotspot.id as keyof typeof extras.hotspots]
                  return (
                    <div key={m.labelEn} className="rounded-xl bg-[var(--bg-pill)] px-2 py-1.5">
                      <div className="font-mono-tech text-[12px] font-extrabold text-[var(--accent-cyan)]">
                        {formatMetricValue(m.value)}
                      </div>
                      <div className="mt-0.5 text-[10px] font-medium text-[var(--text-secondary)]">
                        {locHotspot?.metrics[mIdx] ?? m.labelEn}
                      </div>
                    </div>
                  )
                })}
              </div>
            </div>
          )}

          {/* PURE MODE FLOATING BOTTOM STUDIO DOCK */}
          {pureMode && !hudHidden && (
            <div className="pointer-events-none absolute inset-x-0 bottom-4 z-30 px-4 sm:px-6 xl:px-10">
              <div className="pointer-events-auto mx-auto max-w-[1640px]">
                <ShowroomControls
                  localeCode={localeCode}
                  copy={copy}
                  theme={theme}
                  pureMode
                  preset={preset}
                  materialMode={materialMode}
                  explode={explode}
                  timeScale={timeScale}
                  autoRotate={autoRotate}
                  showHotspots={showHotspots}
                  displayScreen={displayScreen}
                  onSelectPreset={handleSelectPreset}
                  onSelectMaterial={handleSelectMaterial}
                  onChangeExplode={handleChangeExplode}
                  onChangeTimeScale={handleChangeTimeScale}
                  onToggleTheme={onToggleTheme}
                  onToggleAutoRotate={handleToggleAutoRotate}
                  onToggleHotspots={() => setShowHotspots((v) => !v)}
                  onSelectScreen={handleSelectScreen}
                  onReset={handleReset}
                />
              </div>
            </div>
          )}
        </div>

        {/* Landing Mode Bottom Full-Width Control Bar */}
        {!pureMode && (
          <div className="border-t border-[var(--border-subtle)] bg-[var(--bg-void)]/70 px-4 py-3.5 sm:px-6 xl:px-10">
            <div className="mx-auto max-w-[1760px]">
              <ShowroomControls
                localeCode={localeCode}
                copy={copy}
                theme={theme}
                preset={preset}
                materialMode={materialMode}
                explode={explode}
                autoRotate={autoRotate}
                showHotspots={showHotspots}
                displayScreen={displayScreen}
                onSelectPreset={handleSelectPreset}
                onSelectMaterial={handleSelectMaterial}
                onChangeExplode={handleChangeExplode}
                onToggleAutoRotate={handleToggleAutoRotate}
                onToggleHotspots={() => setShowHotspots((v) => !v)}
                onSelectScreen={handleSelectScreen}
                onReset={handleReset}
              />
            </div>
          </div>
        )}
      </div>

      {/* Verified Engineering KPI Strip */}
      <div className="mx-auto mt-6 max-w-[1760px] px-5 sm:px-8 xl:px-12">
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
          {copy.hero.kpiStrip.map((item) => (
            <div key={item.label} className="deck-card rounded-2xl px-4 py-3.5 text-left">
              <div className="font-mono-tech text-[22px] font-extrabold tracking-tight text-[var(--accent-cyan)]">
                {item.value}
              </div>
              <div className="mt-0.5 text-[12px] font-semibold text-[var(--text-secondary)]">
                {item.label}
              </div>
            </div>
          ))}
        </div>
      </div>
    </section>
  )
}
