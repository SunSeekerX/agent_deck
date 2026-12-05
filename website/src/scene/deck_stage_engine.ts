import * as THREE from 'three'
import { buildNexusRig, type NexusRigHandle } from './nexus_rig_builder'
import { buildStudioEnvironment } from './studio_env'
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
    azimuth: 0.52,
    polar: 1.06,
    distance: 7.85,
    target: new THREE.Vector3(0.25, -0.1, -0.1),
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
    polar: 1.50,
    distance: 5.55,
    target: new THREE.Vector3(0.0, 0.54, 2.55),
  },
  blueprint: {
    azimuth: 0.0,
    polar: 0.30,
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
  onHotspots?: (hotspots: ProjectedHotspot[]) => void
}

/**
 * Self-contained high-performance Three.js 3D Stage Engine.
 * Features spring-damped orbit controls, preset choreography, dynamic studio PMREM lighting,
 * zero-allocation per-frame projection of 3D HUD hotspots, and automatic offscreen pausing.
 */
export class DeckStageEngine {
  private container: HTMLElement
  private callbacks: DeckStageCallbacks
  private renderer: THREE.WebGLRenderer | null = null
  private scene: THREE.Scene
  private camera: THREE.PerspectiveCamera
  private rig: NexusRigHandle
  private envRenderTarget: THREE.WebGLRenderTarget | null = null
  private screenTextureCache = new Map<DisplayScreenId, THREE.Texture>()
  private activeDisplayScreen: DisplayScreenId = 'agents_dark'
  private displayScreenReqId = 0

  // Lights updated dynamically with theme
  private hemiLight: THREE.HemisphereLight
  private keyLight: THREE.DirectionalLight
  private rimLightCyan: THREE.PointLight
  private rimLightBlue: THREE.PointLight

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
  private targetExplode = 0.08
  private currentExplode = 0.08
  private autoRotate = true
  private focusedWafer: number | null = null
  private workstationEmphasis = 0
  private pureMode = false
  private timeScale = 1.0

  // Pointer drag / pan state
  private isDragging = false
  private isPanning = false
  private lastPointerX = 0
  private lastPointerY = 0
  private pointerId: number | null = null
  private panRight = new THREE.Vector3()
  private panUp = new THREE.Vector3()

  // Lifecycle & telemetry
  private rafId = 0
  private clock = new THREE.Clock()
  private elapsed = 0
  private isVisible = true
  private isTabVisible = true
  private disposed = false
  private frameCounter = 0
  private lastTelemetryAt = 0
  private lastHotspotAt = 0
  private resizeObserver: ResizeObserver | null = null
  private intersectionObserver: IntersectionObserver | null = null

  // Pre-allocated vector for hotspot 3D->2D projection
  private projVec = new THREE.Vector3()
  private rendererLabel = 'WebGL2 PBR'

  constructor(container: HTMLElement, initialTheme: SiteTheme, callbacks: DeckStageCallbacks = {}) {
    this.container = container
    this.theme = initialTheme
    this.callbacks = callbacks

    this.scene = new THREE.Scene()
    this.updateSceneBackdrop(initialTheme)

    const width = Math.max(container.clientWidth, 320)
    const height = Math.max(container.clientHeight, 320)
    this.camera = new THREE.PerspectiveCamera(40, width / height, 0.1, 80)
    this.applyResponsiveCameraOffset(width, height)

    // Lighting rig
    this.hemiLight = new THREE.HemisphereLight(0xdbeafe, 0x090f1d, 0.9)
    this.scene.add(this.hemiLight)

    this.keyLight = new THREE.DirectionalLight(0xffffff, 2.2)
    this.keyLight.position.set(5.5, 9.0, 6.5)
    this.scene.add(this.keyLight)

    this.rimLightCyan = new THREE.PointLight(0x38dcfa, 18, 22, 1.8)
    this.rimLightCyan.position.set(4.5, 2.2, 3.5)
    this.scene.add(this.rimLightCyan)

    this.rimLightBlue = new THREE.PointLight(0x3b82f6, 16, 22, 1.8)
    this.rimLightBlue.position.set(-4.8, 1.5, -3.5)
    this.scene.add(this.rimLightBlue)

    // Initialize WebGLRenderer with graceful failure handling
    try {
      const renderer = new THREE.WebGLRenderer({
        antialias: true,
        alpha: true,
        powerPreference: 'high-performance',
      })
      renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 2))
      renderer.setSize(width, height, false)
      renderer.toneMapping = THREE.ACESFilmicToneMapping
      renderer.toneMappingExposure = initialTheme === 'light' ? 1.15 : 1.08
      renderer.outputColorSpace = THREE.SRGBColorSpace

