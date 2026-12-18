import * as THREE from 'three'
import { buildNexusRig, type NexusRigHandle } from './nexus_rig_builder'
import { createStudioEnvironmentCache, type StudioEnvironmentCache } from './studio_env'
import type {
  CameraPresetId,
  DisplayScreenId,
  EngineTelemetry,
  MaterialModeId,
  ProjectedHotspot,
  SiteTheme,
} from './types'

interface CameraGoal {
  azimuth: number
  polar: number
  distance: number
  target: THREE.Vector3
}

const CAMERA_PRESETS: Record<CameraPresetId, CameraGoal> = {
  overview: {
    azimuth: 0.48,
    polar: 1.06,
    distance: 9.25,
    target: new THREE.Vector3(0.35, -0.05, 0.05),
  },
  storage: {
    azimuth: 0.68,
    polar: 1.22,
    distance: 7.05,
    target: new THREE.Vector3(0.0, -0.92, 0.0),
  },
  gateway: {
    azimuth: 0.32,
    polar: 0.82,
    distance: 5.15,
    target: new THREE.Vector3(0.0, 0.32, 0.0),
  },
  workstation: {
    azimuth: 0.08,
    polar: 1.5,
    distance: 5.55,
    target: new THREE.Vector3(0.0, 0.54, 2.55),
  },
  blueprint: {
    azimuth: 0.0,
    polar: 0.3,
    distance: 8.85,
    target: new THREE.Vector3(0.0, -0.1, 0.0),
  },
}

const SCREEN_PATHS: Record<DisplayScreenId, string> = {
  agents_dark: './previews/agents_dark.webp',
  terminal_dark: './previews/terminal_dark.webp',
  gateway_dark: './previews/gateway_dark.webp',
  software_dark: './previews/software_dark.webp',
  agents_light: './previews/agents_light.webp',
  canvas_light: './previews/canvas_light.webp',
}

export interface DeckStageCallbacks {
  onTelemetry?: (telemetry: EngineTelemetry) => void
  onHotspots?: (hotspots: readonly ProjectedHotspot[]) => void
}

export interface DeckStageInitOptions {
  theme: SiteTheme
  primaryHex?: string
  secondaryHex?: string
  bgHex?: string
  displayScreen?: DisplayScreenId
  rtlLayout?: boolean
  pureMode?: boolean
  preset?: CameraPresetId
  materialMode?: MaterialModeId
  explode?: number
  timeScale?: number
  autoRotate?: boolean
  callbacks?: DeckStageCallbacks
}

/**
 * Self-contained high-performance Three.js 3D Stage Engine.
 * Features spring-damped orbit controls, preset choreography, dual-cached PMREM studio lighting,
 * zero-allocation 3D->2D hotspot projection, and true idle-0FPS demand-driven rAF scheduling.
 */
export class DeckStageEngine {
  private container: HTMLElement
  private callbacks: DeckStageCallbacks
  private renderer: THREE.WebGLRenderer | null = null
  private scene: THREE.Scene | null = null
  private camera: THREE.PerspectiveCamera | null = null
  private rig: NexusRigHandle | null = null
  private envCache: StudioEnvironmentCache | null = null
  private envWarmHandle: number | null = null
  private envWarmUsesRic = false
  private screenTextureCache = new Map<DisplayScreenId, THREE.Texture>()
  private activeDisplayScreen: DisplayScreenId | null = null
  private displayScreenReqId = 0

  // Lights updated dynamically with theme
  private hemiLight: THREE.HemisphereLight | null = null
  private keyLight: THREE.DirectionalLight | null = null
  private rimLightCyan: THREE.PointLight | null = null
  private rimLightBlue: THREE.PointLight | null = null

  // Spherical orbit spring state
  private currentAzimuth = CAMERA_PRESETS.overview.azimuth
  private targetAzimuth = CAMERA_PRESETS.overview.azimuth
  private currentPolar = CAMERA_PRESETS.overview.polar
  private targetPolar = CAMERA_PRESETS.overview.polar
  private currentDistance = CAMERA_PRESETS.overview.distance
  private targetDistance = CAMERA_PRESETS.overview.distance
  private currentTarget = CAMERA_PRESETS.overview.target.clone()
  private goalTarget = CAMERA_PRESETS.overview.target.clone()

  // Interactive parameters
  private preset: CameraPresetId = 'overview'
  private materialMode: MaterialModeId = 'obsidian'
  private theme: SiteTheme = 'dark'
  private accentPrimaryHex = '#38DCFA'
  private accentSecondaryHex = '#3B82F6'
  private fogBgHex = '#060911'
  private lastPaletteKey = ''
  private targetExplode = 0.08
  private currentExplode = 0.08
  private autoRotate = true
  private focusedWafer: number | null = null
  private workstationEmphasis = 0
  private pureMode = false
  private rtlLayout = false
  private timeScale = 1.0

