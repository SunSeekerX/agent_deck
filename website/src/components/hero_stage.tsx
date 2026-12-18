import {
  Camera,
  Check,
  ChevronDown,
  Cpu,
  Download,
  Eye,
  EyeOff,
  Layers,
  Maximize2,
  Minimize2,
  MousePointerClick,
  SlidersHorizontal,
  X,
  ZoomIn,
  ZoomOut,
} from 'lucide-react'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { AppLocaleCode, SiteCopyShape } from '../data/locales_16'
import { getLocaleDetails } from '../data/locale_details'
import { getSectionUiExtras } from '../data/locale_ui_extras'
import { applyVersionText } from '../data/release_info'
import { getThemePreset, type ThemePresetId } from '../data/theme_presets'
import type { DeckStageEngine } from '../scene/deck_stage_engine'
import {
  HOTSPOT_DEFINITIONS,
  type CameraPresetId,
  type DisplayScreenId,
  type HotspotId,
  type MaterialModeId,
  type ProjectedHotspot,
  type SiteTheme,
} from '../scene/types'
import { ShowroomControls } from './showroom_controls'

export interface StageCommandHandle {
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

interface CachedHotspotPose {
  id: HotspotId
  x: number
  y: number
  visible: boolean
}

function prefersReducedMotion(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
  )
}

function isNarrowViewport(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(max-width: 767px)').matches
  )
}

const FOCUSABLE_SELECTOR = [
  'a[href]',
  'button:not([disabled])',
  'input:not([disabled])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  '[tabindex]:not([tabindex="-1"])',
].join(', ')

function getVisibleFocusableElements(root: HTMLElement): HTMLElement[] {
  const nodes = root.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)
  const result: HTMLElement[] = []
  for (let i = 0; i < nodes.length; i++) {
    const el = nodes[i]
    if (el.hasAttribute('disabled') || el.getAttribute('aria-hidden') === 'true') continue
    if (el.tabIndex < 0) continue
    const style = window.getComputedStyle(el)
    if (style.display === 'none' || style.visibility === 'hidden' || style.pointerEvents === 'none') {
      continue
    }
    if (el.getClientRects().length === 0) continue
    const rect = el.getBoundingClientRect()
    if (rect.width === 0 && rect.height === 0) continue
    result.push(el)
  }
  return result
}

