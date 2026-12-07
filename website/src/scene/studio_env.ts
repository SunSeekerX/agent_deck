import * as THREE from 'three'
import type { SiteTheme } from './types'

function buildStudioEnvironmentWithPmrem(
  pmrem: THREE.PMREMGenerator,
  theme: SiteTheme
): THREE.WebGLRenderTarget {
  const envScene = new THREE.Scene()
  const isLight = theme === 'light'

  // Studio dome shell
  const domeGeo = new THREE.SphereGeometry(28, 32, 24)
  const domeMat = new THREE.MeshBasicMaterial({
    color: isLight ? 0xdbe6f4 : 0x070c16,
    side: THREE.BackSide,
  })
  envScene.add(new THREE.Mesh(domeGeo, domeMat))

  const addSoftbox = (
    w: number,
    h: number,
    colorHex: number,
    intensity: number,
    pos: [number, number, number],
    lookAt: [number, number, number] = [0, 0, 0]
  ) => {
    const geo = new THREE.PlaneGeometry(w, h)
    const color = new THREE.Color(colorHex).multiplyScalar(intensity)
    const mat = new THREE.MeshBasicMaterial({ color, side: THREE.DoubleSide })
    const mesh = new THREE.Mesh(geo, mat)
    mesh.position.set(pos[0], pos[1], pos[2])
    mesh.lookAt(lookAt[0], lookAt[1], lookAt[2])
    envScene.add(mesh)
  }

  if (isLight) {
    // High-key Apple/Braun industrial gallery softboxes
    addSoftbox(22, 10, 0xffffff, 2.8, [0, 14, 2])
    addSoftbox(14, 9, 0xe0f2fe, 2.2, [14, 7, 10])
    addSoftbox(12, 8, 0xdbeafe, 1.9, [-14, 6, -8])
    addSoftbox(16, 4, 0x38dcfa, 1.6, [0, -8, 12])
    addSoftbox(18, 5, 0xf8fafc, 1.5, [0, 3, -15])
  } else {
    // Obsidian precision engineering darkroom with sharp cyan/cobalt rim panels
    addSoftbox(18, 5.5, 0xeef6ff, 3.4, [0, 14, 4])
    addSoftbox(12, 4.5, 0x38dcfa, 3.2, [14, 6, 8])
    addSoftbox(12, 5.5, 0x3b82f6, 2.8, [-14, 5, -7])
    addSoftbox(16, 2.2, 0xffffff, 2.6, [-6, 11, 12])
    addSoftbox(14, 3.0, 0x0ea5e9, 2.0, [9, -7, 10])
    addSoftbox(18, 2.5, 0x1e3a8a, 1.8, [0, 2, -16])
  }

  const renderTarget = pmrem.fromScene(envScene, 0.035)

  envScene.traverse((obj) => {
    if (obj instanceof THREE.Mesh) {
      obj.geometry.dispose()
      if (Array.isArray(obj.material)) {
        obj.material.forEach((m) => m.dispose())
      } else {
        obj.material.dispose()
      }
    }
  })

  return renderTarget
}

/**
 * Generates an offline, high-contrast procedural Studio Softbox PMREM environment map
 * so brushed titanium, machined bevels, and sapphire crystal glass exhibit realistic
 * specular highlights without downloading any external .hdr files.
 */
export function buildStudioEnvironment(
  renderer: THREE.WebGLRenderer,
  theme: SiteTheme
): THREE.WebGLRenderTarget {
  const pmrem = new THREE.PMREMGenerator(renderer)
  const renderTarget = buildStudioEnvironmentWithPmrem(pmrem, theme)
  pmrem.dispose()
  return renderTarget
}

export interface StudioEnvironmentCache {
  get: (theme: SiteTheme) => THREE.Texture
  warm: (theme: SiteTheme) => void
  dispose: () => void
}

/**
 * Dual-theme PMREM cache: bakes the active theme synchronously on Frame 0, reuses the same
 * PMREMGenerator to bake the opposite theme lazily (or during idle), then disposes the
 * generator immediately. All subsequent dark <-> light switches are O(1) texture swaps.
 */
export function createStudioEnvironmentCache(
  renderer: THREE.WebGLRenderer
): StudioEnvironmentCache {
  const targets: Partial<Record<SiteTheme, THREE.WebGLRenderTarget>> = {}
  let pmrem: THREE.PMREMGenerator | null = null
  let disposed = false

  const ensure = (theme: SiteTheme): THREE.WebGLRenderTarget => {
    const existing = targets[theme]
    if (existing) return existing
    if (!pmrem) {
      pmrem = new THREE.PMREMGenerator(renderer)
    }
    const target = buildStudioEnvironmentWithPmrem(pmrem, theme)
    targets[theme] = target
    if (targets.dark && targets.light && pmrem) {
      pmrem.dispose()
      pmrem = null
    }
    return target
  }

  return {
    get: (theme: SiteTheme) => ensure(theme).texture,
    warm: (theme: SiteTheme) => {
      if (disposed || targets[theme]) return
      ensure(theme)
    },
    dispose: () => {
      disposed = true
      pmrem?.dispose()
      pmrem = null
      targets.dark?.dispose()
      targets.light?.dispose()
      targets.dark = undefined
      targets.light = undefined
    },
  }
}