      const canvas = renderer.domElement
      canvas.style.width = '100%'
      canvas.style.height = '100%'
      canvas.style.display = 'block'
      canvas.style.touchAction = 'pan-y'
      canvas.style.cursor = 'grab'
      container.innerHTML = ''
      container.appendChild(canvas)

      this.renderer = renderer
      const gl = renderer.getContext()
      this.rendererLabel = gl instanceof WebGL2RenderingContext ? 'WebGL2 ACES PBR' : 'WebGL1 PBR'

      this.envRenderTarget = buildStudioEnvironment(renderer, initialTheme)
      this.scene.environment = this.envRenderTarget.texture
    } catch {
      this.renderer = null
      this.callbacks.onTelemetry?.({
        fps: 0,
        triangles: 0,
        drawCalls: 0,
        rendererLabel: 'Fallback 2D',
        webglSupported: false,
      })
    }

    // Build procedural Nexus Rig MK-I
    this.rig = buildNexusRig(initialTheme)
    this.scene.add(this.rig.root)

    // Respect OS reduced-motion preference initially
    if (window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
      this.autoRotate = false
    }

    // Load default real GPU screenshot onto floating display
    this.setDisplayScreen(initialTheme === 'light' ? 'agents_light' : 'agents_dark')
    this.syncLightRig(initialTheme)

    if (this.renderer) {
      this.bindEvents()
      this.startLoop()
    }
  }

  private applyResponsiveCameraOffset(width: number, height: number) {
    // In Pure 3D Studio mode or on narrow screens, center the 3D Nexus Rig dead-middle.
    // On desktop hero viewports (including 2K/4K/ultrawide), offset cleanly rightward so
    // the sculpture breathes beside the left editorial typography without sliding off-screen.
    if (this.pureMode || width < 1024) {
      this.camera.clearViewOffset()
    } else {
      const shiftPx = Math.round(Math.min(width * 0.145, 290))
      this.camera.setViewOffset(width, height, -shiftPx, 0, width, height)
    }
  }

  private updateSceneBackdrop(theme: SiteTheme, customBgHex?: string) {
    const bgColor = new THREE.Color(customBgHex || (theme === 'light' ? '#e7ecf4' : '#060911'))
    this.scene.fog = new THREE.FogExp2(bgColor.getHex(), theme === 'light' ? 0.013 : 0.042)
  }

  private syncLightRig(theme: SiteTheme) {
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

  public setThemePalette(theme: SiteTheme, primaryHex: string, secondaryHex: string, bgHex: string) {
    const themeChanged = this.theme !== theme
    this.theme = theme
    this.accentPrimaryHex = primaryHex
    this.accentSecondaryHex = secondaryHex
    this.fogBgHex = bgHex

    this.updateSceneBackdrop(theme, bgHex)
    this.syncLightRig(theme)
    this.rimLightCyan.color.set(primaryHex)
    this.rimLightBlue.color.set(secondaryHex)

    if (themeChanged && this.renderer) {
      const nextEnv = buildStudioEnvironment(this.renderer, theme)
      this.scene.environment = nextEnv.texture
      this.envRenderTarget?.dispose()
      this.envRenderTarget = nextEnv
    }

    this.rig.applyTheme(theme, primaryHex, secondaryHex)
    this.rig.applyMaterialMode(this.materialMode, theme)
  }

  public setTheme(theme: SiteTheme) {
    this.setThemePalette(theme, this.accentPrimaryHex, this.accentSecondaryHex, this.fogBgHex)
  }

  public setMaterialMode(mode: MaterialModeId) {
    this.materialMode = mode
    this.rig.applyMaterialMode(mode, this.theme)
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
    return this.targetExplode
  }

  public setExplode(value: number) {
    this.targetExplode = THREE.MathUtils.clamp(value, 0, 1)
  }

  public setAutoRotate(enabled: boolean) {
    this.autoRotate = enabled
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
  }

  public setPureMode(enabled: boolean) {
    if (this.pureMode === enabled) return
    this.pureMode = enabled
    if (this.renderer) {
      this.renderer.domElement.style.touchAction = enabled ? 'none' : 'pan-y'
    }
    this.handleResize()
  }

  public setTimeScale(scale: number) {
    this.timeScale = THREE.MathUtils.clamp(scale, 0, 2.5)
  }

  public captureSnapshot(): string | null {
    if (!this.renderer || this.disposed) return null
    this.renderer.render(this.scene, this.camera)
    return this.renderer.domElement.toDataURL('image/png')
  }

  public zoomBy(delta: number) {
    const minD = this.pureMode ? 2.65 : 3.6
    const maxD = this.pureMode ? 12.8 : 11.5
    this.targetDistance = THREE.MathUtils.clamp(this.targetDistance + delta, minD, maxD)
  }

  public resetView() {
    this.focusedWafer = null
    this.targetExplode = 0.08
    this.setPreset('overview')
  }

  public setDisplayScreen(screenId: DisplayScreenId) {
    const reqId = ++this.displayScreenReqId
    this.activeDisplayScreen = screenId

    const cached = this.screenTextureCache.get(screenId)
    if (cached) {
      this.rig.setDisplayTexture(screenId, cached)
      return
    }
    const url = SCREEN_PATHS[screenId]
    const img = new Image()
    img.crossOrigin = 'anonymous'
    img.decoding = 'async'
    img.onload = () => {
      if (this.disposed) return
      let tex = this.screenTextureCache.get(screenId)
      if (!tex) {
        tex = new THREE.Texture(img)
        tex.colorSpace = THREE.SRGBColorSpace
        tex.anisotropy = this.renderer ? Math.min(16, this.renderer.capabilities.getMaxAnisotropy()) : 8
        tex.generateMipmaps = true
        tex.minFilter = THREE.LinearMipmapLinearFilter
        tex.magFilter = THREE.LinearFilter
        tex.needsUpdate = true
        this.screenTextureCache.set(screenId, tex)
      }
      // Guard against stale async image arrivals overwriting a newer user/theme screen selection
      if (reqId !== this.displayScreenReqId || this.activeDisplayScreen !== screenId) {
        return
      }
      this.rig.setDisplayTexture(screenId, tex)
    }
    img.src = url
  }

  private onPointerDown = (ev: PointerEvent) => {
    if (!this.renderer) return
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
  }

  private onPointerMove = (ev: PointerEvent) => {
    if (!this.isDragging || ev.pointerId !== this.pointerId) return
    const dx = ev.clientX - this.lastPointerX
    const dy = ev.clientY - this.lastPointerY
    this.lastPointerX = ev.clientX
    this.lastPointerY = ev.clientY

    if (this.isPanning) {
      const panSpeed = this.currentDistance * 0.0014
      this.camera.matrixWorld.extractBasis(this.panRight, this.panUp, this.projVec)
      this.goalTarget.addScaledVector(this.panRight, -dx * panSpeed)
      this.goalTarget.addScaledVector(this.panUp, dy * panSpeed)
      this.goalTarget.x = THREE.MathUtils.clamp(this.goalTarget.x, -4.5, 4.5)
      this.goalTarget.y = THREE.MathUtils.clamp(this.goalTarget.y, -3.5, 3.5)
      this.goalTarget.z = THREE.MathUtils.clamp(this.goalTarget.z, -4.5, 4.5)
      return
    }

    this.targetAzimuth -= dx * 0.0075
    this.targetPolar = THREE.MathUtils.clamp(this.targetPolar - dy * 0.0062, 0.18, 1.92)
  }

  private onPointerUp = (ev: PointerEvent) => {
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
    // In Pure 3D Studio mode, direct mouse-wheel zooms smoothly without modifier keys.
    // On normal landing page, require Shift/Ctrl so normal vertical page scroll stays silky smooth.
    if (!this.pureMode && !ev.shiftKey && !ev.ctrlKey) return
    ev.preventDefault()
    this.zoomBy(ev.deltaY * 0.0042)
  }

  private onVisibilityChange = () => {
    this.isTabVisible = !document.hidden
    if (this.isTabVisible && this.isVisible && !this.disposed) {
      this.clock.getDelta()
    }
  }

  private handleResize() {
    if (!this.renderer || this.disposed) return
    const w = Math.max(this.container.clientWidth, 320)
    const h = Math.max(this.container.clientHeight, 320)
    this.camera.aspect = w / h
    this.applyResponsiveCameraOffset(w, h)
    this.camera.updateProjectionMatrix()
    this.renderer.setSize(w, h, false)
  }

  private bindEvents() {
    const dom = this.renderer?.domElement
    if (!dom) return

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
        this.isVisible = entry ? entry.isIntersecting : true
        if (this.isVisible) {
          this.clock.getDelta()
        }
      },
      { threshold: 0.02 }
    )
    this.intersectionObserver.observe(this.container)
  }

  private emitHotspots(now: number) {
    if (!this.callbacks.onHotspots || now - this.lastHotspotAt < 33) return
    this.lastHotspotAt = now

    const width = this.container.clientWidth
    const height = this.container.clientHeight
    if (width <= 0 || height <= 0) return

    const isDesktop = width >= 1024
    const results: ProjectedHotspot[] = []
    for (const [id, anchor] of Object.entries(this.rig.hotspots)) {
      anchor.getWorldPosition(this.projVec)
      this.projVec.project(this.camera)
      const sx = (this.projVec.x * 0.5 + 0.5) * width
      const sy = (-this.projVec.y * 0.5 + 0.5) * height

      // Keep hotspot pins strictly clear of desktop left editorial column & top-right telemetry HUD
      // In Pure 3D mode, there is no left editorial column so full viewport is open!
      const inLeftEditorial = !this.pureMode && isDesktop && sx < 525 && sy < 560
      const inTopTelemetry = sx > width - 440 && sy < 78
      const inBounds = sx >= 56 && sx <= width - 56 && sy >= 44 && sy <= height - 44

      const visible =
        this.projVec.z >= -1 &&
        this.projVec.z <= 1 &&
        inBounds &&
        !inLeftEditorial &&
        !inTopTelemetry

      results.push({
        id,
        x: sx,
        y: sy,
        visible,
        depth: this.projVec.z,
      })
    }

    this.callbacks.onHotspots(results)
  }

  private startLoop() {
    this.clock.start()
    this.lastTelemetryAt = performance.now()

    const tick = () => {
      if (this.disposed) return
      this.rafId = window.requestAnimationFrame(tick)

      if (!this.isVisible || !this.isTabVisible || !this.renderer) {
        return
      }

      const dt = Math.min(this.clock.getDelta(), 0.05)
      this.elapsed += dt * this.timeScale

      // Smooth gentle auto-orbit when idle (paused in workstation front-on mode or while dragging or time frozen)
      if (this.autoRotate && !this.isDragging && this.preset !== 'workstation' && this.timeScale > 0) {
        this.targetAzimuth += dt * 0.17 * this.timeScale
      }

      // Exponential spring damping for camera kinematics
      const damp = 1 - Math.exp(-dt * 6.5)
      this.currentAzimuth += (this.targetAzimuth - this.currentAzimuth) * damp
      this.currentPolar += (this.targetPolar - this.currentPolar) * damp
      this.currentDistance += (this.targetDistance - this.currentDistance) * damp
      this.currentTarget.lerp(this.goalTarget, damp)
      this.currentExplode += (this.targetExplode - this.currentExplode) * (1 - Math.exp(-dt * 5.8))

      const targetWorkstation = this.preset === 'workstation' ? 1 : 0
      this.workstationEmphasis += (targetWorkstation - this.workstationEmphasis) * (1 - Math.exp(-dt * 5.2))

      // Spherical to Cartesian camera placement
      const sinP = Math.sin(this.currentPolar)
      this.camera.position.set(
        this.currentTarget.x + this.currentDistance * sinP * Math.sin(this.currentAzimuth),
        this.currentTarget.y + this.currentDistance * Math.cos(this.currentPolar),
        this.currentTarget.z + this.currentDistance * sinP * Math.cos(this.currentAzimuth)
      )
      this.camera.lookAt(this.currentTarget)

      // Update procedural 3D hardware rig
      this.rig.update(this.elapsed, this.currentExplode, this.focusedWafer, this.workstationEmphasis)

      this.renderer.render(this.scene, this.camera)

      const now = performance.now()
      this.emitHotspots(now)

      this.frameCounter++
      if (this.frameCounter >= 8 && now - this.lastTelemetryAt >= 650) {
        const fps = Math.min(240, Math.max(15, Math.round((this.frameCounter * 1000) / Math.max(now - this.lastTelemetryAt, 1))))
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
    }

    this.rafId = window.requestAnimationFrame(tick)
  }

  public dispose() {
    this.disposed = true
    if (this.rafId) {
      window.cancelAnimationFrame(this.rafId)
    }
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

    this.resizeObserver?.disconnect()
    this.intersectionObserver?.disconnect()

    this.screenTextureCache.forEach((tex) => tex.dispose())
    this.screenTextureCache.clear()
    this.envRenderTarget?.dispose()
    this.envRenderTarget = null
    this.rig.dispose()
    this.renderer?.dispose()
    this.renderer = null
  }
}
