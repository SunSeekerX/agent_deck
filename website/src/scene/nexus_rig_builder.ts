import * as THREE from 'three'
import { DECK_LAYERS, OFFICIAL_PROTOCOLS } from '../data/architecture_data'
import {
  createAgentCapsAtlasTexture,
  createBrushedMetalTexture,
  createDialRingTexture,
  createInstantHomeScreenTexture,
  createWaferTextures,
} from './procedural_textures'
import {
  createCoreAuraMaterial,
  createFloorGridMaterial,
  createHologramMaterial,
  createParticleMaterial,
} from './shaders'
import type { DisplayScreenId, MaterialModeId, SiteTheme } from './types'

interface PacketTrack {
  curve: THREE.CatmullRomCurve3
  color: THREE.Color
  offset: number
  speed: number
  reverse: boolean
}

interface VerticalPulse {
  x: number
  z: number
  phase: number
  speed: number
  color: THREE.Color
}

interface SatelliteLayout {
  x: number
  z: number
  quat: THREE.Quaternion
}

export interface NexusRigOptions {
  initialTheme: SiteTheme
  primaryHex?: string
  secondaryHex?: string
  onTextureHydrated?: () => void
}

export interface NexusRigHandle {
  root: THREE.Group
  topGlassGroup: THREE.Group
  nexusCoreGroup: THREE.Group
  waferGroups: THREE.Group[]
  waferMaterials: THREE.MeshPhysicalMaterial[]
  heatsinkBaseGroup: THREE.Group
  fiberColsInst: THREE.InstancedMesh
  gyroOuter: THREE.Mesh
  gyroInner: THREE.Mesh
  orbitRingGroup: THREE.Group
  satellitePods: THREE.Group[]
  spatialDisplayGroup: THREE.Group
  displayScreenMat: THREE.MeshBasicMaterial
  floorGridMat: THREE.ShaderMaterial
  coreAuraMat: THREE.ShaderMaterial
  particleMat: THREE.ShaderMaterial
  hologramMat: THREE.ShaderMaterial
  hotspots: Record<string, THREE.Object3D>
  applyMaterialMode: (mode: MaterialModeId, theme: SiteTheme) => void
  applyTheme: (theme: SiteTheme, primaryHex?: string, secondaryHex?: string) => void
  setDisplayTexture: (screenId: DisplayScreenId, tex: THREE.Texture) => void
  update: (
    elapsed: number,
    explode: number,
    focusedWafer: number | null,
    workstationEmphasis: number,
    dt?: number
  ) => void
  isSettled: () => boolean
  dispose: () => void
}

function createSquircleShape(halfSize: number, cornerRadius: number): THREE.Shape {
  const s = new THREE.Shape()
  const w = halfSize
  const r = Math.min(cornerRadius, halfSize * 0.9)
  s.moveTo(-w + r, -w)
  s.lineTo(w - r, -w)
  s.quadraticCurveTo(w, -w, w, -w + r)
  s.lineTo(w, w - r)
  s.quadraticCurveTo(w, w, w - r, w)
  s.lineTo(-w + r, w)
  s.quadraticCurveTo(-w, w, -w, w - r)
  s.lineTo(-w, -w + r)
  s.quadraticCurveTo(-w, -w, -w + r, -w)
  return s
}

function createHollowSquircleShape(
  outerHalf: number,
  outerR: number,
  innerHalf: number,
  innerR: number
): THREE.Shape {
  const outer = createSquircleShape(outerHalf, outerR)
  const hole = new THREE.Path()
  const w = innerHalf
  const r = Math.min(innerR, innerHalf * 0.9)
  hole.moveTo(-w + r, -w)
  hole.lineTo(-w, -w + r)
  hole.lineTo(-w, w - r)
  hole.quadraticCurveTo(-w, w, -w + r, w)
  hole.lineTo(w - r, w)
  hole.quadraticCurveTo(w, w, w, w - r)
  hole.lineTo(w, -w + r)
  hole.quadraticCurveTo(w, -w, w - r, -w)
  hole.lineTo(-w + r, -w)
  outer.holes.push(hole)
  return outer
}

function createCapsuleShape(length: number, radius: number): THREE.Shape {
  const s = new THREE.Shape()
  const half = length * 0.5
  s.absarc(-half, 0, radius, Math.PI * 0.5, Math.PI * 1.5, false)
  s.lineTo(half, -radius)
  s.absarc(half, 0, radius, -Math.PI * 0.5, Math.PI * 0.5, false)
  s.lineTo(-half, radius)
  return s
}

/**
 * Merges multiple indexed BufferGeometries into a single vertex-colored BufferGeometry
 * so static multi-colored protocol fiber arcs render in 1 draw call instead of 6.
 */
function mergeColoredGeometries(
  parts: Array<{ geo: THREE.BufferGeometry; color: THREE.Color }>
): THREE.BufferGeometry {
  let totalVerts = 0
  let totalIndices = 0
  for (const { geo } of parts) {
    const pos = geo.getAttribute('position')
    totalVerts += pos.count
    totalIndices += geo.index ? geo.index.count : pos.count
  }

  const positions = new Float32Array(totalVerts * 3)
  const colors = new Float32Array(totalVerts * 3)
  const indices =
    totalVerts > 65535 ? new Uint32Array(totalIndices) : new Uint16Array(totalIndices)

  let vOffset = 0
  let iOffset = 0
  for (const { geo, color } of parts) {
    const pos = geo.getAttribute('position')
    const count = pos.count
    for (let i = 0; i < count; i++) {
      const dst = (vOffset + i) * 3
      positions[dst] = pos.getX(i)
      positions[dst + 1] = pos.getY(i)
      positions[dst + 2] = pos.getZ(i)
      colors[dst] = color.r
      colors[dst + 1] = color.g
      colors[dst + 2] = color.b
    }
    if (geo.index) {
      const srcIdx = geo.index.array
      for (let i = 0; i < srcIdx.length; i++) {
        indices[iOffset + i] = srcIdx[i] + vOffset
      }
      iOffset += srcIdx.length
    } else {
      for (let i = 0; i < count; i++) {
        indices[iOffset + i] = vOffset + i
      }
      iOffset += count
    }
    vOffset += count
    geo.dispose()
  }

  const merged = new THREE.BufferGeometry()
  merged.setAttribute('position', new THREE.BufferAttribute(positions, 3))
  merged.setAttribute('color', new THREE.BufferAttribute(colors, 3))
  merged.setIndex(new THREE.BufferAttribute(indices, 1))
  merged.computeBoundingSphere()
  return merged
}

const FLAGSHIP_SATELLITES = [
  { short: 'CLAUDE', color: '#F97316' },
  { short: 'CODEX', color: '#10B981' },
  { short: 'GEMINI', color: '#3B82F6' },
  { short: 'GROK', color: '#E2E8F0' },
  { short: 'OPENCODE', color: '#38DCFA' },
  { short: 'KIRO', color: '#A855F7' },
  { short: 'CURSOR', color: '#60A5FA' },
  { short: 'AGY', color: '#0EA5E9' },
]

const WAFER_PIN_COORDS: ReadonlyArray<readonly [number, number]> = [
  [-1.08, -1.08],
  [1.08, -1.08],
  [1.08, 1.08],
  [-1.08, 1.08],
]

const FIBER_COORDS: ReadonlyArray<readonly [number, number]> = [
  [-0.64, -0.64],
  [0.64, -0.64],
  [0.64, 0.64],
  [-0.64, 0.64],
]

