import * as THREE from 'three'
import { OFFICIAL_PROTOCOLS, STORAGE_LAYERS } from '../data/architecture_data'
import {
  createAgentCapTexture,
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

export interface NexusRigHandle {
  root: THREE.Group
  topGlassGroup: THREE.Group
  nexusCoreGroup: THREE.Group
  waferGroups: THREE.Group[]
  waferMaterials: THREE.MeshPhysicalMaterial[]
  heatsinkBaseGroup: THREE.Group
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
  update: (elapsed: number, explode: number, focusedWafer: number | null, workstationEmphasis: number) => void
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

function createHollowSquircleShape(outerHalf: number, outerR: number, innerHalf: number, innerR: number): THREE.Shape {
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

export function buildNexusRig(initialTheme: SiteTheme): NexusRigHandle {
  const root = new THREE.Group()
  const brushedMap = createBrushedMetalTexture()
  const dialMap = createDialRingTexture()

  // Reusable math temporaries for zero per-frame allocations
  const tempPos = new THREE.Vector3()
  const tempNext = new THREE.Vector3()
  const tempQuat = new THREE.Quaternion()
  const tempScale = new THREE.Vector3(1, 1, 1)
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

  const sapphireGlassMat = new THREE.MeshPhysicalMaterial({
    color: 0xe0f2fe,
    metalness: 0.02,
    roughness: 0.04,
    transmission: 0.86,
    ior: 1.5,
    thickness: 0.18,
    transparent: true,
    opacity: 0.22,
    clearcoat: 1.0,
    clearcoatRoughness: 0.04,
    envMapIntensity: 1.85,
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

  const hologramMat = createHologramMaterial('#38DCFA')
  const coreAuraMat = createCoreAuraMaterial()
  const floorGridMat = createFloorGridMaterial(initialTheme === 'light')
  const particleMat = createParticleMaterial(initialTheme === 'light')

  // Track every mesh that participates in material/shader mode switching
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

  const bezelShape = createHollowSquircleShape(1.52, 0.58, 1.30, 0.46)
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

  // 4 Machined titanium corner hex fasteners
  const boltGeo = new THREE.CylinderGeometry(0.055, 0.055, 0.045, 6)
  const boltCoords: Array<[number, number]> = [
    [-1.16, -1.16],
    [1.16, -1.16],
    [1.16, 1.16],
    [-1.16, 1.16],
  ]
  for (const [bx, bz] of boltCoords) {
    const bolt = new THREE.Mesh(boltGeo, boltMetalMat)
    bolt.position.set(bx, 0.095, bz)
    registerSwitchable(bolt)
    topGlassGroup.add(bolt)
  }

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

  // Upper-Right cyan arm
  const cyanArm = new THREE.Mesh(halfCrossGeo, nexusCyanArmMat)
  cyanArm.rotation.y = Math.PI * 0.25
  cyanArm.position.set(0.39, 0.015, -0.39)
  registerSwitchable(cyanArm, true)
  nexusSculpture.add(cyanArm)

  // Lower-Left cobalt-blue arm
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
  // 4. EXPLODABLE 5-LAYER NATIVE DATA ENGINE WAFER STACK
  // =========================================================================
  const waferGroups: THREE.Group[] = []
  const waferMaterials: THREE.MeshPhysicalMaterial[] = []
  const waferTexturesToDispose: THREE.Texture[] = []

  const waferGeo = new THREE.BoxGeometry(2.44, 0.072, 2.44)
  const rimFrameShape = createHollowSquircleShape(1.30, 0.42, 1.22, 0.38)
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

  const pinGeo = new THREE.CylinderGeometry(0.036, 0.036, 0.10, 12)

  STORAGE_LAYERS.forEach((layer, idx) => {
    const group = new THREE.Group()
    group.position.y = -0.30 - idx * 0.14

    const { map, emissiveMap } = createWaferTextures(idx)
    waferTexturesToDispose.push(map, emissiveMap)

    const topMat = new THREE.MeshPhysicalMaterial({
      map,
      emissive: new THREE.Color(layer.accentHex),
      emissiveMap,
      emissiveIntensity: 0.95,
      metalness: 0.42,
      roughness: 0.24,
      clearcoat: 0.85,
      clearcoatRoughness: 0.12,
      transparent: true,
      opacity: 0.94,
    })
    waferMaterials.push(topMat)

    const sideMat = new THREE.MeshStandardMaterial({
      color: 0x0d1526,
      emissive: new THREE.Color(layer.accentHex),
      emissiveIntensity: 0.28,
      metalness: 0.72,
      roughness: 0.3,
    })

    // Multi-material box: +x, -x, +y (circuit face), -y, +z, -z
    const waferMesh = new THREE.Mesh(waferGeo, [sideMat, sideMat, topMat, sideMat, sideMat, sideMat])
    registerSwitchable(waferMesh)
    group.add(waferMesh)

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

    // 4 Corner standoff pins
    for (const [px, pz] of [
      [-1.08, -1.08],
      [1.08, -1.08],
      [1.08, 1.08],
      [-1.08, 1.08],
    ]) {
      const pin = new THREE.Mesh(pinGeo, boltMetalMat)
      pin.position.set(px, 0, pz)
      registerSwitchable(pin)
      group.add(pin)
    }

    waferGroups.push(group)
    root.add(group)
  })

  // =========================================================================
  // 5. CNC MACHINED HEATSINK BASE MONOLITH (12 COOLING FINS)
  // =========================================================================
  const heatsinkBaseGroup = new THREE.Group()
  heatsinkBaseGroup.position.y = -1.10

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

  // 12 Precision machined underside heatsink fins
  const finGeo = new THREE.BoxGeometry(2.38, 0.12, 0.045)
  for (let i = 0; i < 12; i++) {
    const z = -1.04 + (i / 11) * 2.08
    const fin = new THREE.Mesh(finGeo, darkTrimMat)
    fin.position.set(0, -0.14, z)
    registerSwitchable(fin)
    heatsinkBaseGroup.add(fin)
  }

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
  const fiberColumnMat = new THREE.MeshPhysicalMaterial({
    color: 0x38dcfa,
    emissive: 0x0ea5e9,
    emissiveIntensity: 0.65,
    transparent: true,
    opacity: 0.42,
    roughness: 0.1,
  })
  const fiberColumns: THREE.Mesh[] = []
  const fiberCoords: Array<[number, number]> = [
    [-0.64, -0.64],
    [0.64, -0.64],
    [0.64, 0.64],
    [-0.64, 0.64],
  ]
  for (const [fx, fz] of fiberCoords) {
    const col = new THREE.Mesh(fiberColumnGeo, fiberColumnMat)
    col.position.set(fx, -0.5, fz)
    fiberColumns.push(col)
    root.add(col)
  }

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
  const verticalPulseInst = new THREE.InstancedMesh(verticalBeadGeo, verticalBeadMat, verticalPulseCount)
  for (let i = 0; i < verticalPulseCount; i++) {
    const [fx, fz] = fiberCoords[i % fiberCoords.length]
    const layerColor = new THREE.Color(STORAGE_LAYERS[i % STORAGE_LAYERS.length].accentHex)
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
  // 7. 8 FLAGSHIP AGENT CONSTELLATION SATELLITES + 6 PROTOCOL FIBER ARCS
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
  const podTexturesToDispose: THREE.Texture[] = []
  const podHousingGeo = new THREE.BoxGeometry(0.46, 0.14, 0.46)
  const podCapGeo = new THREE.PlaneGeometry(0.40, 0.40)
  podCapGeo.rotateX(-Math.PI * 0.5)
  const podCollarGeo = new THREE.BoxGeometry(0.50, 0.04, 0.50)

  FLAGSHIP_SATELLITES.forEach((sat, idx) => {
    const angle = (idx / FLAGSHIP_SATELLITES.length) * Math.PI * 2
    const radius = 3.22
    const pod = new THREE.Group()
    pod.position.set(Math.cos(angle) * radius, Math.sin(angle * 2) * 0.16, Math.sin(angle) * radius)
    pod.lookAt(0, 0, 0)

    const body = new THREE.Mesh(podHousingGeo, chassisMetalMat)
    registerSwitchable(body)
    pod.add(body)

    const collarMat = new THREE.MeshStandardMaterial({
      color: new THREE.Color(sat.color),
      emissive: new THREE.Color(sat.color),
      emissiveIntensity: 1.4,
      roughness: 0.2,
    })
    const collar = new THREE.Mesh(podCollarGeo, collarMat)
    collar.position.y = -0.04
    registerSwitchable(collar, true)
    pod.add(collar)

    const capTex = createAgentCapTexture(sat.short, sat.color)
    podTexturesToDispose.push(capTex)
    const capMat = new THREE.MeshStandardMaterial({
      map: capTex,
      roughness: 0.26,
      metalness: 0.35,
    })
    const cap = new THREE.Mesh(podCapGeo, capMat)
    cap.position.y = 0.072
    pod.add(cap)

    satellitePods.push(pod)
    orbitRingGroup.add(pod)
  })

  // 6 Star-Topology Protocol Fiber Arcs + 36 Animated Streaming Photon Packets
  const packetTracks: PacketTrack[] = []
  const packetsPerProtocol = 6
  const totalPackets = OFFICIAL_PROTOCOLS.length * packetsPerProtocol

  OFFICIAL_PROTOCOLS.forEach((proto, idx) => {
    const angle = (idx / OFFICIAL_PROTOCOLS.length) * Math.PI * 2 + Math.PI * 0.16
    const outerRadius = 3.22
    const start = new THREE.Vector3(Math.cos(angle) * outerRadius, 0.02, Math.sin(angle) * outerRadius)
    const mid1 = new THREE.Vector3(Math.cos(angle + 0.18) * 2.15, 0.62 + (idx % 2) * 0.26, Math.sin(angle + 0.18) * 2.15)
    const mid2 = new THREE.Vector3(Math.cos(angle - 0.12) * 1.05, 0.36, Math.sin(angle - 0.12) * 1.05)
    const end = new THREE.Vector3(0, 0.12, 0)

    const curve = new THREE.CatmullRomCurve3([start, mid1, mid2, end])
    const tubeGeo = new THREE.TubeGeometry(curve, 36, 0.011, 6, false)
    const tubeMat = new THREE.MeshBasicMaterial({
      color: new THREE.Color(proto.accentHex),
      transparent: true,
      opacity: 0.46,
      blending: THREE.AdditiveBlending,
      depthWrite: false,
    })
    const tubeMesh = new THREE.Mesh(tubeGeo, tubeMat)
    orbitRingGroup.add(tubeMesh)

    const protoColor = new THREE.Color(proto.accentHex)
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

  const packetGeo = new THREE.CapsuleGeometry(0.032, 0.14, 6, 10)
  const packetMat = new THREE.MeshBasicMaterial({
    color: 0xffffff,
    transparent: true,
    opacity: 0.95,
    blending: THREE.AdditiveBlending,
    depthWrite: false,
  })
  const packetInst = new THREE.InstancedMesh(packetGeo, packetMat, totalPackets)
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
  const spatialDisplayGroup = new THREE.Group()
  spatialDisplayGroup.position.set(2.85, 0.92, -2.15)
  spatialDisplayGroup.rotation.set(-0.04, -0.58, 0.02)

  // Thin unibody machined titanium backing chassis (16:10 aspect ratio = 3.2 x 2.0)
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

  // Subtle glowing rim border around the floating display
  const dispRimGeo = new THREE.BoxGeometry(3.36, 2.16, 0.032)
  const dispRimMesh = new THREE.Mesh(dispRimGeo, opticalLightGuideMat)
  dispRimMesh.position.z = -0.015
  registerSwitchable(dispRimMesh, true)
  spatialDisplayGroup.add(dispRimMesh)

  // Self-illuminated OLED screen surface carrying live 2x AgentDeck GPU screenshots
  // Synchronously pre-seeded with instant Home Console texture so Frame 0 is NEVER black!
  const instantHomeDarkTex = createInstantHomeScreenTexture(false)
  const instantHomeLightTex = createInstantHomeScreenTexture(true)
  const displayScreenMat = new THREE.MeshBasicMaterial({
    map: initialTheme === 'light' ? instantHomeLightTex : instantHomeDarkTex,
    toneMapped: false,
  })
  const dispScreenGeo = new THREE.PlaneGeometry(3.20, 2.00)
  const dispScreenMesh = new THREE.Mesh(dispScreenGeo, displayScreenMat)
  dispScreenMesh.position.z = 0.042
  registerSwitchable(dispScreenMesh, true)
  spatialDisplayGroup.add(dispScreenMesh)

  // Rear aluminum architectural hinge emblem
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
  anchorOrbit.position.set(2.45, 0.45, 2.15)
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

  const applyTheme = (theme: SiteTheme, primaryHex?: string, secondaryHex?: string) => {
    const isLight = theme === 'light'
    const pri = primaryHex || (isLight ? '#2563EB' : '#38DCFA')
    const sec = secondaryHex || (isLight ? '#0EA5E9' : '#3B82F6')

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
      displayScreenMat.map = isLight ? instantHomeLightTex : instantHomeDarkTex
      displayScreenMat.needsUpdate = true
    }
  }

  const applyMaterialMode = (mode: MaterialModeId, theme: SiteTheme) => {
    const isCeramic = mode === 'ceramic' || (mode === 'obsidian' && theme === 'light')

    // Update PBR base palette
    if (isCeramic) {
      chassisMetalMat.color.setHex(mode === 'ceramic' ? 0xdbe3ee : 0xc5d1e0)
      chassisMetalMat.metalness = 0.62
      chassisMetalMat.roughness = 0.22
      darkTrimMat.color.setHex(0x1e293b)
      darkTrimMat.metalness = 0.68
      darkTrimMat.roughness = 0.30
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
      darkTrimMat.metalness = 0.80
      darkTrimMat.roughness = 0.34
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
        entry.mesh.material = entry.keepInHologram && entry.mesh === dispScreenMesh ? entry.original : hologramMat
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
  const update = (
    elapsed: number,
    explode: number,
    focusedWafer: number | null,
    workstationEmphasis: number
  ) => {
    const e = THREE.MathUtils.clamp(explode, 0, 1)
    const breathe = Math.sin(elapsed * 1.4) * 0.045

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
    waferGroups.forEach((grp, idx) => {
      const targetY = topWaferY - idx * waferPitch
      lowestWaferY = targetY
      grp.position.y = targetY

      const isFocused = focusedWafer === idx
      const targetZ = isFocused ? 0.56 : 0
      grp.position.z += (targetZ - grp.position.z) * 0.12

      const mat = waferMaterials[idx]
      const targetEmissive = isFocused ? 1.85 : 0.75 + e * 0.55
      mat.emissiveIntensity += (targetEmissive - mat.emissiveIntensity) * 0.12
    })

    heatsinkBaseGroup.position.y = lowestWaferY - 0.32 - e * 0.24

    // Stretch vertical quartz fiber bus cleanly between heatsink and Nexus Core
    const busTop = nexusCoreGroup.position.y - 0.12
    const busBottom = heatsinkBaseGroup.position.y + 0.08
    const busHeight = Math.max(0.3, busTop - busBottom)
    const busCenterY = (busTop + busBottom) * 0.5
    for (const col of fiberColumns) {
      col.position.y = busCenterY
      col.scale.y = busHeight
    }

    // Rising glowing photon beads inside vertical bus columns
    for (let i = 0; i < verticalPulses.length; i++) {
      const vp = verticalPulses[i]
      const t = (elapsed * vp.speed + vp.phase) % 1
      const y = busBottom + t * busHeight
      const s = Math.sin(t * Math.PI) * 0.95 + 0.25
      tempPos.set(vp.x, y, vp.z)
      tempQuat.identity()
      tempScale.set(s, s, s)
      tempMat.compose(tempPos, tempQuat, tempScale)
      verticalPulseInst.setMatrixAt(i, tempMat)
    }
    verticalPulseInst.instanceMatrix.needsUpdate = true

    // Slow celestial rotation of 8 flagship agent satellites & 6 protocol curves
    // Gracefully recede orbit ring downward/smaller in Workstation mode so zero meshes cut through the GPU display
    orbitRingGroup.rotation.y = elapsed * 0.14
    orbitRingGroup.position.y = 0.18 + e * 0.44 + breathe * 0.4 - workstationEmphasis * 1.15
    const orbitScale = THREE.MathUtils.lerp(1.0, 0.72, workstationEmphasis)
    orbitRingGroup.scale.set(orbitScale, orbitScale, orbitScale)

    // Gently bob individual satellite pods
    for (let i = 0; i < satellitePods.length; i++) {
      const pod = satellitePods[i]
      pod.position.y = Math.sin(elapsed * 1.4 + i * 0.9) * 0.14
    }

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

    // Spatial GPU Display swings cleanly in front of the core with zero mesh intersection when Workstation view is active
    const targetDispX = THREE.MathUtils.lerp(2.75, 0.0, workstationEmphasis)
    const targetDispY = THREE.MathUtils.lerp(0.92 + e * 0.25, 0.56, workstationEmphasis) + breathe * 0.5
    const targetDispZ = THREE.MathUtils.lerp(-2.25, 2.95, workstationEmphasis)
    const targetDispRotY = THREE.MathUtils.lerp(-0.56, 0.0, workstationEmphasis)
    const targetDispRotX = THREE.MathUtils.lerp(-0.04, -0.02, workstationEmphasis)
    const targetDispScale = THREE.MathUtils.lerp(0.84, 1.06, workstationEmphasis)

    spatialDisplayGroup.position.x += (targetDispX - spatialDisplayGroup.position.x) * 0.09
    spatialDisplayGroup.position.y += (targetDispY - spatialDisplayGroup.position.y) * 0.09
    spatialDisplayGroup.position.z += (targetDispZ - spatialDisplayGroup.position.z) * 0.09
    spatialDisplayGroup.rotation.y += (targetDispRotY - spatialDisplayGroup.rotation.y) * 0.09
    spatialDisplayGroup.rotation.x += (targetDispRotX - spatialDisplayGroup.rotation.x) * 0.09
    const nextS = spatialDisplayGroup.scale.x + (targetDispScale - spatialDisplayGroup.scale.x) * 0.09
    spatialDisplayGroup.scale.set(nextS, nextS, nextS)
  }

  const dispose = () => {
    brushedMap.dispose()
    dialMap.dispose()
    instantHomeDarkTex.dispose()
    instantHomeLightTex.dispose()
    waferTexturesToDispose.forEach((t) => t.dispose())
    podTexturesToDispose.forEach((t) => t.dispose())
    wireframeMat.dispose()
    hologramMat.dispose()
    coreAuraMat.dispose()
    floorGridMat.dispose()
    particleMat.dispose()
    root.traverse((obj) => {
      if (obj instanceof THREE.Mesh || obj instanceof THREE.Points) {
        obj.geometry.dispose()
        if (Array.isArray(obj.material)) {
          obj.material.forEach((m) => m.dispose())
        } else if (obj.material) {
          obj.material.dispose()
        }
      }
    })
  }

  // Apply initial aesthetic
  applyTheme(initialTheme)
  applyMaterialMode('obsidian', initialTheme)

  return {
    root,
    topGlassGroup,
    nexusCoreGroup,
    waferGroups,
    waferMaterials,
    heatsinkBaseGroup,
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
    dispose,
  }
}