  // Pointer drag / pan / multi-touch pinch state
  private isDragging = false
  private isPanning = false
  private isPinching = false
  private lastPointerX = 0
  private lastPointerY = 0
  private pointerId: number | null = null
  private activeTouchPointers = new Map<number, { x: number; y: number }>()
  private lastPinchDistance = 0
  private lastPinchMidX = 0
  private lastPinchMidY = 0
  private panRight = new THREE.Vector3()
  private panUp = new THREE.Vector3()
  private eventsBound = false

  // Demand-driven rAF lifecycle & telemetry
  private rafId = 0
  private dirtyFrames = 2
  private timer = new THREE.Timer()
  private elapsed = 0
  private isVisible = true
  private isTabVisible = typeof document !== 'undefined' ? !document.hidden : true
  private disposed = false
  private frameCounter = 0
  private lastTelemetryAt = 0
  private lastHotspotAt = 0
  private resizeObserver: ResizeObserver | null = null
  private intersectionObserver: IntersectionObserver | null = null

  // Pre-allocated projection scratch & hotspot buffer (0 per-frame allocations)
  private projVec = new THREE.Vector3()
  private hotspotEntries: Array<[string, THREE.Object3D]> = []
  private projectedHotspots: ProjectedHotspot[] = []
  private rendererLabel = 'WebGL2 PBR'

  constructor(container: HTMLElement, options: DeckStageInitOptions) {
    this.container = container
    this.theme = options.theme
    this.callbacks = options.callbacks ?? {}
    this.accentPrimaryHex = options.primaryHex || (options.theme === 'light' ? '#2563EB' : '#38DCFA')
    this.accentSecondaryHex = options.secondaryHex || (options.theme === 'light' ? '#0EA5E9' : '#3B82F6')
    this.fogBgHex = options.bgHex || (options.theme === 'light' ? '#e7ecf4' : '#060911')
    this.rtlLayout = Boolean(options.rtlLayout)
    this.pureMode = Boolean(options.pureMode)
    this.preset = options.preset ?? 'overview'
    this.materialMode = options.materialMode ?? 'obsidian'
    this.targetExplode = THREE.MathUtils.clamp(options.explode ?? 0.08, 0, 1)
    this.currentExplode = this.targetExplode
    this.timeScale = THREE.MathUtils.clamp(options.timeScale ?? 1.0, 0, 2.5)
    this.autoRotate = options.autoRotate ?? true

    // Respect OS reduced-motion preference unless explicitly configured
    if (
      options.autoRotate === undefined &&
      window.matchMedia &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches
    ) {
      this.autoRotate = false
    }

    // Apply initial camera preset immediately (no initial jump)
    const initGoal = CAMERA_PRESETS[this.preset]
    this.currentAzimuth = initGoal.azimuth
    this.targetAzimuth = initGoal.azimuth
    this.currentPolar = initGoal.polar
    this.targetPolar = initGoal.polar
    this.currentDistance = initGoal.distance
    this.targetDistance = initGoal.distance
    this.currentTarget.copy(initGoal.target)
    this.goalTarget.copy(initGoal.target)
    this.workstationEmphasis = this.preset === 'workstation' ? 1 : 0

    const width = Math.max(container.clientWidth, 320)
    const height = Math.max(container.clientHeight, 320)

    // Initialize WebGLRenderer + PMREM first; early-return on failure so 2D fallback allocates zero 3D rig/textures
    let renderer: THREE.WebGLRenderer | null = null
    try {
      renderer = new THREE.WebGLRenderer({
        antialias: true,
        alpha: true,
        powerPreference: 'high-performance',
      })
      const gl = renderer.getContext()
      if (!gl) {
        throw new Error('WebGL context unavailable')
      }
      renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 2))
      renderer.setSize(width, height, false)
      renderer.toneMapping = THREE.ACESFilmicToneMapping
      renderer.toneMappingExposure = this.theme === 'light' ? 1.14 : 1.08
      renderer.outputColorSpace = THREE.SRGBColorSpace