function applySingleHotspotDom(
  el: HTMLButtonElement,
  pose: CachedHotspotPose,
  activePreset: CameraPresetId
) {
  const showPin = pose.visible && (activePreset !== 'workstation' || pose.id === 'gpu_display')
  if (showPin) {
    el.style.transform = `translate3d(${pose.x.toFixed(1)}px, ${pose.y.toFixed(1)}px, 0) translate(-50%, -50%)`
    if (el.style.visibility !== 'visible') {
      el.style.visibility = 'visible'
      el.style.opacity = '1'
      el.style.pointerEvents = 'auto'
    }
  } else if (el.style.visibility !== 'hidden') {
    el.style.visibility = 'hidden'
    el.style.opacity = '0'
    el.style.pointerEvents = 'none'
  }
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
  const pureDialogRef = useRef<HTMLDivElement | null>(null)
  const pureExitBtnRef = useRef<HTMLButtonElement | null>(null)
  const mobilePureBtnRef = useRef<HTMLButtonElement | null>(null)
  const landingPureBtnRef = useRef<HTMLButtonElement | null>(null)
  const desktopPureBtnRef = useRef<HTMLButtonElement | null>(null)
  const returnFocusRef = useRef<HTMLElement | null>(null)
  const returnTriggerKindRef = useRef<'mobile_hero' | 'landing_bar' | 'desktop_hero' | null>(null)
  const wasPureModeRef = useRef<boolean>(false)
  const engineRef = useRef<DeckStageEngine | null>(null)
  const toastTimerRef = useRef<number>(0)
  const prevThemeRef = useRef<SiteTheme>(theme)

  const [preset, setPreset] = useState<CameraPresetId>('overview')
  const [materialMode, setMaterialMode] = useState<MaterialModeId>('obsidian')
  const [explode, setExplode] = useState<number>(0.08)
  const [timeScale, setTimeScale] = useState<number>(1.0)
  const [autoRotate, setAutoRotate] = useState<boolean>(() => !prefersReducedMotion())
  const userToggledAutoRotateRef = useRef<boolean>(false)
  const [showHotspots, setShowHotspots] = useState<boolean>(true)
  const [pureMode, setPureMode] = useState<boolean>(false)
  const [isMobileViewport, setIsMobileViewport] = useState<boolean>(isNarrowViewport)
  const [mobileControlsOpen, setMobileControlsOpen] = useState<boolean>(false)
  const [hudHidden, setHudHidden] = useState<boolean>(false)
  const [isBrowserFs, setIsBrowserFs] = useState<boolean>(false)
  const [snapshotToast, setSnapshotToast] = useState<boolean>(false)
  const [displayScreen, setDisplayScreen] = useState<DisplayScreenId>(
    theme === 'light' ? 'agents_light' : 'agents_dark'
  )
  const [activeHotspotId, setActiveHotspotId] = useState<string | null>(null)
  const [webglSupported, setWebglSupported] = useState<boolean>(true)

  // Direct DOM refs & zero-re-render projection cache for 3D spatial hotspot pins
  const hotspotElRefs = useRef<Partial<Record<HotspotId, HTMLButtonElement | null>>>({})
  const lastHotspotsRef = useRef<Partial<Record<HotspotId, CachedHotspotPose>>>({})
  const presetRef = useRef<CameraPresetId>(preset)
  presetRef.current = preset

  const latestStateRef = useRef({
    theme,
    themePreset,
    displayScreen,
    localeCode,
    pureMode,
    preset,
    materialMode,
    explode,
    timeScale,
    autoRotate,
  })
  latestStateRef.current = {
    theme,
    themePreset,
    displayScreen,
    localeCode,
    pureMode,
    preset,
    materialMode,
    explode,
    timeScale,
    autoRotate,
  }

  const applyHotspotsDom = useCallback((pins: readonly ProjectedHotspot[]) => {
    const activePreset = presetRef.current
    const cache = lastHotspotsRef.current
    const els = hotspotElRefs.current
    for (let i = 0; i < pins.length; i++) {
      const pin = pins[i]
      const id = pin.id as HotspotId
      let pose = cache[id]
      if (!pose) {
        pose = { id, x: pin.x, y: pin.y, visible: pin.visible }
        cache[id] = pose
      } else {
        pose.x = pin.x
        pose.y = pin.y
        pose.visible = pin.visible
      }
      const el = els[id]
      if (el) {
        applySingleHotspotDom(el, pose, activePreset)
      }
    }
  }, [])

  // Stable per-hotspot ref binders so React re-renders never detach/overwrite imperative transforms
  const hotspotRefBinders = useMemo(() => {
    const map = {} as Record<HotspotId, (el: HTMLButtonElement | null) => void>
    for (const def of HOTSPOT_DEFINITIONS) {
      map[def.id] = (el: HTMLButtonElement | null) => {
        hotspotElRefs.current[def.id] = el
        if (!el) return
        const cached = lastHotspotsRef.current[def.id]
        if (cached) {
          applySingleHotspotDom(el, cached, presetRef.current)
        } else {
          el.style.visibility = 'hidden'
          el.style.opacity = '0'
          el.style.pointerEvents = 'none'
          el.style.transform = 'translate3d(-9999px, -9999px, 0)'
        }
      }
    }
    return map
  }, [])

  const extras = getSectionUiExtras(localeCode)
  const details = getLocaleDetails(localeCode)
  const metricValues = useMemo(() => {
    const number = new Intl.NumberFormat(localeCode)
    return {
      nexus_core: [number.format(6), number.format(3), '429 / 5xx'],
      storage_stack: ['100%', 'Win + WSL', 'Auto'],
      agent_orbit: [number.format(39), number.format(22), number.format(178)],
      gpu_display: [number.format(17), `${number.format(16)} + RTL`, '2×2'],
    }
  }, [localeCode])

  // Dynamically load & mount Three.js engine once so initial HTML/CSS/React shell paints immediately
  useEffect(() => {
    let cancelled = false

    import('../scene/deck_stage_engine')
      .then(({ DeckStageEngine }) => {
        const el = mountRef.current
        if (cancelled || !el) return

        const init = latestStateRef.current
        const spec = getThemePreset(init.themePreset)
        const pal = init.theme === 'light' ? spec.light : spec.dark

        const engine = new DeckStageEngine(el, {
          theme: init.theme,
          primaryHex: spec.gl.primary,
          secondaryHex: spec.gl.secondary,
          bgHex: pal.void,
          displayScreen: init.displayScreen,
          rtlLayout: init.localeCode === 'ar',
          pureMode: init.pureMode,
          preset: init.preset,
          materialMode: init.materialMode,
          explode: init.explode,
          timeScale: init.timeScale,
          autoRotate: userToggledAutoRotateRef.current ? init.autoRotate : undefined,
          callbacks: {
            onTelemetry: (snap) => {
              if (!snap.webglSupported) {
                setWebglSupported(false)
              }
            },
            onHotspots: applyHotspotsDom,
          },
        })

        engineRef.current = engine
      })
      .catch(() => {
        if (!cancelled) {
          setWebglSupported(false)
        }
      })

    return () => {
      cancelled = true
      if (toastTimerRef.current) {
        window.clearTimeout(toastTimerRef.current)
        toastTimerRef.current = 0
      }
      engineRef.current?.dispose()
      engineRef.current = null
    }
  }, [applyHotspotsDom])

  // Sync theme + 17-theme palette live to 3D studio lighting & rig accents (deduped in engine)
  useEffect(() => {
    const engine = engineRef.current
    if (!engine) return
    const spec = getThemePreset(themePreset)
    const pal = theme === 'light' ? spec.light : spec.dark
    engine.setThemePalette(theme, spec.gl.primary, spec.gl.secondary, pal.void)
  }, [theme, themePreset])

  // Sync default Home display capture only when theme actually switches (no duplicate init load)
  useEffect(() => {
    if (prevThemeRef.current === theme) return
    prevThemeRef.current = theme
    const nextScreen: DisplayScreenId = theme === 'light' ? 'agents_light' : 'agents_dark'
    setDisplayScreen(nextScreen)
    engineRef.current?.setDisplayScreen(nextScreen)
  }, [theme])

  useEffect(() => {
    engineRef.current?.setRTLLayout(localeCode === 'ar')
  }, [localeCode])

  // Follow OS prefers-reduced-motion changes unless the user explicitly toggled auto-rotate
  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return
    const mq = window.matchMedia('(prefers-reduced-motion: reduce)')
    const onMotionPrefChange = (ev: MediaQueryListEvent) => {
      if (userToggledAutoRotateRef.current) return
      const next = !ev.matches
      setAutoRotate(next)
      engineRef.current?.setAutoRotate(next)
    }
    if (typeof mq.addEventListener === 'function') {
      mq.addEventListener('change', onMotionPrefChange)
      return () => mq.removeEventListener('change', onMotionPrefChange)
    }
    return undefined
  }, [])

  // Immediately re-evaluate hotspot pin visibility when preset changes (even when engine is frozen)
  useEffect(() => {
    const cache = lastHotspotsRef.current
    const els = hotspotElRefs.current
    for (const def of HOTSPOT_DEFINITIONS) {
      const el = els[def.id]
      const pose = cache[def.id]
      if (el && pose) {
        applySingleHotspotDom(el, pose, preset)
      }
    }
  }, [preset])

  // Track narrow mobile breakpoint for compact Pure 3D Studio capsule + drawer
  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return
    const mq = window.matchMedia('(max-width: 767px)')
    const onViewportChange = (ev: MediaQueryListEvent) => {
      setIsMobileViewport(ev.matches)
      if (!ev.matches) {
        setMobileControlsOpen(false)
      }
    }
    setIsMobileViewport(mq.matches)
    if (typeof mq.addEventListener === 'function') {
      mq.addEventListener('change', onViewportChange)
      return () => mq.removeEventListener('change', onViewportChange)
    }
    return undefined
  }, [])

  const openPureMode = useCallback(
    (
      triggerKind?: 'mobile_hero' | 'landing_bar' | 'desktop_hero',
      triggerEl?: HTMLElement | null
    ) => {
      if (latestStateRef.current.pureMode) return
      const active =
        triggerEl ??
        (document.activeElement instanceof HTMLElement ? document.activeElement : null)
      let resolvedKind = triggerKind ?? null
      if (!resolvedKind && active) {
        if (active === desktopPureBtnRef.current) resolvedKind = 'desktop_hero'
        else if (active === landingPureBtnRef.current) resolvedKind = 'landing_bar'
        else if (active === mobilePureBtnRef.current) resolvedKind = 'mobile_hero'
      }
      returnTriggerKindRef.current = resolvedKind
      returnFocusRef.current =
        active && active !== document.body && active !== document.documentElement ? active : null
      setMobileControlsOpen(false)
      setPureMode(true)
    },
    []
  )

  const closePureMode = useCallback(() => {
    setMobileControlsOpen(false)
    setPureMode(false)
  }, [])

  // Sync Pure 3D Studio mode, scroll lock, modal focus entry/trap, and exit focus restore
  useEffect(() => {
    engineRef.current?.setPureMode(pureMode)
    if (pureMode) {
      wasPureModeRef.current = true
      document.body.style.overflow = 'hidden'

      const dialog = pureDialogRef.current
      if (dialog) {
        const exitBtn = pureExitBtnRef.current
        if (exitBtn && exitBtn.isConnected && exitBtn.getClientRects().length > 0) {
          exitBtn.focus({ preventScroll: true })
        } else {
          const focusables = getVisibleFocusableElements(dialog)
          if (focusables.length > 0) {
            focusables[0].focus({ preventScroll: true })
          } else {
            dialog.focus({ preventScroll: true })
          }
        }
      }

      const onFocusIn = (ev: FocusEvent) => {
        const dlg = pureDialogRef.current
        if (!dlg) return
        const target = ev.target as Node | null
        if (target && !dlg.contains(target)) {
          const focusables = getVisibleFocusableElements(dlg)
          if (focusables.length > 0) {
            focusables[0].focus({ preventScroll: true })
          } else {
            dlg.focus({ preventScroll: true })
          }
        }
      }
      document.addEventListener('focusin', onFocusIn, true)

      return () => {
        document.removeEventListener('focusin', onFocusIn, true)
        document.body.style.overflow = ''
      }
    }

    document.body.style.overflow = ''
    setHudHidden(false)
    setMobileControlsOpen(false)
    if (document.fullscreenElement) {
      document.exitFullscreen().catch(() => {})
    }

    if (wasPureModeRef.current) {
      wasPureModeRef.current = false
      const kind = returnTriggerKindRef.current
      const prevEl = returnFocusRef.current
      returnTriggerKindRef.current = null
      returnFocusRef.current = null

      const mappedEl =
        kind === 'desktop_hero'
          ? desktopPureBtnRef.current
          : kind === 'landing_bar'
            ? landingPureBtnRef.current
            : kind === 'mobile_hero'
              ? mobilePureBtnRef.current
              : null

      const targetToRestore =
        mappedEl && mappedEl.isConnected && mappedEl.getClientRects().length > 0
          ? mappedEl
          : prevEl && prevEl.isConnected && prevEl.getClientRects().length > 0
            ? prevEl
            : null

      if (targetToRestore) {
        targetToRestore.focus({ preventScroll: true })
      }
    }

    return undefined
  }, [pureMode])

  useEffect(() => {
    const onFsChange = () => setIsBrowserFs(Boolean(document.fullscreenElement))
    document.addEventListener('fullscreenchange', onFsChange)
    return () => document.removeEventListener('fullscreenchange', onFsChange)
  }, [])

  useEffect(() => {
    const onKeyDown = (ev: KeyboardEvent) => {
      if (pureMode) {
        if (ev.key === 'Escape') {
          ev.preventDefault()
          ev.stopPropagation()
          closePureMode()
          return
        }

        if (ev.key === 'Tab') {
          const dialog = pureDialogRef.current
          if (!dialog) return
          const focusables = getVisibleFocusableElements(dialog)
          ev.preventDefault()
          if (focusables.length === 0) {
            dialog.focus({ preventScroll: true })
            return
          }
          const active = document.activeElement as HTMLElement | null
          const idx = active ? focusables.indexOf(active) : -1
          if (ev.shiftKey) {
            const prevIdx = idx <= 0 ? focusables.length - 1 : idx - 1
            focusables[prevIdx].focus()
          } else {
            const nextIdx = idx === -1 || idx >= focusables.length - 1 ? 0 : idx + 1
            focusables[nextIdx].focus()
          }
          return
        }
      }

      const target = ev.target as HTMLElement | null
      const isTextInput = Boolean(
        target &&
          (target.tagName === 'TEXTAREA' ||
            target.tagName === 'SELECT' ||
            target.isContentEditable ||
            (target.tagName === 'INPUT' && (target as HTMLInputElement).type !== 'range'))
      )
      if (isTextInput) {
        return
      }

      if ((ev.key === 'h' || ev.key === 'H') && pureMode && !ev.ctrlKey && !ev.metaKey && !ev.altKey) {
        ev.preventDefault()
        setHudHidden((prev) => !prev)
      } else if ((ev.key === 'f' || ev.key === 'F') && !ev.ctrlKey && !ev.metaKey && !ev.altKey) {
        ev.preventDefault()
        if (pureMode) {
          closePureMode()
        } else {
          openPureMode()
        }
      }
    }
    window.addEventListener('keydown', onKeyDown, true)
    return () => window.removeEventListener('keydown', onKeyDown, true)
  }, [pureMode, closePureMode, openPureMode])

  const handleSelectPreset = useCallback((next: CameraPresetId) => {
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
  }, [])

  const handleSelectMaterial = useCallback((next: MaterialModeId) => {
    setMaterialMode(next)
    engineRef.current?.setMaterialMode(next)
  }, [])

  const handleChangeExplode = useCallback((val: number) => {
    setExplode(val)
    engineRef.current?.setExplode(val)
  }, [])

  const handleChangeTimeScale = useCallback((val: number) => {
    setTimeScale(val)
    engineRef.current?.setTimeScale(val)
  }, [])

  const handleToggleAutoRotate = useCallback(() => {
    userToggledAutoRotateRef.current = true
    setAutoRotate((prev) => {
      const next = !prev
      engineRef.current?.setAutoRotate(next)
      return next
    })
  }, [])

  const handleToggleHotspots = useCallback(() => {
    setShowHotspots((v) => !v)
  }, [])

  const handleSelectScreen = useCallback((screen: DisplayScreenId) => {
    setDisplayScreen(screen)
    engineRef.current?.setDisplayScreen(screen)
    if (presetRef.current !== 'workstation') {
      setPreset('workstation')
      const syncedExplode = engineRef.current?.setPreset('workstation')
      setExplode(typeof syncedExplode === 'number' ? syncedExplode : 0.12)
    }
  }, [])

  const handleReset = useCallback(() => {
    setActiveHotspotId(null)
    setPreset('overview')
    setMaterialMode('obsidian')
    setExplode(0.08)
    setTimeScale(1.0)
    engineRef.current?.setTimeScale(1.0)
    engineRef.current?.setMaterialMode('obsidian')
    engineRef.current?.resetView()
  }, [])

  const handleClickHotspot = useCallback((hotspotId: string) => {
    const def = HOTSPOT_DEFINITIONS.find((h) => h.id === hotspotId)
    if (!def) return
    setMobileControlsOpen(false)
    setActiveHotspotId(hotspotId)
    setPreset(def.preset)
    const syncedExplode = engineRef.current?.setPreset(def.preset)
    if (typeof def.waferIndex === 'number') {
      setExplode(0.88)
      engineRef.current?.setExplode(0.88)
    } else if (typeof syncedExplode === 'number') {
      setExplode(syncedExplode)
    }
  }, [])

  const handleToggleBrowserFullscreen = useCallback(() => {
    if (document.fullscreenElement) {
      document.exitFullscreen().catch(() => {})
    } else {
      document.documentElement.requestFullscreen?.().catch(() => {})
    }
  }, [])

  const handleExportSnapshot = useCallback(() => {
    const dataUrl = engineRef.current?.captureSnapshot()
    if (!dataUrl) return
    const link = document.createElement('a')
    link.href = dataUrl
    link.download = version ? `agentdeck_nexus_3d_v${version}.png` : 'agentdeck_nexus_3d.png'
    document.body.appendChild(link)
    link.click()
    document.body.removeChild(link)
    setSnapshotToast(true)
    if (toastTimerRef.current) {
      window.clearTimeout(toastTimerRef.current)
    }
    toastTimerRef.current = window.setTimeout(() => {
      toastTimerRef.current = 0
      setSnapshotToast(false)
    }, 1800)
  }, [version])

  useEffect(() => {
    commandRef.current = {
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
        openPureMode()
      },
    }
  }, [commandRef, handleSelectPreset, handleSelectScreen, openPureMode])

  const activeHotspot = HOTSPOT_DEFINITIONS.find((h) => h.id === activeHotspotId) || null
  const activePresetSpec = getThemePreset(themePreset)
  const scrimHex = theme === 'light' ? activePresetSpec.light.void : activePresetSpec.dark.void

  return (
    <section id="stage" className="relative overflow-hidden">
      <div className="ambient-halo-dark pointer-events-none absolute inset-x-0 top-0 h-[680px]" />

      {/* Full-Bleed 100% Width Hero 3D Stage */}
      <div
        ref={pureDialogRef}
        role={pureMode ? 'dialog' : undefined}
        aria-modal={pureMode ? true : undefined}
        aria-label={pureMode ? copy.hero.pureStudioTitle : undefined}
        tabIndex={pureMode ? -1 : undefined}
        className={
          pureMode
            ? 'fixed inset-0 z-[100] flex h-[100dvh] w-screen flex-col bg-[var(--bg-void)] outline-none'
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
                ref={mobilePureBtnRef}
                type="button"
                onClick={(e) => openPureMode('mobile_hero', e.currentTarget)}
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

          {!webglSupported && (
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
              className={`pointer-events-none absolute inset-y-0 hidden lg:block lg:w-[44%] ${localeCode === 'ar' ? 'right-0' : 'left-0'}`}
              style={{
                background: `linear-gradient(${localeCode === 'ar' ? '270deg' : '90deg'}, ${scrimHex}eb 0%, ${scrimHex}9e 58%, transparent 100%)`,
              }}
            />
          )}

          {/* PURE 3D STUDIO TOP HUD (Desktop >= 768px) */}
          {pureMode && !isMobileViewport && !hudHidden && (
            <div className="pointer-events-none absolute inset-x-0 top-0 z-30 flex flex-wrap items-start justify-between gap-3 p-4 sm:p-6">
              <div className="pointer-events-auto glass-panel-strong flex flex-wrap items-center gap-3 rounded-2xl px-4 py-2.5 shadow-xl">
                <img src="./brand_nexus.svg" alt="AgentDeck" width={26} height={26} className="h-6 w-6 rounded-md" />
                <div>
                  <div className="flex items-center gap-2">
                    <span className="text-[13.5px] font-extrabold text-[var(--text-primary)]">
                      {copy.hero.pureStudioTitle}
                    </span>
                  </div>
                  <div className="mt-0.5 text-[11px] font-medium text-[var(--text-secondary)]">
                    {copy.hero.pureStudioHint}
                  </div>
                </div>
              </div>

              <div className="pointer-events-auto flex flex-wrap items-center gap-2">
                <div className="glass-panel-strong flex items-center gap-1 rounded-xl p-1">
                  <button
                    type="button"
                    data-action="pure-zoom-in"
                    onClick={() => engineRef.current?.zoomIn()}
                    className="inline-flex h-8 items-center gap-1 rounded-lg px-2.5 text-[12px] font-bold text-[var(--text-primary)] transition-colors hover:bg-[var(--bg-pill)]"
                  >
                    <ZoomIn className="h-3.5 w-3.5 text-[var(--accent-cyan)]" />
                    <span>{copy.actions.zoomIn}</span>
                  </button>
                  <button
                    type="button"
                    data-action="pure-zoom-out"
                    onClick={() => engineRef.current?.zoomOut()}
                    className="inline-flex h-8 items-center gap-1 rounded-lg px-2.5 text-[12px] font-bold text-[var(--text-primary)] transition-colors hover:bg-[var(--bg-pill)]"
                  >
                    <ZoomOut className="h-3.5 w-3.5 text-[var(--accent-cyan)]" />
                    <span>{copy.actions.zoomOut}</span>
                  </button>
                </div>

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
                  className="glass-panel-strong inline-flex h-10 items-center gap-1.5 rounded-xl border border-[var(--border-subtle)] px-3 text-[12px] font-bold text-[var(--text-primary)] transition-colors hover:border-[var(--border-hover)]"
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
                  ref={pureExitBtnRef}
                  type="button"
                  data-action="pure-exit"
                  onClick={closePureMode}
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
                ref={pureExitBtnRef}
                type="button"
                data-action="pure-exit"
                onClick={closePureMode}
                className="glass-panel-strong inline-flex h-9 items-center gap-1.5 rounded-xl border border-[var(--border-subtle)] px-3 text-[12px] font-bold text-[var(--text-primary)]"
              >
                <X className="h-3.5 w-3.5" />
                <span>{copy.actions.exitPureMode}</span>
              </button>
            </div>
          )}

          {/* LANDING MODE TOP-RIGHT ZOOM & PURE STUDIO TRIGGER */}
          {!pureMode && (
            <div className="absolute top-4 right-4 z-20 flex flex-wrap items-center justify-end gap-2 sm:right-6 xl:right-10">
              <div className="glass-panel flex items-center gap-1 rounded-xl p-1">
                <button
                  type="button"
                  onClick={() => engineRef.current?.zoomIn(0.9)}
                  className="inline-flex items-center gap-1 rounded-lg px-2 py-1 text-[11px] font-semibold text-[var(--text-primary)] transition-colors hover:bg-[var(--bg-pill)]"
                >
                  <ZoomIn className="h-3.5 w-3.5 text-[var(--accent-cyan)]" />
                  <span>{copy.actions.zoomIn}</span>
                </button>
                <button
                  type="button"
                  onClick={() => engineRef.current?.zoomOut(0.9)}
                  className="inline-flex items-center gap-1 rounded-lg px-2 py-1 text-[11px] font-semibold text-[var(--text-primary)] transition-colors hover:bg-[var(--bg-pill)]"
                >
                  <ZoomOut className="h-3.5 w-3.5 text-[var(--accent-cyan)]" />
                  <span>{copy.actions.zoomOut}</span>
                </button>
                <button
                  ref={landingPureBtnRef}
                  type="button"
                  onClick={(e) => openPureMode('landing_bar', e.currentTarget)}
                  className="inline-flex items-center gap-1 rounded-lg bg-[var(--bg-elevated)] px-2.5 py-1 text-[11px] font-bold text-[var(--accent-cyan)] ring-1 ring-[var(--border-hover)] transition-colors hover:ring-[var(--border-active)]"
                >
                  <Maximize2 className="h-3.5 w-3.5" />
                  <span>{copy.actions.enterPureMode}</span>
                </button>
              </div>
            </div>
          )}

          {/* 3D Projected Interactive Spatial Hotspots (imperative ref transforms: 0 React re-renders/sec) */}
          {showHotspots &&
            !hudHidden &&
            webglSupported &&
            HOTSPOT_DEFINITIONS.map((def) => {
              const isSelected = activeHotspotId === def.id
              return (
                <button
                  key={def.id}
                  ref={hotspotRefBinders[def.id]}
                  type="button"
                  onClick={() => handleClickHotspot(def.id)}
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
                  <span className="whitespace-nowrap">{extras.hotspots[def.id].label}</span>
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
                      ref={desktopPureBtnRef}
                      type="button"
                      onClick={(e) => openPureMode('desktop_hero', e.currentTarget)}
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
          {activeHotspot && !hudHidden && !(pureMode && isMobileViewport && mobileControlsOpen) && (
            <div
              dir={localeCode === 'ar' ? 'rtl' : 'ltr'}
              className={`glass-panel-strong absolute right-4 z-30 w-[calc(100%-2rem)] max-w-[360px] rounded-2xl border border-[var(--border-active)] p-4 shadow-2xl sm:right-6 xl:right-10 ${
                pureMode ? (isMobileViewport ? 'bottom-20' : 'bottom-36') : 'bottom-4'
              }`}
            >
              <div className="flex items-start justify-between gap-2">
                <div>
                  <span className="font-mono-tech inline-flex items-center gap-1.5 rounded-md bg-[var(--bg-pill)] px-2 py-0.5 text-[11px] font-bold text-[var(--accent-cyan)]">
                    <Cpu className="h-3 w-3" />
                    {extras.hotspots[activeHotspot.id].badge}
                  </span>
                  <h3 className="mt-2 text-[16px] font-extrabold text-[var(--text-primary)]">
                    {extras.hotspots[activeHotspot.id].title}
                  </h3>
                </div>
                <button
                  type="button"
                  onClick={() => setActiveHotspotId(null)}
                  aria-label={details.accessibility.closeInspector}
                  className="rounded-lg p-1 text-[var(--text-secondary)] hover:bg-[var(--bg-pill)] hover:text-[var(--text-primary)]"
                >
                  <X className="h-4 w-4" />
                </button>
              </div>

              <p className="mt-2 text-[12.5px] leading-relaxed text-[var(--text-secondary)]">
                {extras.hotspots[activeHotspot.id].desc}
              </p>

              <div className="mt-3 grid grid-cols-3 gap-2 border-t border-[var(--border-subtle)] pt-3">
                {activeHotspot.metrics.map((m, mIdx) => {
                  const locHotspot = extras.hotspots[activeHotspot.id]
                  return (
                    <div key={m.labelEn} className="rounded-xl bg-[var(--bg-pill)] px-2 py-1.5">
                      <div className="font-mono-tech text-[12px] font-extrabold text-[var(--accent-cyan)]">
                        {metricValues[activeHotspot.id][mIdx]}
                      </div>
                      <div className="mt-0.5 text-[10px] font-medium text-[var(--text-secondary)]">
                        {locHotspot.metrics[mIdx]}
                      </div>
                    </div>
                  )
                })}
              </div>
            </div>
          )}

          {/* PURE MODE FLOATING BOTTOM STUDIO DOCK (Desktop >= 768px) */}
          {pureMode && !isMobileViewport && !hudHidden && (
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
                  onToggleHotspots={handleToggleHotspots}
                  onSelectScreen={handleSelectScreen}
                  onReset={handleReset}
                />
              </div>
            </div>
          )}

          {/* PURE MODE MOBILE FLOATING CAPSULE + COLLAPSIBLE CONTROL DRAWER (< 768px) */}
          {pureMode && isMobileViewport && !hudHidden && (
            <div className="pointer-events-none absolute inset-x-0 bottom-0 z-30 flex flex-col items-center gap-2 px-3 pt-2 pb-[max(0.875rem,env(safe-area-inset-bottom))]">
              {mobileControlsOpen && (
                <div
                  dir={localeCode === 'ar' ? 'rtl' : 'ltr'}
                  data-testid="pure-mobile-drawer"
                  className="pointer-events-auto glass-panel-strong w-full max-h-[54vh] overflow-y-auto overscroll-contain rounded-2xl border border-[var(--border-hover)] p-3.5 shadow-2xl"
                >
                  <div className="mb-3 flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-subtle)] pb-2.5">
                    <div className="flex min-w-0 items-center gap-2">
                      <img
                        src="./brand_nexus.svg"
                        alt="AgentDeck"
                        width={20}
                        height={20}
                        className="h-5 w-5 shrink-0 rounded"
                      />
                      <span className="truncate text-[12px] font-bold text-[var(--text-primary)]">AgentDeck</span>
                    </div>
                    <div className="flex shrink-0 items-center gap-1.5">
                      <button
                        type="button"
                        onClick={handleExportSnapshot}
                        className="inline-flex h-8 items-center gap-1 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-pill)] px-2.5 text-[11.5px] font-bold text-[var(--text-primary)]"
                      >
                        {snapshotToast ? (
                          <Check className="h-3.5 w-3.5 text-emerald-400" />
                        ) : (
                          <Camera className="h-3.5 w-3.5 text-[var(--accent-cyan)]" />
                        )}
                        <span>{snapshotToast ? copy.actions.snapshotSaved : copy.actions.exportSnapshot}</span>
                      </button>
                      <button
                        type="button"
                        onClick={() => setMobileControlsOpen(false)}
                        className="inline-flex h-8 items-center gap-1 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-pill)] px-2.5 text-[11.5px] font-bold text-[var(--text-secondary)]"
                      >
                        <ChevronDown className="h-3.5 w-3.5" />
                        <span>{extras.studioCollapse}</span>
                      </button>
                    </div>
                  </div>
                  <ShowroomControls
                    localeCode={localeCode}
                    copy={copy}
                    theme={theme}
                    pureMode
                    compact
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
                    onToggleHotspots={handleToggleHotspots}
                    onSelectScreen={handleSelectScreen}
                    onReset={handleReset}
                  />
                </div>
              )}

              <div
                dir={localeCode === 'ar' ? 'rtl' : 'ltr'}
                data-testid="pure-mobile-capsule"
                className="pointer-events-auto glass-panel-strong flex max-w-full flex-wrap items-center justify-center gap-1 rounded-full border border-[var(--border-hover)] px-2 py-1.5 shadow-2xl"
              >
                <button
                  type="button"
                  data-action="pure-zoom-out"
                  onClick={() => engineRef.current?.zoomOut()}
                  className="inline-flex h-9 items-center gap-1 rounded-full px-2.5 text-[12px] font-bold text-[var(--text-primary)] transition-colors hover:bg-[var(--bg-pill)]"
                >
                  <ZoomOut className="h-3.5 w-3.5 text-[var(--accent-cyan)]" />
                  <span>{copy.actions.zoomOut}</span>
                </button>

                <button
                  type="button"
                  data-action="pure-zoom-in"
                  onClick={() => engineRef.current?.zoomIn()}
                  className="inline-flex h-9 items-center gap-1 rounded-full px-2.5 text-[12px] font-bold text-[var(--text-primary)] transition-colors hover:bg-[var(--bg-pill)]"
                >
                  <ZoomIn className="h-3.5 w-3.5 text-[var(--accent-cyan)]" />
                  <span>{copy.actions.zoomIn}</span>
                </button>

                <button
                  type="button"
                  data-action="pure-toggle-controls"
                  aria-expanded={mobileControlsOpen}
                  onClick={() => {
                    setMobileControlsOpen((prev) => {
                      const next = !prev
                      if (next) setActiveHotspotId(null)
                      return next
                    })
                  }}
                  className={`inline-flex h-9 items-center gap-1 rounded-full px-3 text-[12px] font-bold transition-colors ${
                    mobileControlsOpen
                      ? 'bg-[var(--bg-elevated)] text-[var(--accent-cyan)] ring-1 ring-[var(--border-active)]'
                      : 'bg-[var(--bg-pill)] text-[var(--text-primary)]'
                  }`}
                >
                  {mobileControlsOpen ? (
                    <ChevronDown className="h-3.5 w-3.5 text-[var(--accent-cyan)]" />
                  ) : (
                    <SlidersHorizontal className="h-3.5 w-3.5 text-[var(--accent-cyan)]" />
                  )}
                  <span>{mobileControlsOpen ? extras.studioCollapse : extras.studioControls}</span>
                </button>

                <button
                  ref={pureExitBtnRef}
                  type="button"
                  data-action="pure-exit"
                  onClick={closePureMode}
                  className="btn-brand inline-flex h-9 items-center gap-1 rounded-full px-3 text-[12px] font-bold"
                >
                  <X className="h-3.5 w-3.5" />
                  <span>{extras.studioExit}</span>
                </button>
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
                onToggleHotspots={handleToggleHotspots}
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