export function buildNexusRig(options: NexusRigOptions): NexusRigHandle {
  const { initialTheme, primaryHex, secondaryHex, onTextureHydrated } = options
  const root = new THREE.Group()
  const brushedMap = createBrushedMetalTexture()
  const dialMap = createDialRingTexture()
  const capAtlasTex = createAgentCapsAtlasTexture(FLAGSHIP_SATELLITES)

  // Reusable math temporaries for zero per-frame allocations
  const tempPos = new THREE.Vector3()
  const tempNext = new THREE.Vector3()
  const tempQuat = new THREE.Quaternion()
  const identityQuat = new THREE.Quaternion()
  const tempScale = new THREE.Vector3(1, 1, 1)
  const unitScale = new THREE.Vector3(1, 1, 1)
  const tempMat = new THREE.Matrix4()
  const upVec = new THREE.Vector3(0, 1, 0)
  const dirVec = new THREE.Vector3()

  // Shared PBR material palette (mutated cleanly on theme / mode change)
  const chassisMetalMat = new THREE.MeshStandardMaterial({
    color: 0x111a2c,
    metalness: 0.86,
    roughness: 0.28,
    roughnessMap: brushedMap,
    bumpMap: brushedMap,
    bumpScale: 0.008,
    envMapIntensity: 1.35,
  })

  const darkTrimMat = new THREE.MeshStandardMaterial({
    color: 0x0a101d,
    metalness: 0.78,
    roughness: 0.36,
    envMapIntensity: 1.1,
  })

  const boltMetalMat = new THREE.MeshStandardMaterial({
    color: 0xcbd5e1,
    metalness: 0.94,
    roughness: 0.16,
    envMapIntensity: 1.6,
  })

  // Crisp PBR clearcoat reflective optical glass (transmission: 0 avoids costly full-screen extra opaque scene pass)
  const sapphireGlassMat = new THREE.MeshPhysicalMaterial({
    color: 0xe0f2fe,
    metalness: 0.08,
    roughness: 0.04,
    transmission: 0,
    ior: 1.52,
    reflectivity: 1.0,
    transparent: true,
    opacity: 0.2,
    clearcoat: 1.0,
    clearcoatRoughness: 0.02,
    depthWrite: false,
    envMapIntensity: 2.25,
  })

  const opticalLightGuideMat = new THREE.MeshStandardMaterial({
    color: 0x38dcfa,
    emissive: 0x0ea5e9,
    emissiveIntensity: 2.0,
    metalness: 0.2,
    roughness: 0.2,
  })

  // Woven Nexus X materials faithful to app/internal/kit/appicon/icon.go
  const nexusPrimaryArmMat = new THREE.MeshPhysicalMaterial({
    color: 0xf4f8ff,
    emissive: 0xdbeafe,
    emissiveIntensity: 0.22,
    metalness: 0.18,
    roughness: 0.14,
    clearcoat: 1.0,
    clearcoatRoughness: 0.08,
    envMapIntensity: 1.5,
  })

  const nexusCyanArmMat = new THREE.MeshPhysicalMaterial({
    color: 0x38dcfa,
    emissive: 0x0ea5e9,
    emissiveIntensity: 1.65,
    metalness: 0.2,
    roughness: 0.12,
    clearcoat: 1.0,
    clearcoatRoughness: 0.05,
  })

  const nexusBlueArmMat = new THREE.MeshPhysicalMaterial({
    color: 0x60a5fa,
    emissive: 0x2563eb,
    emissiveIntensity: 1.55,
    metalness: 0.2,
    roughness: 0.12,
    clearcoat: 1.0,
    clearcoatRoughness: 0.05,
  })

  const wireframeMat = new THREE.MeshBasicMaterial({
    color: 0x38dcfa,
    wireframe: true,
    transparent: true,
    opacity: 0.56,
  })

  const hologramMat = createHologramMaterial(primaryHex || '#38DCFA')
  const coreAuraMat = createCoreAuraMaterial()
  const floorGridMat = createFloorGridMaterial(initialTheme === 'light')
  const particleMat = createParticleMaterial(initialTheme === 'light')

  // Track every mesh/InstancedMesh that participates in material/shader mode switching
  const switchableMeshes: Array<{
    mesh: THREE.Mesh
    original: THREE.Material | THREE.Material[]
    keepInHologram?: boolean
  }> = []

  const registerSwitchable = (mesh: THREE.Mesh, keepInHologram = false) => {
    switchableMeshes.push({ mesh, original: mesh.material, keepInHologram })
  }

  // =========================================================================
  // 1. PRECISION ARCHITECTURAL COORDINATE FLOOR GRID
  // =========================================================================
  const floorGeo = new THREE.PlaneGeometry(36, 36)
  floorGeo.rotateX(-Math.PI * 0.5)
  const floorMesh = new THREE.Mesh(floorGeo, floorGridMat)
  floorMesh.position.y = -2.55
  root.add(floorMesh)

  // =========================================================================
  // 2. TOP SAPPHIRE GLASS COVER & CNC RETAINING BEZEL
  // =========================================================================
  const topGlassGroup = new THREE.Group()
  topGlassGroup.position.y = 0.64

  const bezelShape = createHollowSquircleShape(1.52, 0.58, 1.3, 0.46)
  const bezelGeo = new THREE.ExtrudeGeometry(bezelShape, {
    depth: 0.14,
    bevelEnabled: true,
    bevelThickness: 0.035,
    bevelSize: 0.035,
    bevelSegments: 4,
    curveSegments: 24,
  })
  bezelGeo.rotateX(Math.PI * 0.5)
  bezelGeo.center()
  const bezelMesh = new THREE.Mesh(bezelGeo, chassisMetalMat)
  registerSwitchable(bezelMesh)
  topGlassGroup.add(bezelMesh)

  // Inner optical cyan light-guide perimeter groove
  const guideShape = createHollowSquircleShape(1.31, 0.47, 1.25, 0.44)
  const guideGeo = new THREE.ExtrudeGeometry(guideShape, {
    depth: 0.05,
    bevelEnabled: false,
    curveSegments: 24,
  })
  guideGeo.rotateX(Math.PI * 0.5)
  guideGeo.center()
  const guideMesh = new THREE.Mesh(guideGeo, opticalLightGuideMat)
  guideMesh.position.y = 0.035
  registerSwitchable(guideMesh, true)
  topGlassGroup.add(guideMesh)

  // Curved optical sapphire crystal top lens
  const glassShape = createSquircleShape(1.26, 0.44)
  const glassGeo = new THREE.ExtrudeGeometry(glassShape, {
    depth: 0.05,
    bevelEnabled: true,
    bevelThickness: 0.018,
    bevelSize: 0.018,
    bevelSegments: 3,
    curveSegments: 24,
  })
  glassGeo.rotateX(Math.PI * 0.5)
  glassGeo.center()
  const glassMesh = new THREE.Mesh(glassGeo, sapphireGlassMat)
  glassMesh.position.y = 0.045
  registerSwitchable(glassMesh)
  topGlassGroup.add(glassMesh)

  // 4 Machined titanium corner hex fasteners (1 instanced draw call)
  const boltGeo = new THREE.CylinderGeometry(0.055, 0.055, 0.045, 6)
  const boltCoords: Array<[number, number]> = [
    [-1.16, -1.16],
    [1.16, -1.16],
    [1.16, 1.16],
    [-1.16, 1.16],
  ]
  const boltsInst = new THREE.InstancedMesh(boltGeo, boltMetalMat, boltCoords.length)
  boltCoords.forEach(([bx, bz], i) => {
    tempPos.set(bx, 0.095, bz)
    tempMat.compose(tempPos, identityQuat, unitScale)
    boltsInst.setMatrixAt(i, tempMat)
  })
  boltsInst.instanceMatrix.needsUpdate = true
  boltsInst.computeBoundingSphere()
  registerSwitchable(boltsInst)
  topGlassGroup.add(boltsInst)

  root.add(topGlassGroup)

  // =========================================================================
  // 3. WOVEN NEXUS X OPTICAL CORE & GYROSCOPIC ARCHITECTURE RINGS
  // =========================================================================
  const nexusCoreGroup = new THREE.Group()
  nexusCoreGroup.position.y = 0.24

  // Inner optical chamber cradle plate
  const cradleShape = createSquircleShape(1.42, 0.52)
  const cradleGeo = new THREE.ExtrudeGeometry(cradleShape, {
    depth: 0.22,
    bevelEnabled: true,
    bevelThickness: 0.03,
    bevelSize: 0.03,
    bevelSegments: 3,
    curveSegments: 24,
  })
  cradleGeo.rotateX(Math.PI * 0.5)
  cradleGeo.center()
  const cradleMesh = new THREE.Mesh(cradleGeo, darkTrimMat)
  cradleMesh.position.y = -0.14
  registerSwitchable(cradleMesh)
  nexusCoreGroup.add(cradleMesh)

  // Volumetric cyan core aura sphere nestled inside the weave
  const auraGeo = new THREE.SphereGeometry(0.76, 32, 24)
  const auraMesh = new THREE.Mesh(auraGeo, coreAuraMat)
  auraMesh.position.y = 0.08
  auraMesh.scale.set(1.15, 0.55, 1.15)
  nexusCoreGroup.add(auraMesh)

  // 3D Sculpted Woven Nexus X — exact geometric homage to appicon/icon.go
  const nexusSculpture = new THREE.Group()
  nexusSculpture.position.y = 0.12

  // Primary satin-white titanium arm weaving OVER the cross arms
  const primaryBarGeo = new THREE.ExtrudeGeometry(createCapsuleShape(1.46, 0.19), {
    depth: 0.16,
    bevelEnabled: true,
    bevelThickness: 0.036,
    bevelSize: 0.032,
    bevelSegments: 5,
    curveSegments: 20,
  })
  primaryBarGeo.rotateX(Math.PI * 0.5)
  primaryBarGeo.center()
  const primaryBarMesh = new THREE.Mesh(primaryBarGeo, nexusPrimaryArmMat)
  primaryBarMesh.rotation.y = -Math.PI * 0.25
  primaryBarMesh.position.y = 0.095
  registerSwitchable(primaryBarMesh, true)
  nexusSculpture.add(primaryBarMesh)

  // Split cross arms weaving UNDER with intentional weaveGap clearance
  const halfCrossGeo = new THREE.ExtrudeGeometry(createCapsuleShape(0.46, 0.185), {
    depth: 0.14,
    bevelEnabled: true,
    bevelThickness: 0.032,
    bevelSize: 0.028,
    bevelSegments: 5,
    curveSegments: 20,
  })
  halfCrossGeo.rotateX(Math.PI * 0.5)
  halfCrossGeo.center()

  const cyanArm = new THREE.Mesh(halfCrossGeo, nexusCyanArmMat)
  cyanArm.rotation.y = Math.PI * 0.25
  cyanArm.position.set(0.39, 0.015, -0.39)
  registerSwitchable(cyanArm, true)
  nexusSculpture.add(cyanArm)

  const blueArm = new THREE.Mesh(halfCrossGeo, nexusBlueArmMat)
  blueArm.rotation.y = Math.PI * 0.25
  blueArm.position.set(-0.39, 0.015, 0.39)
  registerSwitchable(blueArm, true)
  nexusSculpture.add(blueArm)

  nexusCoreGroup.add(nexusSculpture)

  // Dual Gyroscopic Architecture Calibration Rings
  const gyroOuterGeo = new THREE.CylinderGeometry(2.08, 2.08, 0.14, 72, 1, true)
  const gyroOuterMat = new THREE.MeshBasicMaterial({
    map: dialMap,
    transparent: true,
    opacity: 0.85,
    side: THREE.DoubleSide,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
  })
  const gyroOuter = new THREE.Mesh(gyroOuterGeo, gyroOuterMat)
  gyroOuter.position.y = 0.05
  nexusCoreGroup.add(gyroOuter)

  const gyroInnerGeo = new THREE.TorusGeometry(1.86, 0.018, 12, 84)
  gyroInnerGeo.rotateX(Math.PI * 0.5)
  const gyroInner = new THREE.Mesh(gyroInnerGeo, opticalLightGuideMat)
  gyroInner.position.y = 0.05
  registerSwitchable(gyroInner, true)
  nexusCoreGroup.add(gyroInner)

  root.add(nexusCoreGroup)

  // =========================================================================
  // 4. EXPLODABLE 5-LAYER NATIVE DATA ENGINE WAFER STACK (INSTANCED BODIES & PINS)
  // =========================================================================
  const waferGroups: THREE.Group[] = []
  const waferMaterials: THREE.MeshPhysicalMaterial[] = []
  const waferTexturesToDispose: THREE.Texture[] = []
  const waferHydrated = new Array<boolean>(DECK_LAYERS.length).fill(false)

  // Instanced silicon wafer chassis bodies (replaces 5x6=30 multi-material BoxGeometry draw calls with 1!)
  const waferBodyGeo = new THREE.BoxGeometry(2.44, 0.072, 2.44)
  const waferSubstrateMat = new THREE.MeshStandardMaterial({
    color: 0x0d1526,
    metalness: 0.74,
    roughness: 0.3,
    envMapIntensity: 1.15,
  })
  const waferBodyInst = new THREE.InstancedMesh(
    waferBodyGeo,
    waferSubstrateMat,
    DECK_LAYERS.length
  )
  waferBodyInst.frustumCulled = false
  registerSwitchable(waferBodyInst)
  root.add(waferBodyInst)

  // Top circuit face planes (1 crisp draw call per wafer instead of 6)
  const waferTopGeo = new THREE.PlaneGeometry(2.44, 2.44)
  waferTopGeo.rotateX(-Math.PI * 0.5)

  const rimFrameShape = createHollowSquircleShape(1.3, 0.42, 1.22, 0.38)
  const rimFrameGeo = new THREE.ExtrudeGeometry(rimFrameShape, {
    depth: 0.068,
    bevelEnabled: true,
    bevelThickness: 0.01,
    bevelSize: 0.01,
    bevelSegments: 2,
    curveSegments: 20,
  })
  rimFrameGeo.rotateX(Math.PI * 0.5)
  rimFrameGeo.center()

  // All 20 corner standoff pins batched into 1 InstancedMesh (down from 20 draw calls!)
  const pinGeo = new THREE.CylinderGeometry(0.036, 0.036, 0.1, 12)
  const pinsInst = new THREE.InstancedMesh(
    pinGeo,
    boltMetalMat,
    DECK_LAYERS.length * WAFER_PIN_COORDS.length
  )
  pinsInst.frustumCulled = false
  registerSwitchable(pinsInst)
  root.add(pinsInst)

  let disposed = false

  const hydrateWaferTexture = (idx: number) => {
    if (disposed || waferHydrated[idx]) return
    waferHydrated[idx] = true
    const { map, emissiveMap } = createWaferTextures(idx)
    waferTexturesToDispose.push(map, emissiveMap)
    const mat = waferMaterials[idx]
    if (mat) {
      mat.color.setHex(0xffffff)
      mat.map = map
      mat.emissiveMap = emissiveMap
      mat.needsUpdate = true
    }
  }

  DECK_LAYERS.forEach((layer, idx) => {
    const group = new THREE.Group()
    group.position.y = -0.3 - idx * 0.14

    // Build only top wafer 0 synchronously on Frame 0; defer inner wafers 1..4 to idle / explode
    const topMat = new THREE.MeshPhysicalMaterial({
      color: idx === 0 ? 0xffffff : 0x0b1528,
      emissive: new THREE.Color(layer.accentHex),
      emissiveIntensity: idx === 0 ? 0.95 : 0.32,
      metalness: 0.42,
      roughness: 0.24,
      clearcoat: 0.85,
      clearcoatRoughness: 0.12,
      transparent: true,
      opacity: 0.94,
    })
    waferMaterials.push(topMat)

    if (idx === 0) {
      hydrateWaferTexture(0)
    }

    const waferTopMesh = new THREE.Mesh(waferTopGeo, topMat)
    waferTopMesh.position.y = 0.037
    registerSwitchable(waferTopMesh)
    group.add(waferTopMesh)

    // Illuminated precision frame edge around each silicon blade
    const edgeMat = new THREE.MeshStandardMaterial({
      color: new THREE.Color(layer.accentHex),
      emissive: new THREE.Color(layer.accentHex),
      emissiveIntensity: 0.75,
      metalness: 0.65,
      roughness: 0.25,
    })
    const edgeMesh = new THREE.Mesh(rimFrameGeo, edgeMat)
    registerSwitchable(edgeMesh, true)
    group.add(edgeMesh)

    waferGroups.push(group)
    root.add(group)
  })

  // Progressive idle hydration for inner wafers 1..4 so first paint stays silky fast
  let nextIdleWafer = 1
  let idleHandle: number | null = null
  let idleUsesRic = false

  const cancelWaferIdle = () => {
    if (idleHandle === null) return
    const idleWin = window as Partial<Pick<Window, 'cancelIdleCallback'>>
    if (idleUsesRic && typeof idleWin.cancelIdleCallback === 'function') {
      idleWin.cancelIdleCallback(idleHandle)
    } else {
      window.clearTimeout(idleHandle)
    }
    idleHandle = null
  }

  const scheduleNextWaferHydration = () => {
    if (disposed) return
    while (nextIdleWafer < DECK_LAYERS.length && waferHydrated[nextIdleWafer]) {
      nextIdleWafer++
    }
    if (nextIdleWafer >= DECK_LAYERS.length) return

    const run = () => {
      idleHandle = null
      if (disposed) return
      const targetIdx = nextIdleWafer++
      if (targetIdx < DECK_LAYERS.length && !waferHydrated[targetIdx]) {
        hydrateWaferTexture(targetIdx)
        onTextureHydrated?.()
      }
      scheduleNextWaferHydration()
    }

    const idleWin = window as Partial<Pick<Window, 'requestIdleCallback'>>
    if (typeof idleWin.requestIdleCallback === 'function') {
      idleUsesRic = true
      idleHandle = idleWin.requestIdleCallback(run, { timeout: 1400 })
    } else {
      idleUsesRic = false
      idleHandle = window.setTimeout(run, 120)
    }
  }
  scheduleNextWaferHydration()

  const ensureAllWaferTextures = () => {
    let hydratedAny = false
    for (let i = 1; i < DECK_LAYERS.length; i++) {
      if (!waferHydrated[i]) {
        hydrateWaferTexture(i)
        hydratedAny = true
      }
    }
    if (hydratedAny) {
      cancelWaferIdle()
    }
  }

  // =========================================================================
  // 5. CNC MACHINED HEATSINK BASE MONOLITH (12 COOLING FINS -> 1 INSTANCED CALL)
  // =========================================================================
  const heatsinkBaseGroup = new THREE.Group()
  heatsinkBaseGroup.position.y = -1.1

  const baseBodyShape = createSquircleShape(1.48, 0.54)
  const baseBodyGeo = new THREE.ExtrudeGeometry(baseBodyShape, {
    depth: 0.18,
    bevelEnabled: true,
    bevelThickness: 0.035,
    bevelSize: 0.035,
    bevelSegments: 3,
    curveSegments: 24,
  })
  baseBodyGeo.rotateX(Math.PI * 0.5)
  baseBodyGeo.center()
  const baseBodyMesh = new THREE.Mesh(baseBodyGeo, chassisMetalMat)
  registerSwitchable(baseBodyMesh)
  heatsinkBaseGroup.add(baseBodyMesh)

  const finGeo = new THREE.BoxGeometry(2.38, 0.12, 0.045)
  const finsInst = new THREE.InstancedMesh(finGeo, darkTrimMat, 12)
  for (let i = 0; i < 12; i++) {
    const z = -1.04 + (i / 11) * 2.08
    tempPos.set(0, -0.14, z)
    tempMat.compose(tempPos, identityQuat, unitScale)
    finsInst.setMatrixAt(i, tempMat)
  }
  finsInst.instanceMatrix.needsUpdate = true
  finsInst.computeBoundingSphere()
  registerSwitchable(finsInst)
  heatsinkBaseGroup.add(finsInst)

  // Glowing power-rail ring underneath heatsink
  const underRingGeo = new THREE.TorusGeometry(0.92, 0.022, 12, 64)
  underRingGeo.rotateX(Math.PI * 0.5)
  const underRing = new THREE.Mesh(underRingGeo, opticalLightGuideMat)
  underRing.position.y = -0.21
  registerSwitchable(underRing, true)
  heatsinkBaseGroup.add(underRing)

  root.add(heatsinkBaseGroup)

  // =========================================================================
  // 6. VERTICAL QUARTZ FIBER-OPTIC DATA BUS & RISING PHOTON PULSES
  // =========================================================================
  const fiberColumnGeo = new THREE.CylinderGeometry(0.022, 0.022, 1.0, 10)
  const fiberColumnMat = new THREE.MeshStandardMaterial({
    color: 0x38dcfa,
    emissive: 0x0ea5e9,
    emissiveIntensity: 0.65,
    transparent: true,
    opacity: 0.42,
    roughness: 0.1,
    metalness: 0.15,
  })
  const fiberColsInst = new THREE.InstancedMesh(
    fiberColumnGeo,
    fiberColumnMat,
    FIBER_COORDS.length
  )
  fiberColsInst.name = 'fiber_bus_columns'
  fiberColsInst.frustumCulled = false
  root.add(fiberColsInst)

  const verticalPulses: VerticalPulse[] = []
  const verticalPulseCount = 24
  const verticalBeadGeo = new THREE.CapsuleGeometry(0.034, 0.09, 6, 10)
  const verticalBeadMat = new THREE.MeshBasicMaterial({
    color: 0xffffff,
    transparent: true,
    opacity: 0.92,
    blending: THREE.AdditiveBlending,
    depthWrite: false,
  })
  const verticalPulseInst = new THREE.InstancedMesh(
    verticalBeadGeo,
    verticalBeadMat,
    verticalPulseCount
  )
  verticalPulseInst.frustumCulled = false
  for (let i = 0; i < verticalPulseCount; i++) {
    const [fx, fz] = FIBER_COORDS[i % FIBER_COORDS.length]
    const layerColor = new THREE.Color(DECK_LAYERS[i % DECK_LAYERS.length].accentHex)
    verticalPulses.push({
      x: fx,
      z: fz,
      phase: (i / verticalPulseCount) * Math.PI * 2,
      speed: 0.32 + (i % 4) * 0.07,
      color: layerColor,
    })
    verticalPulseInst.setColorAt(i, layerColor)
  }
  if (verticalPulseInst.instanceColor) {
    verticalPulseInst.instanceColor.needsUpdate = true
  }
  root.add(verticalPulseInst)

  // =========================================================================
  // 7. 8 FLAGSHIP AGENT CONSTELLATION SATELLITES + MERGED 6 PROTOCOL FIBER ARCS
  // =========================================================================
  const orbitRingGroup = new THREE.Group()
  orbitRingGroup.position.y = 0.18
  orbitRingGroup.rotation.z = 0.08
  orbitRingGroup.rotation.x = -0.05

  const orbitTrackGeo = new THREE.TorusGeometry(3.22, 0.015, 12, 128)
  orbitTrackGeo.rotateX(Math.PI * 0.5)
  const orbitTrackMat = new THREE.MeshStandardMaterial({
    color: 0x3b82f6,
    emissive: 0x0ea5e9,
    emissiveIntensity: 0.55,
    metalness: 0.8,
    roughness: 0.25,
    transparent: true,
    opacity: 0.58,
  })
  const orbitTrackMesh = new THREE.Mesh(orbitTrackGeo, orbitTrackMat)
  registerSwitchable(orbitTrackMesh, true)
  orbitRingGroup.add(orbitTrackMesh)

  const satellitePods: THREE.Group[] = []
  const satelliteLayouts: SatelliteLayout[] = []
  const podHousingGeo = new THREE.BoxGeometry(0.46, 0.14, 0.46)
  const podCollarGeo = new THREE.BoxGeometry(0.5, 0.04, 0.5)

  // 8 satellite housings -> 1 InstancedMesh; 8 glowing collars -> 1 InstancedMesh
  const podBodyInst = new THREE.InstancedMesh(
    podHousingGeo,
    chassisMetalMat,
    FLAGSHIP_SATELLITES.length
  )
  podBodyInst.frustumCulled = false
  registerSwitchable(podBodyInst)
  orbitRingGroup.add(podBodyInst)

  const podCollarMat = new THREE.MeshBasicMaterial({
    color: 0xffffff,
  })
  const podCollarInst = new THREE.InstancedMesh(
    podCollarGeo,
    podCollarMat,
    FLAGSHIP_SATELLITES.length
  )
  podCollarInst.frustumCulled = false
  registerSwitchable(podCollarInst, true)
  orbitRingGroup.add(podCollarInst)

  // Shared texture-atlas material for all 8 satellite cap markings (1 texture upload instead of 8)
  const capAtlasMat = new THREE.MeshStandardMaterial({
    map: capAtlasTex,
    roughness: 0.26,
    metalness: 0.35,
  })

  const atlasCols = 4
  const atlasRows = 2
  const uvPad = 0.002

  FLAGSHIP_SATELLITES.forEach((sat, idx) => {
    const angle = (idx / FLAGSHIP_SATELLITES.length) * Math.PI * 2
    const radius = 3.22
    const sx = Math.cos(angle) * radius
    const sz = Math.sin(angle) * radius
    const sy = Math.sin(angle * 2) * 0.16

    const pod = new THREE.Group()
    pod.position.set(sx, sy, sz)
    pod.lookAt(0, sy, 0)
    const quat = pod.quaternion.clone()
    satelliteLayouts.push({ x: sx, z: sz, quat })

    const collarColor = new THREE.Color(sat.color).multiplyScalar(1.25)
    podCollarInst.setColorAt(idx, collarColor)

    // Sub-rect UV mapping into the 4x2 satellite cap texture atlas
    const col = idx % atlasCols
    const row = Math.floor(idx / atlasCols)
    const u0 = col / atlasCols + uvPad
    const u1 = (col + 1) / atlasCols - uvPad
    const v0 = 1 - (row + 1) / atlasRows + uvPad
    const v1 = 1 - row / atlasRows - uvPad

    const capGeo = new THREE.PlaneGeometry(0.4, 0.4)
    capGeo.rotateX(-Math.PI * 0.5)
    const uvAttr = capGeo.getAttribute('uv')
    for (let vi = 0; vi < uvAttr.count; vi++) {
      const u = uvAttr.getX(vi)
      const v = uvAttr.getY(vi)
      uvAttr.setXY(vi, u0 + u * (u1 - u0), v0 + v * (v1 - v0))
    }
    uvAttr.needsUpdate = true

    const cap = new THREE.Mesh(capGeo, capAtlasMat)
    cap.position.y = 0.072
    pod.add(cap)

    satellitePods.push(pod)
    orbitRingGroup.add(pod)
  })
  if (podCollarInst.instanceColor) {
    podCollarInst.instanceColor.needsUpdate = true
  }

  // 6 Star-Topology Protocol Fiber Arcs merged into 1 draw call + 36 Instanced Photon Packets
  const packetTracks: PacketTrack[] = []
  const packetsPerProtocol = 6
  const totalPackets = OFFICIAL_PROTOCOLS.length * packetsPerProtocol
  const arcParts: Array<{ geo: THREE.BufferGeometry; color: THREE.Color }> = []

  OFFICIAL_PROTOCOLS.forEach((proto, idx) => {
    const angle = (idx / OFFICIAL_PROTOCOLS.length) * Math.PI * 2 + Math.PI * 0.16
    const outerRadius = 3.22
    const start = new THREE.Vector3(Math.cos(angle) * outerRadius, 0.02, Math.sin(angle) * outerRadius)
    const mid1 = new THREE.Vector3(
      Math.cos(angle + 0.18) * 2.15,
      0.62 + (idx % 2) * 0.26,
      Math.sin(angle + 0.18) * 2.15
    )
    const mid2 = new THREE.Vector3(Math.cos(angle - 0.12) * 1.05, 0.36, Math.sin(angle - 0.12) * 1.05)
    const end = new THREE.Vector3(0, 0.12, 0)

    const curve = new THREE.CatmullRomCurve3([start, mid1, mid2, end])
    const protoColor = new THREE.Color(proto.accentHex)
    arcParts.push({
      geo: new THREE.TubeGeometry(curve, 36, 0.011, 6, false),
      color: protoColor,
    })

    for (let k = 0; k < packetsPerProtocol; k++) {
      packetTracks.push({
        curve,
        color: protoColor,
        offset: k / packetsPerProtocol + idx * 0.07,
        speed: 0.24 + (idx % 3) * 0.04,
        reverse: k % 2 === 1,
      })
    }
  })

  const mergedArcsGeo = mergeColoredGeometries(arcParts)
  const mergedArcsMat = new THREE.MeshBasicMaterial({
    vertexColors: true,
    transparent: true,
    opacity: 0.46,
    blending: THREE.AdditiveBlending,
    depthWrite: false,
  })
  orbitRingGroup.add(new THREE.Mesh(mergedArcsGeo, mergedArcsMat))

  const packetGeo = new THREE.CapsuleGeometry(0.032, 0.14, 6, 10)
  const packetMat = new THREE.MeshBasicMaterial({
    color: 0xffffff,
    transparent: true,
    opacity: 0.95,
    blending: THREE.AdditiveBlending,
    depthWrite: false,
  })
  const packetInst = new THREE.InstancedMesh(packetGeo, packetMat, totalPackets)
  packetInst.frustumCulled = false
  packetTracks.forEach((track, idx) => {
    packetInst.setColorAt(idx, track.color)
  })
  if (packetInst.instanceColor) {
    packetInst.instanceColor.needsUpdate = true
  }
  orbitRingGroup.add(packetInst)

  root.add(orbitRingGroup)

  // =========================================================================
  // 8. FLOATING FRAMELESS 3D NATIVE GPU DESKTOP DISPLAY RIG
  // =========================================================================
  // Parked on the front-right outer perimeter facing radially outward (screen +Z away from core)
  const DISPLAY_PARK_X = 3.22
  const DISPLAY_PARK_Y = 1.22
  const DISPLAY_PARK_Z = 1.76
  const DISPLAY_PARK_ROT_Y = Math.atan2(DISPLAY_PARK_X, DISPLAY_PARK_Z)
  const DISPLAY_PARK_ROT_X = -0.1
  const DISPLAY_PARK_SCALE = 0.72
  const DISPLAY_EXPLODE_Y_GAIN = 0.72

  const spatialDisplayGroup = new THREE.Group()
  spatialDisplayGroup.rotation.order = 'YXZ'
  spatialDisplayGroup.position.set(
    DISPLAY_PARK_X,
    DISPLAY_PARK_Y + 0.08 * DISPLAY_EXPLODE_Y_GAIN,
    DISPLAY_PARK_Z
  )
  spatialDisplayGroup.rotation.set(DISPLAY_PARK_ROT_X, DISPLAY_PARK_ROT_Y, 0)
  spatialDisplayGroup.scale.set(DISPLAY_PARK_SCALE, DISPLAY_PARK_SCALE, DISPLAY_PARK_SCALE)

  const displayBezelMat = new THREE.MeshStandardMaterial({
    color: 0x162033,
    metalness: 0.85,
    roughness: 0.24,
    envMapIntensity: 1.35,
  })
  const dispFrameGeo = new THREE.BoxGeometry(3.32, 2.12, 0.075)
  const dispFrameMesh = new THREE.Mesh(dispFrameGeo, displayBezelMat)
  registerSwitchable(dispFrameMesh)
  spatialDisplayGroup.add(dispFrameMesh)

  const dispRimGeo = new THREE.BoxGeometry(3.36, 2.16, 0.032)
  const dispRimMesh = new THREE.Mesh(dispRimGeo, opticalLightGuideMat)
  dispRimMesh.position.z = -0.015
  registerSwitchable(dispRimMesh, true)
  spatialDisplayGroup.add(dispRimMesh)

  // Build ONLY the active theme's Frame-0 placeholder screen synchronously; defer opposite theme
  let instantHomeDarkTex: THREE.CanvasTexture | null =
    initialTheme === 'dark' ? createInstantHomeScreenTexture(false) : null
  let instantHomeLightTex: THREE.CanvasTexture | null =
    initialTheme === 'light' ? createInstantHomeScreenTexture(true) : null

  const displayScreenMat = new THREE.MeshBasicMaterial({
    map: initialTheme === 'light' ? instantHomeLightTex : instantHomeDarkTex,
    toneMapped: false,
  })
  const dispScreenGeo = new THREE.PlaneGeometry(3.2, 2.0)
  const dispScreenMesh = new THREE.Mesh(dispScreenGeo, displayScreenMat)
  dispScreenMesh.position.z = 0.042
  registerSwitchable(dispScreenMesh, true)
  spatialDisplayGroup.add(dispScreenMesh)

  const rearBadgeGeo = new THREE.BoxGeometry(0.65, 0.65, 0.04)
  const rearBadge = new THREE.Mesh(rearBadgeGeo, darkTrimMat)
  rearBadge.position.z = -0.052
  registerSwitchable(rearBadge)
  spatialDisplayGroup.add(rearBadge)

  root.add(spatialDisplayGroup)

  // =========================================================================
  // 9. ATMOSPHERIC MICRO-TELEMETRY PARTICLES
  // =========================================================================
  const particleCount = 180
  const pPositions = new Float32Array(particleCount * 3)
  const pScales = new Float32Array(particleCount)
  const pPhases = new Float32Array(particleCount)
  for (let i = 0; i < particleCount; i++) {
    const r = 2.4 + ((i * 73) % 100) * 0.068
    const theta = i * 2.39996
    const y = -2.1 + ((i * 41) % 100) * 0.055
    pPositions[i * 3] = Math.cos(theta) * r
    pPositions[i * 3 + 1] = y
    pPositions[i * 3 + 2] = Math.sin(theta) * r
    pScales[i] = 0.55 + (i % 5) * 0.22
    pPhases[i] = i * 0.47
  }
  const particleGeo = new THREE.BufferGeometry()
  particleGeo.setAttribute('position', new THREE.BufferAttribute(pPositions, 3))
  particleGeo.setAttribute('aScale', new THREE.BufferAttribute(pScales, 1))
  particleGeo.setAttribute('aPhase', new THREE.BufferAttribute(pPhases, 1))
  const particles = new THREE.Points(particleGeo, particleMat)
  root.add(particles)

  // =========================================================================
  // 10. 3D WORLD-SPACE HOTSPOT ANCHORS (PARENTED TO MOVING PARTS)
  // =========================================================================
  const anchorNexus = new THREE.Object3D()
  anchorNexus.position.set(0.15, 0.62, 0.15)
  nexusCoreGroup.add(anchorNexus)

  const anchorStorage = new THREE.Object3D()
  anchorStorage.position.set(1.22, -0.05, 1.12)
  waferGroups[2].add(anchorStorage)

  const anchorOrbit = new THREE.Object3D()
  anchorOrbit.position.set(-2.2, 0.45, -2.35)
  orbitRingGroup.add(anchorOrbit)

  const anchorDisplay = new THREE.Object3D()
  anchorDisplay.position.set(0, 1.15, 0.08)
  spatialDisplayGroup.add(anchorDisplay)

  const hotspots: Record<string, THREE.Object3D> = {
    nexus_core: anchorNexus,
    storage_stack: anchorStorage,
    agent_orbit: anchorOrbit,
    gpu_display: anchorDisplay,
  }

  // =========================================================================
  // MATERIAL & THEME CONTROLLERS
  // =========================================================================
  let hasExternalDisplayTex = false

  const applyTheme = (theme: SiteTheme, priHex?: string, secHex?: string) => {
    const isLight = theme === 'light'
    const pri = priHex || (isLight ? '#2563EB' : '#38DCFA')
    const sec = secHex || (isLight ? '#0EA5E9' : '#3B82F6')

    floorGridMat.uniforms.uLineColor.value.set(pri)
    floorGridMat.uniforms.uSubLineColor.value.set(isLight ? '#64748B' : '#334155')
    floorGridMat.uniforms.uGlowColor.value.set(sec)
    floorGridMat.uniforms.uAlphaScale.value = isLight ? 0.48 : 0.78

    particleMat.uniforms.uColorA.value.set(pri)
    particleMat.uniforms.uColorB.value.set(sec)
    particleMat.uniforms.uOpacity.value = isLight ? 0.45 : 0.72

    coreAuraMat.uniforms.uColor.value.set(pri)
    coreAuraMat.uniforms.uIntensity.value = isLight ? 0.42 : 0.76

    hologramMat.uniforms.uColorA.value.set(pri)
    hologramMat.uniforms.uColorB.value.set(sec)

    wireframeMat.color.set(pri)
    opticalLightGuideMat.color.set(pri)
    opticalLightGuideMat.emissive.set(sec)
    orbitTrackMat.color.set(sec)
    orbitTrackMat.emissive.set(pri)
    fiberColumnMat.color.set(pri)
    fiberColumnMat.emissive.set(sec)

    nexusCyanArmMat.color.set(pri)
    nexusCyanArmMat.emissive.set(pri)
    nexusBlueArmMat.color.set(sec)
    nexusBlueArmMat.emissive.set(sec)

    if (!hasExternalDisplayTex) {
      if (isLight) {
        if (!instantHomeLightTex) {
          instantHomeLightTex = createInstantHomeScreenTexture(true)
        }
        displayScreenMat.map = instantHomeLightTex
      } else {
        if (!instantHomeDarkTex) {
          instantHomeDarkTex = createInstantHomeScreenTexture(false)
        }
        displayScreenMat.map = instantHomeDarkTex
      }
      displayScreenMat.needsUpdate = true
    }
  }

  const applyMaterialMode = (mode: MaterialModeId, theme: SiteTheme) => {
    const isCeramic = mode === 'ceramic' || (mode === 'obsidian' && theme === 'light')

    if (isCeramic) {
      chassisMetalMat.color.setHex(mode === 'ceramic' ? 0xdbe3ee : 0xc5d1e0)
      chassisMetalMat.metalness = 0.62
      chassisMetalMat.roughness = 0.22
      darkTrimMat.color.setHex(0x1e293b)
      darkTrimMat.metalness = 0.68
      darkTrimMat.roughness = 0.3
      sapphireGlassMat.color.setHex(0xdbeafe)
      sapphireGlassMat.opacity = 0.26
      sapphireGlassMat.metalness = 0.12
      sapphireGlassMat.roughness = 0.05
      sapphireGlassMat.clearcoatRoughness = 0.03
      sapphireGlassMat.envMapIntensity = 1.75
      nexusPrimaryArmMat.color.setHex(0x0f172a)
      nexusPrimaryArmMat.emissive.setHex(0x1e293b)
      nexusPrimaryArmMat.emissiveIntensity = 0.18
      nexusCyanArmMat.emissiveIntensity = 1.1
      nexusBlueArmMat.emissiveIntensity = 1.05
      opticalLightGuideMat.emissiveIntensity = 1.15
    } else {
      chassisMetalMat.color.setHex(0x131e33)
      chassisMetalMat.metalness = 0.88
      chassisMetalMat.roughness = 0.24
      darkTrimMat.color.setHex(0x09101d)
      darkTrimMat.metalness = 0.8
      darkTrimMat.roughness = 0.34
      sapphireGlassMat.color.setHex(0xe0f2fe)
      sapphireGlassMat.opacity = 0.2
      sapphireGlassMat.metalness = 0.08
      sapphireGlassMat.roughness = 0.04
      sapphireGlassMat.clearcoatRoughness = 0.02
      sapphireGlassMat.envMapIntensity = 2.25
      nexusPrimaryArmMat.color.setHex(0xf8fbff)
      nexusPrimaryArmMat.emissive.setHex(0xdbeafe)
      nexusPrimaryArmMat.emissiveIntensity = 0.34
      nexusCyanArmMat.emissiveIntensity = 1.65
      nexusBlueArmMat.emissiveIntensity = 1.55
      opticalLightGuideMat.emissiveIntensity = 2.15
    }

    for (const entry of switchableMeshes) {
      if (mode === 'wireframe') {
        entry.mesh.material = wireframeMat
      } else if (mode === 'hologram') {
        entry.mesh.material =
          entry.keepInHologram && entry.mesh === dispScreenMesh ? entry.original : hologramMat
      } else {
        entry.mesh.material = entry.original
      }
    }

    auraMesh.visible = mode !== 'wireframe'
    particles.visible = mode !== 'wireframe'
  }

  const setDisplayTexture = (_screenId: DisplayScreenId, tex: THREE.Texture) => {
    hasExternalDisplayTex = true
    displayScreenMat.map = tex
    displayScreenMat.needsUpdate = true
  }

  // =========================================================================
  // PER-FRAME KINEMATICS & ZERO-ALLOCATION INSTANCED UPDATES
  // =========================================================================
  let rigSettled = false
  let lastElapsed = -1
  let lastBusBottom = Number.NaN
  let lastBusHeight = Number.NaN

  const dampSnap = (current: number, target: number, factor: number): [number, boolean] => {
    const diff = target - current
    if (Math.abs(diff) < 5e-4) {
      return [target, true]
    }
    return [current + diff * factor, false]
  }

  const update = (
    elapsed: number,
    explode: number,
    focusedWafer: number | null,
    workstationEmphasis: number,
    dt = 1 / 60
  ) => {
    const e = THREE.MathUtils.clamp(explode, 0, 1)
    if (e > 0.14 || focusedWafer !== null) {
      ensureAllWaferTextures()
    }

    const breathe = Math.sin(elapsed * 1.4) * 0.045
    const waferLerp = 1 - Math.exp(-Math.max(dt, 1e-4) * 7.5)
    const dispLerp = 1 - Math.exp(-Math.max(dt, 1e-4) * 5.6)

    // Shader time uniforms
    floorGridMat.uniforms.uTime.value = elapsed
    coreAuraMat.uniforms.uTime.value = elapsed
    particleMat.uniforms.uTime.value = elapsed
    hologramMat.uniforms.uTime.value = elapsed

    // Mechanical exploded disassembly choreography
    topGlassGroup.position.y = 0.64 + e * 1.18 + breathe * 0.8
    nexusCoreGroup.position.y = 0.24 + e * 0.56 + breathe * 0.5

    // Subtle floating tilt of the Nexus sculpture inside chamber
    nexusSculpture.position.y = 0.12 + Math.sin(elapsed * 2.0) * 0.025
    gyroOuter.rotation.y = elapsed * 0.18
    gyroInner.rotation.z = Math.sin(elapsed * 0.7) * 0.06
    gyroInner.rotation.y = -elapsed * 0.34

    // 5-Layer silicon wafer stack spreads smoothly downward + pulls out focused drawer
    const topWaferY = -0.24 + e * 0.04
    const waferPitch = 0.14 + e * 0.36
    let lowestWaferY = topWaferY
    let allSettled = true

    for (let idx = 0; idx < waferGroups.length; idx++) {
      const grp = waferGroups[idx]
      const targetY = topWaferY - idx * waferPitch
      lowestWaferY = targetY
      grp.position.y = targetY

      const isFocused = focusedWafer === idx
      const targetZ = isFocused ? 0.56 : 0
      const [nextZ, zSettled] = dampSnap(grp.position.z, targetZ, waferLerp)
      grp.position.z = nextZ
      if (!zSettled) allSettled = false

      const mat = waferMaterials[idx]
      const targetEmissive = isFocused ? 1.85 : 0.75 + e * 0.55
      const [nextEmissive, emSettled] = dampSnap(mat.emissiveIntensity, targetEmissive, waferLerp)
      mat.emissiveIntensity = nextEmissive
      if (!emSettled) allSettled = false

      // Sync instanced wafer chassis body + 4 corner standoff pins
      tempPos.set(0, targetY, nextZ)
      tempMat.compose(tempPos, identityQuat, unitScale)
      waferBodyInst.setMatrixAt(idx, tempMat)

      const pinBase = idx * WAFER_PIN_COORDS.length
      for (let c = 0; c < WAFER_PIN_COORDS.length; c++) {
        const [px, pz] = WAFER_PIN_COORDS[c]
        tempPos.set(px, targetY, pz + nextZ)
        tempMat.compose(tempPos, identityQuat, unitScale)
        pinsInst.setMatrixAt(pinBase + c, tempMat)
      }
    }
    waferBodyInst.instanceMatrix.needsUpdate = true
    pinsInst.instanceMatrix.needsUpdate = true

    heatsinkBaseGroup.position.y = lowestWaferY - 0.32 - e * 0.24

    // Stretch instanced vertical quartz fiber bus cleanly between heatsink and Nexus Core
    const busTop = nexusCoreGroup.position.y - 0.12
    const busBottom = heatsinkBaseGroup.position.y + 0.08
    const busHeight = Math.max(0.3, busTop - busBottom)
    const busCenterY = (busTop + busBottom) * 0.5
    const timeChanged = elapsed !== lastElapsed
    const busChanged =
      !Number.isFinite(lastBusBottom) ||
      !Number.isFinite(lastBusHeight) ||
      Math.abs(busBottom - lastBusBottom) > 1e-5 ||
      Math.abs(busHeight - lastBusHeight) > 1e-5

    if (busChanged) {
      tempScale.set(1, busHeight, 1)
      for (let i = 0; i < FIBER_COORDS.length; i++) {
        const [fx, fz] = FIBER_COORDS[i]
        tempPos.set(fx, busCenterY, fz)
        tempMat.compose(tempPos, identityQuat, tempScale)
        fiberColsInst.setMatrixAt(i, tempMat)
      }
      fiberColsInst.instanceMatrix.needsUpdate = true
      lastBusBottom = busBottom
      lastBusHeight = busHeight
    }

    // Rising glowing photon beads inside vertical bus columns
    if (timeChanged || busChanged) {
      for (let i = 0; i < verticalPulses.length; i++) {
        const vp = verticalPulses[i]
        const t = (elapsed * vp.speed + vp.phase) % 1
        const y = busBottom + t * busHeight
        const s = Math.sin(t * Math.PI) * 0.95 + 0.25
        tempPos.set(vp.x, y, vp.z)
        tempScale.set(s, s, s)
        tempMat.compose(tempPos, identityQuat, tempScale)
        verticalPulseInst.setMatrixAt(i, tempMat)
      }
      verticalPulseInst.instanceMatrix.needsUpdate = true
    }

    // Slow celestial rotation of 8 flagship agent satellites & 6 merged protocol curves
    orbitRingGroup.rotation.y = elapsed * 0.14
    orbitRingGroup.position.y = 0.18 + e * 0.44 + breathe * 0.4 - workstationEmphasis * 1.15
    const orbitScale = THREE.MathUtils.lerp(1.0, 0.72, workstationEmphasis)
    orbitRingGroup.scale.set(orbitScale, orbitScale, orbitScale)

    // Update bobbing satellite caps + instanced pod bodies & collars when time advances
    if (timeChanged) {
      for (let i = 0; i < satellitePods.length; i++) {
        const y = Math.sin(elapsed * 1.4 + i * 0.9) * 0.14
        const layout = satelliteLayouts[i]
        satellitePods[i].position.y = y

        tempPos.set(layout.x, y, layout.z)
        tempMat.compose(tempPos, layout.quat, unitScale)
        podBodyInst.setMatrixAt(i, tempMat)

        tempPos.set(layout.x, y - 0.04, layout.z)
        tempMat.compose(tempPos, layout.quat, unitScale)
        podCollarInst.setMatrixAt(i, tempMat)
      }
      podBodyInst.instanceMatrix.needsUpdate = true
      podCollarInst.instanceMatrix.needsUpdate = true

      // Animate 36 protocol photon packets racing along the 6 Bezier fiber arcs
      for (let i = 0; i < packetTracks.length; i++) {
        const tr = packetTracks[i]
        let u = (elapsed * tr.speed + tr.offset) % 1
        if (tr.reverse) u = 1 - u
        const uNext = THREE.MathUtils.clamp(u + (tr.reverse ? -0.02 : 0.02), 0, 1)

        tr.curve.getPointAt(u, tempPos)
        tr.curve.getPointAt(uNext, tempNext)
        dirVec.subVectors(tempNext, tempPos).normalize()
        if (dirVec.lengthSq() > 0.0001) {
          tempQuat.setFromUnitVectors(upVec, dirVec)
        } else {
          tempQuat.identity()
        }

        const pulseScale = 0.6 + Math.sin(u * Math.PI) * 0.65
        tempScale.set(pulseScale, pulseScale, pulseScale)
        tempMat.compose(tempPos, tempQuat, tempScale)
        packetInst.setMatrixAt(i, tempMat)
      }
      packetInst.instanceMatrix.needsUpdate = true
      lastElapsed = elapsed
    }

    // Spatial GPU Display glides along the outer perimeter from front-right into Workstation focus
    const targetDispX = THREE.MathUtils.lerp(DISPLAY_PARK_X, 0.0, workstationEmphasis)
    const targetDispY =
      THREE.MathUtils.lerp(DISPLAY_PARK_Y + e * DISPLAY_EXPLODE_Y_GAIN, 0.56, workstationEmphasis) +
      breathe * 0.5
    const targetDispZ = THREE.MathUtils.lerp(DISPLAY_PARK_Z, 2.95, workstationEmphasis)
    const targetDispRotY = THREE.MathUtils.lerp(DISPLAY_PARK_ROT_Y, 0.0, workstationEmphasis)
    const targetDispRotX = THREE.MathUtils.lerp(DISPLAY_PARK_ROT_X, -0.02, workstationEmphasis)
    const targetDispScale = THREE.MathUtils.lerp(DISPLAY_PARK_SCALE, 1.06, workstationEmphasis)

    const [dx, dxOk] = dampSnap(spatialDisplayGroup.position.x, targetDispX, dispLerp)
    const [dy, dyOk] = dampSnap(spatialDisplayGroup.position.y, targetDispY, dispLerp)
    const [dz, dzOk] = dampSnap(spatialDisplayGroup.position.z, targetDispZ, dispLerp)
    const [ry, ryOk] = dampSnap(spatialDisplayGroup.rotation.y, targetDispRotY, dispLerp)
    const [rx, rxOk] = dampSnap(spatialDisplayGroup.rotation.x, targetDispRotX, dispLerp)
    const [ds, dsOk] = dampSnap(spatialDisplayGroup.scale.x, targetDispScale, dispLerp)

    spatialDisplayGroup.position.set(dx, dy, dz)
    spatialDisplayGroup.rotation.y = ry
    spatialDisplayGroup.rotation.x = rx
    spatialDisplayGroup.scale.set(ds, ds, ds)

    rigSettled = allSettled && dxOk && dyOk && dzOk && ryOk && rxOk && dsOk
  }

  const dispose = () => {
    disposed = true
    cancelWaferIdle()

    brushedMap.dispose()
    dialMap.dispose()
    capAtlasTex.dispose()
    instantHomeDarkTex?.dispose()
    instantHomeLightTex?.dispose()
    instantHomeDarkTex = null
    instantHomeLightTex = null
    waferTexturesToDispose.forEach((t) => t.dispose())
    waferTexturesToDispose.length = 0

    const geometries = new Set<THREE.BufferGeometry>()
    const materials = new Set<THREE.Material>([
      wireframeMat,
      hologramMat,
      coreAuraMat,
      floorGridMat,
      particleMat,
      chassisMetalMat,
      darkTrimMat,
      boltMetalMat,
      sapphireGlassMat,
      opticalLightGuideMat,
      nexusPrimaryArmMat,
      nexusCyanArmMat,
      nexusBlueArmMat,
      waferSubstrateMat,
      fiberColumnMat,
      verticalBeadMat,
      orbitTrackMat,
      podCollarMat,
      capAtlasMat,
      mergedArcsMat,
      packetMat,
      displayBezelMat,
      displayScreenMat,
      gyroOuterMat,
    ])

    for (const entry of switchableMeshes) {
      if (Array.isArray(entry.original)) {
        entry.original.forEach((m) => materials.add(m))
      } else {
        materials.add(entry.original)
      }
    }

    root.traverse((obj) => {
      if (obj instanceof THREE.Mesh || obj instanceof THREE.Points) {
        geometries.add(obj.geometry)
        if (Array.isArray(obj.material)) {
          obj.material.forEach((m) => materials.add(m))
        } else if (obj.material) {
          materials.add(obj.material)
        }
      }
    })

    geometries.forEach((g) => g.dispose())
    materials.forEach((m) => m.dispose())
  }

  // Apply initial aesthetic once with zero redundant re-application
  applyTheme(initialTheme, primaryHex, secondaryHex)
  applyMaterialMode('obsidian', initialTheme)

  return {
    root,
    topGlassGroup,
    nexusCoreGroup,
    waferGroups,
    waferMaterials,
    heatsinkBaseGroup,
    fiberColsInst,
    gyroOuter,
    gyroInner,
    orbitRingGroup,
    satellitePods,
    spatialDisplayGroup,
    displayScreenMat,
    floorGridMat,
    coreAuraMat,
    particleMat,
    hologramMat,
    hotspots,
    applyMaterialMode,
    applyTheme,
    setDisplayTexture,
    update,
    isSettled: () => rigSettled,
    dispose,
  }
}