      const envCache = createStudioEnvironmentCache(renderer)
      this.renderer = renderer
      this.envCache = envCache
      this.rendererLabel = gl instanceof WebGL2RenderingContext ? 'WebGL2 ACES PBR' : 'WebGL1 PBR'
    } catch {
      renderer?.dispose()
      this.renderer = null
      this.envCache = null
      this.callbacks.onTelemetry?.({
        fps: 0,
        triangles: 0,
        drawCalls: 0,
        rendererLabel: 'Fallback 2D',
        webglSupported: false,
      })
      return
    }

    const canvas = this.renderer.domElement
    canvas.style.width = '100%'
    canvas.style.height = '100%'
    canvas.style.display = 'block'
    canvas.style.touchAction = this.pureMode ? 'none' : 'pan-y'
    canvas.style.cursor = 'grab'
    container.innerHTML = ''
    container.appendChild(canvas)

    this.scene = new THREE.Scene()
    this.updateSceneBackdrop(this.theme, this.fogBgHex)
    this.scene.environment = this.envCache.get(this.theme)
    this.scheduleOppositeEnvWarm(this.theme === 'light' ? 'dark' : 'light')

    this.camera = new THREE.PerspectiveCamera(40, width / height, 0.1, 80)
    this.applyResponsiveCameraOffset(width, height)

    // Lighting rig
    this.hemiLight = new THREE.HemisphereLight(0xdbeafe, 0x090f1d, 0.9)
    this.scene.add(this.hemiLight)

    this.keyLight = new THREE.DirectionalLight(0xffffff, 2.2)
    this.keyLight.position.set(5.5, 9.0, 6.5)
    this.scene.add(this.keyLight)

    this.rimLightCyan = new THREE.PointLight(this.accentPrimaryHex, 18, 22, 1.8)
    this.rimLightCyan.position.set(4.5, 2.2, 3.5)
    this.scene.add(this.rimLightCyan)

    this.rimLightBlue = new THREE.PointLight(this.accentSecondaryHex, 16, 22, 1.8)
    this.rimLightBlue.position.set(-4.8, 1.5, -3.5)
    this.scene.add(this.rimLightBlue)

    // Build procedural Nexus Rig MK-I with exact initial palette (zero redundant apply passes)
    this.rig = buildNexusRig({
      initialTheme: this.theme,
      primaryHex: this.accentPrimaryHex,
      secondaryHex: this.accentSecondaryHex,
      onTextureHydrated: () => this.wake(1),
    })
    if (this.materialMode !== 'obsidian') {
      this.rig.applyMaterialMode(this.materialMode, this.theme)
    }
    this.scene.add(this.rig.root)

    // Pre-allocate hotspot projection slots once
    this.hotspotEntries = Object.entries(this.rig.hotspots)
    this.projectedHotspots = this.hotspotEntries.map(([id]) => ({
      id,
      x: 0,
      y: 0,
      visible: false,
      depth: 0,
    }))

    this.lastPaletteKey = `${this.theme}|${this.accentPrimaryHex}|${this.accentSecondaryHex}|${this.fogBgHex}`
    this.syncLightRig(this.theme)

    // Load default real GPU screenshot once
    const initialScreen: DisplayScreenId =
      options.displayScreen ?? (this.theme === 'light' ? 'agents_light' : 'agents_dark')
    this.setDisplayScreen(initialScreen)

    this.bindEvents()
    this.timer.connect(document)
    this.timer.reset()
    this.wake(2)
  }

  private scheduleOppositeEnvWarm(opposite: SiteTheme) {
    const run = () => {
      this.envWarmHandle = null
      if (this.disposed || !this.envCache) return
      this.envCache.warm(opposite)
    }
    const idleWin = window as Partial<Pick<Window, 'requestIdleCallback'>>
    if (typeof idleWin.requestIdleCallback === 'function') {
      this.envWarmUsesRic = true
      this.envWarmHandle = idleWin.requestIdleCallback(run, { timeout: 2200 })
    } else {
      this.envWarmUsesRic = false
      this.envWarmHandle = window.setTimeout(run, 450)
    }
  }

  private cancelOppositeEnvWarm() {
    if (this.envWarmHandle === null) return
    const idleWin = window as Partial<Pick<Window, 'cancelIdleCallback'>>
    if (this.envWarmUsesRic && typeof idleWin.cancelIdleCallback === 'function') {
      idleWin.cancelIdleCallback(this.envWarmHandle)
    } else {
      window.clearTimeout(this.envWarmHandle)
    }
    this.envWarmHandle = null
  }

  private applyResponsiveCameraOffset(width: number, height: number) {
    if (!this.camera) return
    if (this.pureMode || width < 1024) {
      this.camera.clearViewOffset()
    } else {
      const shiftPx = Math.round(Math.min(width * 0.145, 290))
      this.camera.setViewOffset(width, height, this.rtlLayout ? shiftPx : -shiftPx, 0, width, height)
    }
  }

  private updateSceneBackdrop(theme: SiteTheme, customBgHex?: string) {
    if (!this.scene) return
    const bgColor = new THREE.Color(customBgHex || (theme === 'light' ? '#e7ecf4' : '#060911'))
    this.scene.fog = new THREE.FogExp2(bgColor.getHex(), theme === 'light' ? 0.013 : 0.042)
  }

  private syncLightRig(theme: SiteTheme) {
    if (!this.hemiLight || !this.keyLight || !this.rimLightCyan || !this.rimLightBlue) return
    const isLight = theme === 'light'
    this.hemiLight.color.setHex(isLight ? 0xffffff : 0xdbeafe)
    this.hemiLight.groundColor.setHex(isLight ? 0xcbd5e1 : 0x070c16)
    this.hemiLight.intensity = isLight ? 1.45 : 0.85
    this.keyLight.intensity = isLight ? 2.5 : 2.15
    this.rimLightCyan.intensity = isLight ? 10 : 20
    this.rimLightBlue.intensity = isLight ? 9 : 17
    if (this.renderer) {
      this.renderer.toneMappingExposure = isLight ? 1.14 : 1.08
    }
  }

  public get isWebGLSupported(): boolean {
    return this.renderer !== null
  }

  public get hasRig(): boolean {
    return this.rig !== null
  }

  public getCameraDistance(): number {
    return this.targetDistance
  }

  public setThemePalette(theme: SiteTheme, primaryHex: string, secondaryHex: string, bgHex: string) {
    const key = `${theme}|${primaryHex}|${secondaryHex}|${bgHex}`
    if (key === this.lastPaletteKey) return
    this.lastPaletteKey = key

    const themeChanged = this.theme !== theme
    this.theme = theme
    this.accentPrimaryHex = primaryHex
    this.accentSecondaryHex = secondaryHex
    this.fogBgHex = bgHex

    if (!this.renderer || !this.scene || !this.rig) return

    this.updateSceneBackdrop(theme, bgHex)
    this.syncLightRig(theme)
    this.rimLightCyan?.color.set(primaryHex)
    this.rimLightBlue?.color.set(secondaryHex)

    // O(1) instant swap from dual PMREM cache (zero GPU re-bake stutter)
    if (themeChanged && this.envCache) {
      this.scene.environment = this.envCache.get(theme)
    }

    this.rig.applyTheme(theme, primaryHex, secondaryHex)
    this.rig.applyMaterialMode(this.materialMode, theme)
    this.wake(2)
  }

  public setTheme(theme: SiteTheme) {
    this.setThemePalette(theme, this.accentPrimaryHex, this.accentSecondaryHex, this.fogBgHex)
  }

  public setMaterialMode(mode: MaterialModeId) {
    if (this.materialMode === mode) return
    this.materialMode = mode
    if (!this.rig) return
    this.rig.applyMaterialMode(mode, this.theme)
    this.wake(2)
  }

  public setPreset(preset: CameraPresetId): number {
    this.preset = preset
    const goal = CAMERA_PRESETS[preset]
    this.targetAzimuth = goal.azimuth
    this.targetPolar = goal.polar
    this.targetDistance = goal.distance
    this.goalTarget.copy(goal.target)

    if (preset === 'storage') {
      this.targetExplode = Math.max(this.targetExplode, 0.86)
    } else if (preset === 'overview') {
      this.targetExplode = 0.08
    } else if (preset === 'workstation') {
      this.targetExplode = 0.12
    }
    this.wake(2)
    return this.targetExplode
  }

  public setExplode(value: number) {
    this.targetExplode = THREE.MathUtils.clamp(value, 0, 1)
    this.wake(2)
  }

  public setAutoRotate(enabled: boolean) {
    this.autoRotate = enabled
    if (enabled) this.wake(1)
  }

  public setFocusedWafer(waferIdx: number | null) {
    this.focusedWafer = waferIdx
    if (waferIdx !== null) {
      this.preset = 'storage'
      this.targetExplode = 0.92
      this.targetAzimuth = 0.64
      this.targetPolar = 1.26
      this.targetDistance = 6.2
      this.goalTarget.set(0, -0.35 - waferIdx * 0.44, 0.25)
    }
    this.wake(2)
  }

  public setPureMode(enabled: boolean) {
    if (this.pureMode === enabled) return
    this.pureMode = enabled
    if (this.renderer) {
      this.renderer.domElement.style.touchAction = enabled ? 'none' : 'pan-y'
    }
    this.handleResize()
  }

  public setRTLLayout(enabled: boolean) {
    if (this.rtlLayout === enabled) return
    this.rtlLayout = enabled
    this.handleResize()
  }

  public setTimeScale(scale: number) {
    const next = THREE.MathUtils.clamp(scale, 0, 2.5)
    if (next === this.timeScale) return
    this.timeScale = next
    this.wake(2)
  }

  public captureSnapshot(): string | null {
    if (!this.renderer || !this.scene || !this.camera || this.disposed) return null
    this.renderer.render(this.scene, this.camera)
    return this.renderer.domElement.toDataURL('image/png')
  }

  private getZoomBounds(): [number, number] {
    return this.pureMode ? [2.65, 12.8] : [3.6, 11.5]
  }

  public zoomBy(delta: number) {
    const [minD, maxD] = this.getZoomBounds()
    this.targetDistance = THREE.MathUtils.clamp(this.targetDistance + delta, minD, maxD)
    this.wake(2)
  }

  public zoomIn(step = 0.95) {
    this.zoomBy(-Math.abs(step))
  }

  public zoomOut(step = 0.95) {
    this.zoomBy(Math.abs(step))
  }

  public resetView() {
    this.focusedWafer = null
    this.targetExplode = 0.08
    this.setPreset('overview')
  }

  public setDisplayScreen(screenId: DisplayScreenId) {
    if (!this.renderer || !this.rig || this.disposed) return
    if (this.activeDisplayScreen === screenId) return
    const reqId = ++this.displayScreenReqId
    this.activeDisplayScreen = screenId

    const cached = this.screenTextureCache.get(screenId)
    if (cached) {
      this.rig.setDisplayTexture(screenId, cached)
      this.wake(2)
      return
    }
    const url = SCREEN_PATHS[screenId]
    const img = new Image()
    img.crossOrigin = 'anonymous'
    img.decoding = 'async'
    img.onload = () => {
      if (this.disposed || !this.rig) return
      let tex = this.screenTextureCache.get(screenId)
      if (!tex) {
        tex = new THREE.Texture(img)
        tex.colorSpace = THREE.SRGBColorSpace
        tex.anisotropy = this.renderer
          ? Math.min(16, this.renderer.capabilities.getMaxAnisotropy())
          : 8
        tex.generateMipmaps = true
        tex.minFilter = THREE.LinearMipmapLinearFilter
        tex.magFilter = THREE.LinearFilter
        tex.needsUpdate = true
        this.screenTextureCache.set(screenId, tex)
      }
      if (reqId !== this.displayScreenReqId || this.activeDisplayScreen !== screenId) {
        return
      }
      this.rig.setDisplayTexture(screenId, tex)
      this.wake(2)
    }
    img.src = url
  }

  public syncHotspotsNow() {
    if (this.disposed || !this.renderer || !this.camera) return
    this.emitHotspots(performance.now(), true)
  }

  private getFirstTwoTouchPointers(): [{ x: number; y: number }, { x: number; y: number }] | null {
    const it = this.activeTouchPointers.values()
    const first = it.next().value
    const second = it.next().value
    if (!first || !second) return null
    return [first, second]
  }

  private applyPanDelta(dx: number, dy: number, speedFactor = 0.0014) {
    if (!this.camera) return
    const panSpeed = this.currentDistance * speedFactor
    this.camera.matrixWorld.extractBasis(this.panRight, this.panUp, this.projVec)
    this.goalTarget.addScaledVector(this.panRight, -dx * panSpeed)
    this.goalTarget.addScaledVector(this.panUp, dy * panSpeed)
    this.goalTarget.x = THREE.MathUtils.clamp(this.goalTarget.x, -4.5, 4.5)
    this.goalTarget.y = THREE.MathUtils.clamp(this.goalTarget.y, -3.5, 3.5)
    this.goalTarget.z = THREE.MathUtils.clamp(this.goalTarget.z, -4.5, 4.5)
  }

  private onPointerDown = (ev: PointerEvent) => {
    if (!this.renderer) return

    if (ev.pointerType === 'touch') {
      this.activeTouchPointers.set(ev.pointerId, { x: ev.clientX, y: ev.clientY })
      try {
        this.renderer.domElement.setPointerCapture(ev.pointerId)
      } catch {
        // Ignore synthetic pointer capture error
      }

      if (this.activeTouchPointers.size === 1) {
        this.isDragging = true
        this.isPanning = false
        this.isPinching = false
        this.lastPinchDistance = 0
        this.pointerId = ev.pointerId
        this.lastPointerX = ev.clientX
        this.lastPointerY = ev.clientY
      } else {
        const pair = this.getFirstTwoTouchPointers()
        if (pair) {
          const [p1, p2] = pair
          this.isDragging = true
          this.isPanning = false
          this.isPinching = true
          this.pointerId = null
          this.lastPinchDistance = Math.hypot(p2.x - p1.x, p2.y - p1.y)
          this.lastPinchMidX = (p1.x + p2.x) * 0.5
          this.lastPinchMidY = (p1.y + p2.y) * 0.5
        }
      }
      this.wake(2)
      return
    }

    const rightOrMiddle = ev.button === 2 || ev.button === 1 || (ev.button === 0 && ev.shiftKey)
    if (ev.pointerType === 'mouse' && ev.button !== 0 && !rightOrMiddle) return
    this.isDragging = true
    this.isPanning = this.pureMode && rightOrMiddle
    this.pointerId = ev.pointerId
    this.lastPointerX = ev.clientX
    this.lastPointerY = ev.clientY
    this.renderer.domElement.style.cursor = this.isPanning ? 'move' : 'grabbing'
    try {
      this.renderer.domElement.setPointerCapture(ev.pointerId)
    } catch {
      // Ignore synthetic pointer capture error
    }
    this.wake(2)
  }

  private onPointerMove = (ev: PointerEvent) => {
    if (ev.pointerType === 'touch' || this.activeTouchPointers.has(ev.pointerId)) {
      if (!this.activeTouchPointers.has(ev.pointerId)) return
      this.activeTouchPointers.set(ev.pointerId, { x: ev.clientX, y: ev.clientY })

      if (this.activeTouchPointers.size >= 2) {
        const pair = this.getFirstTwoTouchPointers()
        if (!pair) return
        const [p1, p2] = pair
        const dist = Math.hypot(p2.x - p1.x, p2.y - p1.y)
        const midX = (p1.x + p2.x) * 0.5
        const midY = (p1.y + p2.y) * 0.5

        if (!this.isPinching || this.lastPinchDistance <= 4) {
          this.isPinching = true
          this.lastPinchDistance = dist
          this.lastPinchMidX = midX
          this.lastPinchMidY = midY
          return
        }

        if (dist > 4) {
          const ratio = THREE.MathUtils.clamp(this.lastPinchDistance / dist, 0.65, 1.5)
          const [minD, maxD] = this.getZoomBounds()
          this.targetDistance = THREE.MathUtils.clamp(this.targetDistance * ratio, minD, maxD)
        }

        const midDx = midX - this.lastPinchMidX
        const midDy = midY - this.lastPinchMidY
        if (this.pureMode && (midDx !== 0 || midDy !== 0)) {
          this.applyPanDelta(midDx, midDy, 0.0015)
        }

        this.lastPinchDistance = dist
        this.lastPinchMidX = midX
        this.lastPinchMidY = midY
        this.wake(2)
        return
      }

      if (this.isPinching || !this.isDragging || ev.pointerId !== this.pointerId) return
      const dx = ev.clientX - this.lastPointerX
      const dy = ev.clientY - this.lastPointerY
      this.lastPointerX = ev.clientX
      this.lastPointerY = ev.clientY
      this.targetAzimuth -= dx * 0.0075
      this.targetPolar = THREE.MathUtils.clamp(this.targetPolar - dy * 0.0062, 0.18, 1.92)
      this.wake(2)
      return
    }

    if (!this.isDragging || ev.pointerId !== this.pointerId) return
    const dx = ev.clientX - this.lastPointerX
    const dy = ev.clientY - this.lastPointerY
    this.lastPointerX = ev.clientX
    this.lastPointerY = ev.clientY

    if (this.isPanning) {
      this.applyPanDelta(dx, dy, 0.0014)
      this.wake(2)
      return
    }

    this.targetAzimuth -= dx * 0.0075
    this.targetPolar = THREE.MathUtils.clamp(this.targetPolar - dy * 0.0062, 0.18, 1.92)
    this.wake(2)
  }

  private onPointerUp = (ev: PointerEvent) => {
    if (this.activeTouchPointers.has(ev.pointerId)) {
      this.activeTouchPointers.delete(ev.pointerId)
      if (this.renderer) {
        try {
          this.renderer.domElement.releasePointerCapture(ev.pointerId)
        } catch {
          // Ignore release errors
        }
      }

      if (this.activeTouchPointers.size === 0) {
        this.isDragging = false
        this.isPanning = false
        this.isPinching = false
        this.lastPinchDistance = 0
        this.pointerId = null
      } else if (this.activeTouchPointers.size === 1) {
        const remaining = this.activeTouchPointers.entries().next().value
        if (remaining) {
          const [remId, remPos] = remaining
          this.isPinching = false
          this.lastPinchDistance = 0
          this.isDragging = true
          this.isPanning = false
          this.pointerId = remId
          this.lastPointerX = remPos.x
          this.lastPointerY = remPos.y
        }
      } else {
        const pair = this.getFirstTwoTouchPointers()
        if (pair) {
          const [p1, p2] = pair
          this.isPinching = true
          this.lastPinchDistance = Math.hypot(p2.x - p1.x, p2.y - p1.y)
          this.lastPinchMidX = (p1.x + p2.x) * 0.5
          this.lastPinchMidY = (p1.y + p2.y) * 0.5
        }
      }
      this.wake(2)
      return
    }

    if (ev.pointerId !== this.pointerId) return
    this.isDragging = false
    this.isPanning = false
    this.pointerId = null
    if (this.renderer) {
      this.renderer.domElement.style.cursor = 'grab'
      try {
        this.renderer.domElement.releasePointerCapture(ev.pointerId)
      } catch {
        // Ignore release errors
      }
    }
    this.wake(2)
  }

  private onContextMenu = (ev: MouseEvent) => {
    if (this.pureMode) {
      ev.preventDefault()
    }
  }

  private onDoubleClick = () => {
    if (this.pureMode) {
      this.resetView()
    }
  }

  private onWheel = (ev: WheelEvent) => {
    if (!this.pureMode && !ev.shiftKey && !ev.ctrlKey) return
    ev.preventDefault()
    this.zoomBy(ev.deltaY * 0.0042)
  }

  private onVisibilityChange = () => {
    this.isTabVisible = !document.hidden
    if (!this.isTabVisible) {
      this.activeTouchPointers.clear()
      this.isDragging = false
      this.isPanning = false
      this.isPinching = false
      this.lastPinchDistance = 0
      this.pointerId = null
      this.stopLoop()
    } else if (this.isVisible && !this.disposed) {
      this.wake(2)
    }
  }

  private handleResize() {
    if (!this.renderer || !this.camera || this.disposed) return
    const w = Math.max(this.container.clientWidth, 320)
    const h = Math.max(this.container.clientHeight, 320)
    this.camera.aspect = w / h
    this.applyResponsiveCameraOffset(w, h)
    this.camera.updateProjectionMatrix()
    this.renderer.setSize(w, h, false)
    this.wake(2)
  }

  private bindEvents() {
    const dom = this.renderer?.domElement
    if (!dom || this.eventsBound) return
    this.eventsBound = true

    dom.addEventListener('pointerdown', this.onPointerDown)
    window.addEventListener('pointermove', this.onPointerMove)
    window.addEventListener('pointerup', this.onPointerUp)
    window.addEventListener('pointercancel', this.onPointerUp)
    dom.addEventListener('wheel', this.onWheel, { passive: false })
    dom.addEventListener('contextmenu', this.onContextMenu)
    dom.addEventListener('dblclick', this.onDoubleClick)
    document.addEventListener('visibilitychange', this.onVisibilityChange)

    this.resizeObserver = new ResizeObserver(() => this.handleResize())
    this.resizeObserver.observe(this.container)

    this.intersectionObserver = new IntersectionObserver(
      (entries) => {
        const entry = entries[0]
        const nextVisible = entry ? entry.isIntersecting : true
        if (nextVisible === this.isVisible) return
        this.isVisible = nextVisible
        if (!this.isVisible) {
          this.stopLoop()
        } else if (this.isTabVisible && !this.disposed) {
          this.wake(2)
        }
      },
      { threshold: 0.02 }
    )
    this.intersectionObserver.observe(this.container)
  }

  private emitHotspots(now: number, force = false) {
    if (!this.callbacks.onHotspots || !this.camera) return
    if (!force && now - this.lastHotspotAt < 16) return
    this.lastHotspotAt = now

    const width = this.container.clientWidth
    const height = this.container.clientHeight
    if (width <= 0 || height <= 0) return

    const isDesktop = width >= 1024
    for (let i = 0; i < this.hotspotEntries.length; i++) {
      const anchor = this.hotspotEntries[i][1]
      const slot = this.projectedHotspots[i]
      anchor.getWorldPosition(this.projVec)
      this.projVec.project(this.camera)
      const sx = (this.projVec.x * 0.5 + 0.5) * width
      const sy = (-this.projVec.y * 0.5 + 0.5) * height

      const inEditorial =
        !this.pureMode &&
        isDesktop &&
        sy < 560 &&
        (this.rtlLayout ? sx > width - 525 : sx < 525)
      const inTopTelemetry = sx > width - 440 && sy < 78
      const inBounds = sx >= 56 && sx <= width - 56 && sy >= 44 && sy <= height - 44

      slot.x = sx
      slot.y = sy
      slot.depth = this.projVec.z
      slot.visible =
        this.projVec.z >= -1 &&
        this.projVec.z <= 1 &&
        inBounds &&
        !inEditorial &&
        !inTopTelemetry
    }

    this.callbacks.onHotspots(this.projectedHotspots)
  }

  private isKinematicsSettled(): boolean {
    const targetWorkstation = this.preset === 'workstation' ? 1 : 0
    return (
      Math.abs(this.targetAzimuth - this.currentAzimuth) < 1e-4 &&
      Math.abs(this.targetPolar - this.currentPolar) < 1e-4 &&
      Math.abs(this.targetDistance - this.currentDistance) < 1e-4 &&
      this.currentTarget.distanceToSquared(this.goalTarget) < 1e-8 &&
      Math.abs(this.targetExplode - this.currentExplode) < 1e-4 &&
      Math.abs(targetWorkstation - this.workstationEmphasis) < 1e-4
    )
  }

  private stopLoop() {
    if (this.rafId !== 0) {
      window.cancelAnimationFrame(this.rafId)
      this.rafId = 0
    }
  }

  private wake(dirtyFrames = 2) {
    this.dirtyFrames = Math.max(this.dirtyFrames, dirtyFrames)
    if (this.disposed || !this.renderer || !this.isVisible || !this.isTabVisible) {
      return
    }
    if (this.rafId === 0) {
      this.timer.reset()
      this.frameCounter = 0
      this.lastTelemetryAt = performance.now()
      this.rafId = window.requestAnimationFrame(this.tick)
    }
  }

  private tick = () => {
    this.rafId = 0
    if (
      this.disposed ||
      !this.renderer ||
      !this.scene ||
      !this.camera ||
      !this.rig ||
      !this.isVisible ||
      !this.isTabVisible
    ) {
      return
    }

    this.timer.update()
    const dt = Math.min(Math.max(this.timer.getDelta(), 0), 0.05)
    this.elapsed += dt * this.timeScale

    // Smooth gentle auto-orbit when idle (paused in workstation mode, dragging/pinching, or frozen flow)
    if (
      this.autoRotate &&
      !this.isDragging &&
      !this.isPinching &&
      this.preset !== 'workstation' &&
      this.timeScale > 0
    ) {
      this.targetAzimuth += dt * 0.17 * this.timeScale
    }

    // Exponential spring damping with clean epsilon snapping for deterministic idle stop
    const damp = 1 - Math.exp(-dt * 6.5)
    const expDamp = 1 - Math.exp(-dt * 5.8)
    const wsDamp = 1 - Math.exp(-dt * 5.2)

    if (Math.abs(this.targetAzimuth - this.currentAzimuth) < 1e-4) {
      this.currentAzimuth = this.targetAzimuth
    } else {
      this.currentAzimuth += (this.targetAzimuth - this.currentAzimuth) * damp
    }

    if (Math.abs(this.targetPolar - this.currentPolar) < 1e-4) {
      this.currentPolar = this.targetPolar
    } else {
      this.currentPolar += (this.targetPolar - this.currentPolar) * damp
    }

    if (Math.abs(this.targetDistance - this.currentDistance) < 1e-4) {
      this.currentDistance = this.targetDistance
    } else {
      this.currentDistance += (this.targetDistance - this.currentDistance) * damp
    }

    if (this.currentTarget.distanceToSquared(this.goalTarget) < 1e-8) {
      this.currentTarget.copy(this.goalTarget)
    } else {
      this.currentTarget.lerp(this.goalTarget, damp)
    }

    if (Math.abs(this.targetExplode - this.currentExplode) < 1e-4) {
      this.currentExplode = this.targetExplode
    } else {
      this.currentExplode += (this.targetExplode - this.currentExplode) * expDamp
    }

    const targetWorkstation = this.preset === 'workstation' ? 1 : 0
    if (Math.abs(targetWorkstation - this.workstationEmphasis) < 1e-4) {
      this.workstationEmphasis = targetWorkstation
    } else {
      this.workstationEmphasis += (targetWorkstation - this.workstationEmphasis) * wsDamp
    }

    // Spherical to Cartesian camera placement
    const sinP = Math.sin(this.currentPolar)
    this.camera.position.set(
      this.currentTarget.x + this.currentDistance * sinP * Math.sin(this.currentAzimuth),
      this.currentTarget.y + this.currentDistance * Math.cos(this.currentPolar),
      this.currentTarget.z + this.currentDistance * sinP * Math.cos(this.currentAzimuth)
    )
    this.camera.lookAt(this.currentTarget)

    // Update procedural 3D hardware rig
    this.rig.update(this.elapsed, this.currentExplode, this.focusedWafer, this.workstationEmphasis, dt)

    this.renderer.render(this.scene, this.camera)

    if (this.dirtyFrames > 0) {
      this.dirtyFrames--
    }

    const needsContinue =
      this.timeScale > 0 ||
      this.isDragging ||
      this.isPinching ||
      this.dirtyFrames > 0 ||
      !this.isKinematicsSettled() ||
      !this.rig.isSettled()

    const now = performance.now()
    // Force an exact hotspot projection on the final settled frame before rAF sleeps
    this.emitHotspots(now, !needsContinue)

    this.frameCounter++
    if ((this.frameCounter >= 8 && now - this.lastTelemetryAt >= 650) || (!needsContinue && this.frameCounter > 0)) {
      const elapsedMs = Math.max(now - this.lastTelemetryAt, 1)
      const fps = Math.min(240, Math.max(15, Math.round((this.frameCounter * 1000) / elapsedMs)))
      this.frameCounter = 0
      this.lastTelemetryAt = now
      this.callbacks.onTelemetry?.({
        fps,
        triangles: this.renderer.info.render.triangles,
        drawCalls: this.renderer.info.render.calls,
        rendererLabel: this.rendererLabel,
        webglSupported: true,
      })
    }

    if (needsContinue) {
      this.rafId = window.requestAnimationFrame(this.tick)
    }
  }

  public dispose() {
    this.disposed = true
    this.stopLoop()
    this.timer.dispose()
    this.cancelOppositeEnvWarm()
    this.activeTouchPointers.clear()

    if (this.eventsBound) {
      this.eventsBound = false
      const dom = this.renderer?.domElement
      if (dom) {
        dom.removeEventListener('pointerdown', this.onPointerDown)
        dom.removeEventListener('wheel', this.onWheel)
        dom.removeEventListener('contextmenu', this.onContextMenu)
        dom.removeEventListener('dblclick', this.onDoubleClick)
      }
      window.removeEventListener('pointermove', this.onPointerMove)
      window.removeEventListener('pointerup', this.onPointerUp)
      window.removeEventListener('pointercancel', this.onPointerUp)
      document.removeEventListener('visibilitychange', this.onVisibilityChange)
    }

    this.resizeObserver?.disconnect()
    this.resizeObserver = null
    this.intersectionObserver?.disconnect()
    this.intersectionObserver = null

    this.screenTextureCache.forEach((tex) => tex.dispose())
    this.screenTextureCache.clear()
    this.envCache?.dispose()
    this.envCache = null
    this.rig?.dispose()
    this.rig = null
    this.scene = null
    this.camera = null
    this.hemiLight = null
    this.keyLight = null
    this.rimLightCyan = null
    this.rimLightBlue = null
    this.renderer?.dispose()
    this.renderer = null
  }
}
