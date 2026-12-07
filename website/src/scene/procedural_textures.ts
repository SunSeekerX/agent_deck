import * as THREE from 'three'
import { STORAGE_LAYERS } from '../data/architecture_data'

/**
 * Deterministic PRNG so procedural circuit traces look engineered and identical across frames.
 */
function mulberry32(seed: number): () => number {
  let a = seed >>> 0
  return () => {
    a |= 0
    a = (a + 0x6d2b79f5) | 0
    let t = Math.imul(a ^ (a >>> 15), 1 | a)
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
}

/**
 * Generates an anisotropic brushed titanium roughness/bump texture for machined chassis parts.
 */
export function createBrushedMetalTexture(): THREE.CanvasTexture {
  const size = 256
  const canvas = document.createElement('canvas')
  canvas.width = size
  canvas.height = size
  const ctx = canvas.getContext('2d')
  if (ctx) {
    ctx.fillStyle = '#808080'
    ctx.fillRect(0, 0, size, size)
    const rand = mulberry32(4219)
    for (let y = 0; y < size; y++) {
      const lum = 112 + Math.floor(rand() * 32)
      ctx.fillStyle = `rgb(${lum},${lum},${lum})`
      ctx.fillRect(0, y, size, 1)
    }
    for (let i = 0; i < 300; i++) {
      const y = rand() * size
      const x = rand() * size
      const len = 24 + rand() * 96
      const alpha = 0.04 + rand() * 0.08
      ctx.fillStyle = rand() > 0.5 ? `rgba(255,255,255,${alpha})` : `rgba(0,0,0,${alpha})`
      ctx.fillRect(x, y, len, 1)
    }
  }
  const tex = new THREE.CanvasTexture(canvas)
  tex.wrapS = THREE.RepeatWrapping
  tex.wrapT = THREE.RepeatWrapping
  tex.repeat.set(2, 2)
  tex.needsUpdate = true
  return tex
}

/**
 * Generates a crisp 512x512 procedural silicon-glass wafer surface map + emissive circuit mask
 * for each of the 5 native storage engine layers (4x less VRAM & Frame-0 paint work than 1024).
 */
export function createWaferTextures(waferIndex: number): {
  map: THREE.CanvasTexture
  emissiveMap: THREE.CanvasTexture
} {
  const layer = STORAGE_LAYERS[waferIndex] || STORAGE_LAYERS[0]
  const logicalSize = 1024
  const pixelSize = 512
  const scale = pixelSize / logicalSize

  const colorCanvas = document.createElement('canvas')
  colorCanvas.width = pixelSize
  colorCanvas.height = pixelSize
  const cctx = colorCanvas.getContext('2d')!
  cctx.scale(scale, scale)

  const glowCanvas = document.createElement('canvas')
  glowCanvas.width = pixelSize
  glowCanvas.height = pixelSize
  const gctx = glowCanvas.getContext('2d')!
  gctx.scale(scale, scale)

  const size = logicalSize

  // Dark obsidian silicon substrate
  const grad = cctx.createLinearGradient(0, 0, size, size)
  grad.addColorStop(0, '#0a1222')
  grad.addColorStop(0.5, '#0f1b32')
  grad.addColorStop(1, '#09101d')
  cctx.fillStyle = grad
  cctx.fillRect(0, 0, size, size)

  gctx.fillStyle = '#000000'
  gctx.fillRect(0, 0, size, size)

  // Micro calibration grid
  cctx.strokeStyle = 'rgba(148, 163, 184, 0.08)'
  cctx.lineWidth = 1
  const step = 32
  for (let p = step; p < size; p += step) {
    cctx.beginPath()
    cctx.moveTo(p, 40)
    cctx.lineTo(p, size - 40)
    cctx.stroke()

    cctx.beginPath()
    cctx.moveTo(40, p)
    cctx.lineTo(size - 40, p)
    cctx.stroke()
  }

  // Outer perimeter bevel bus frame
  const drawFrame = (ctx: CanvasRenderingContext2D, stroke: string, width: number, inset: number) => {
    ctx.strokeStyle = stroke
    ctx.lineWidth = width
    ctx.beginPath()
    ctx.roundRect(inset, inset, size - inset * 2, size - inset * 2, 76)
    ctx.stroke()
  }
  drawFrame(cctx, layer.accentHex, 4, 42)
  drawFrame(cctx, 'rgba(226, 232, 240, 0.22)', 2, 62)
  drawFrame(gctx, layer.accentHex, 5, 42)

  // Center core socket die
  cctx.fillStyle = 'rgba(15, 23, 42, 0.92)'
  cctx.strokeStyle = layer.accentHex
  cctx.lineWidth = 3
  cctx.beginPath()
  cctx.roundRect(size * 0.34, size * 0.34, size * 0.32, size * 0.32, 34)
  cctx.fill()
  cctx.stroke()

  gctx.strokeStyle = layer.accentHex
  gctx.lineWidth = 3.5
  gctx.beginPath()
  gctx.roundRect(size * 0.34, size * 0.34, size * 0.32, size * 0.32, 34)
  gctx.stroke()

  // Procedural orthogonal PCB bus traces radiating from the central die
  const rand = mulberry32(9001 + waferIndex * 137)
  const traceCount = 26
  for (let i = 0; i < traceCount; i++) {
    const side = i % 4
    const offset = (rand() - 0.5) * 240
    let x0 = size * 0.5
    let y0 = size * 0.5
    let dx = 0
    let dy = 0
    if (side === 0) {
      x0 = size * 0.5 + offset
      y0 = size * 0.34
      dy = -1
    } else if (side === 1) {
      x0 = size * 0.66
      y0 = size * 0.5 + offset
      dx = 1
    } else if (side === 2) {
      x0 = size * 0.5 + offset
      y0 = size * 0.66
      dy = 1
    } else {
      x0 = size * 0.34
      y0 = size * 0.5 + offset
      dx = -1
    }

    const seg1 = 60 + rand() * 110
    const jog = (rand() - 0.5) * 90
    const seg2 = 75 + rand() * 90

    const x1 = x0 + dx * seg1
    const y1 = y0 + dy * seg1
    const x2 = x1 + (dy !== 0 ? jog : dx * 40)
    const y2 = y1 + (dx !== 0 ? jog : dy * 40)
    const x3 = Math.max(84, Math.min(size - 84, x2 + dx * seg2))
    const y3 = Math.max(84, Math.min(size - 84, y2 + dy * seg2))

    const isBright = i % 3 === 0
    const drawTrace = (ctx: CanvasRenderingContext2D, color: string, w: number) => {
      ctx.strokeStyle = color
      ctx.lineWidth = w
      ctx.lineCap = 'round'
      ctx.lineJoin = 'round'
      ctx.beginPath()
      ctx.moveTo(x0, y0)
      ctx.lineTo(x1, y1)
      ctx.lineTo(x2, y2)
      ctx.lineTo(x3, y3)
      ctx.stroke()

      ctx.fillStyle = color
      ctx.beginPath()
      ctx.arc(x3, y3, w * 1.9, 0, Math.PI * 2)
      ctx.fill()
    }

    drawTrace(cctx, isBright ? layer.accentHex : 'rgba(148, 163, 184, 0.34)', isBright ? 3.2 : 2)
    if (isBright) {
      drawTrace(gctx, layer.accentHex, 3.2)
    }
  }

  // Laser-etched tier code & engine label along front bezel edge
  const drawLabel = (ctx: CanvasRenderingContext2D, primary: string, secondary: string) => {
    ctx.textAlign = 'center'
    ctx.fillStyle = primary
    ctx.font = '700 34px "JetBrains Mono", Consolas, monospace'
    ctx.fillText(layer.tierCode, size * 0.5, size - 134)

    ctx.fillStyle = secondary
    ctx.font = '700 44px "AgentDeck Nunito", system-ui, sans-serif'
    ctx.fillText(layer.engineName, size * 0.5, size - 80)

    // Top edge inverse stamp
    ctx.font = '600 24px "JetBrains Mono", Consolas, monospace'
    ctx.fillStyle = primary
    ctx.fillText(layer.pathLabel.toUpperCase(), size * 0.5, 114)
  }

  drawLabel(cctx, layer.accentHex, '#F1F5F9')
  drawLabel(gctx, layer.accentHex, layer.accentHex)

  // Corner fiducial crosshairs
  const corners = [
    [118, 118],
    [size - 118, 118],
    [118, size - 118],
    [size - 118, size - 118],
  ]
  for (const [cx, cy] of corners) {
    cctx.strokeStyle = 'rgba(226, 232, 240, 0.4)'
    cctx.lineWidth = 2.5
    cctx.beginPath()
    cctx.arc(cx, cy, 16, 0, Math.PI * 2)
    cctx.stroke()
    cctx.fillStyle = layer.accentHex
    cctx.beginPath()
    cctx.arc(cx, cy, 5, 0, Math.PI * 2)
    cctx.fill()
  }

  const map = new THREE.CanvasTexture(colorCanvas)
  map.colorSpace = THREE.SRGBColorSpace
  map.anisotropy = 4
  map.needsUpdate = true

  const emissiveMap = new THREE.CanvasTexture(glowCanvas)
  emissiveMap.colorSpace = THREE.SRGBColorSpace
  emissiveMap.anisotropy = 4
  emissiveMap.needsUpdate = true

  return { map, emissiveMap }
}

/**
 * Packs all 8 flagship agent satellite caps into a single 4x2 GPU texture atlas
 * (1 texture upload & 1 shared material instead of 8 separate CanvasTextures).
 */
export function createAgentCapsAtlasTexture(
  satellites: ReadonlyArray<{ short: string; color: string }>
): THREE.CanvasTexture {
  const cols = 4
  const rows = 2
  const tile = 256
  const canvas = document.createElement('canvas')
  canvas.width = cols * tile
  canvas.height = rows * tile
  const ctx = canvas.getContext('2d')!

  satellites.forEach((sat, idx) => {
    const col = idx % cols
    const row = Math.floor(idx / cols)
    const ox = col * tile
    const oy = row * tile

    ctx.save()
    ctx.translate(ox, oy)

    const grad = ctx.createRadialGradient(
      tile * 0.4,
      tile * 0.35,
      12,
      tile * 0.5,
      tile * 0.5,
      tile * 0.6
    )
    grad.addColorStop(0, '#1e293b')
    grad.addColorStop(1, '#090e19')
    ctx.fillStyle = grad
    ctx.fillRect(0, 0, tile, tile)

    ctx.strokeStyle = sat.color
    ctx.lineWidth = 10
    ctx.beginPath()
    ctx.roundRect(18, 18, tile - 36, tile - 36, 44)
    ctx.stroke()

    ctx.fillStyle = sat.color
    ctx.beginPath()
    ctx.arc(tile - 52, 52, 11, 0, Math.PI * 2)
    ctx.fill()

    ctx.fillStyle = '#F8FAFC'
    ctx.textAlign = 'center'
    ctx.textBaseline = 'middle'
    ctx.font = '800 44px "AgentDeck Nunito", system-ui, sans-serif'
    ctx.fillText(sat.short, tile * 0.5, tile * 0.52)

    ctx.fillStyle = sat.color
    ctx.font = '700 18px "JetBrains Mono", Consolas, monospace'
    ctx.fillText('TIER-1', tile * 0.5, tile - 48)

    ctx.restore()
  })

  const tex = new THREE.CanvasTexture(canvas)
  tex.colorSpace = THREE.SRGBColorSpace
  tex.anisotropy = 4
  tex.needsUpdate = true
  return tex
}

/**
 * Generates a precision dial ring texture etched with L0-L4 concentric layer markers.
 */
export function createDialRingTexture(): THREE.CanvasTexture {
  const w = 1024
  const h = 128
  const canvas = document.createElement('canvas')
  canvas.width = w
  canvas.height = h
  const ctx = canvas.getContext('2d')!

  ctx.clearRect(0, 0, w, h)
  for (let i = 0; i < 128; i++) {
    const x = (i / 128) * w
    const major = i % 16 === 0
    const mid = i % 4 === 0
    ctx.fillStyle = major
      ? 'rgba(56, 220, 250, 0.92)'
      : mid
        ? 'rgba(148, 163, 184, 0.55)'
        : 'rgba(148, 163, 184, 0.25)'
    const tickH = major ? 34 : mid ? 18 : 10
    ctx.fillRect(x, 12, major ? 3 : 1.5, tickH)
  }

  const labels = ['L0 KIT', 'L1 CORE', 'L2 DRIVERS', 'L3 MODULES (20)', 'L4 SHELL', 'CANONICAL IR', 'FAST-PATH', 'NATIVE GPU']
  ctx.font = '700 20px "JetBrains Mono", Consolas, monospace'
  ctx.fillStyle = 'rgba(224, 242, 254, 0.85)'
  ctx.textAlign = 'center'
  labels.forEach((lbl, idx) => {
    const x = ((idx + 0.5) / labels.length) * w
    ctx.fillText(lbl, x, 86)
  })

  const tex = new THREE.CanvasTexture(canvas)
  tex.wrapS = THREE.RepeatWrapping
  tex.wrapT = THREE.ClampToEdgeWrapping
  tex.anisotropy = 4
  tex.needsUpdate = true
  return tex
}

/**
 * Synchronous Frame-0 AgentDeck Home Console canvas texture (aspect-matched 640x400)
 * so the floating 3D GPU screen NEVER renders black while high-res 2x WebP captures decode.
 */
export function createInstantHomeScreenTexture(isLight: boolean): THREE.CanvasTexture {
  const logicalW = 1024
  const logicalH = 640
  const pixelW = 640
  const pixelH = 400
  const canvas = document.createElement('canvas')
  canvas.width = pixelW
  canvas.height = pixelH
  const ctx = canvas.getContext('2d')!
  ctx.scale(pixelW / logicalW, pixelH / logicalH)

  const w = logicalW
  const h = logicalH

  // Base window surface
  ctx.fillStyle = isLight ? '#EEF2F7' : '#0E131F'
  ctx.fillRect(0, 0, w, h)

  // Left sidebar
  ctx.fillStyle = isLight ? '#E4EAF2' : '#0A0F1A'
  ctx.fillRect(0, 0, 196, h)

  // Top bar
  ctx.fillStyle = isLight ? '#F8FAFC' : '#121928'
  ctx.fillRect(196, 0, w - 196, 56)

  // Brand mark
  ctx.fillStyle = '#2563EB'
  ctx.beginPath()
  ctx.roundRect(18, 16, 28, 28, 8)
  ctx.fill()
  ctx.fillStyle = isLight ? '#0F172A' : '#F1F5F9'
  ctx.font = '800 18px system-ui, sans-serif'
  ctx.fillText('AGENTDECK', 56, 36)

  // Gateway live pill
  ctx.fillStyle = 'rgba(16, 185, 129, 0.18)'
  ctx.beginPath()
  ctx.roundRect(w - 220, 14, 196, 28, 14)
  ctx.fill()
  ctx.fillStyle = '#10B981'
  ctx.font = '700 13px Consolas, monospace'
  ctx.fillText('● Gateway 127.0.0.1:18787', w - 204, 33)

  // Sidebar items
  const navLabels = ['Agent 配置', 'OAuth 账号', '对话历史', 'MCP 服务', '协议网关', '原生终端', '空间分析']
  navLabels.forEach((lbl, i) => {
    const y = 84 + i * 42
    if (i === 0) {
      ctx.fillStyle = isLight ? 'rgba(37, 99, 235, 0.14)' : 'rgba(56, 220, 250, 0.16)'
      ctx.beginPath()
      ctx.roundRect(14, y - 20, 168, 32, 8)
      ctx.fill()
    }
    ctx.fillStyle = i === 0 ? (isLight ? '#2563EB' : '#38DCFA') : isLight ? '#475569' : '#94A3B8'
    ctx.font = '600 14px system-ui, sans-serif'
    ctx.fillText(lbl, 28, y)
  })

  // Agent cards grid
  const agents = [
    { name: 'Claude Code', model: 'claude-sonnet-4-5', color: '#F97316' },
    { name: 'Codex CLI', model: 'gpt-5.4 · Responses', color: '#10B981' },
    { name: 'Gemini CLI', model: 'gemini-2.5-pro', color: '#3B82F6' },
    { name: 'Grok Build', model: 'grok-4.7 · OIDC', color: '#E2E8F0' },
    { name: 'OpenCode', model: 'opencode.jsonc', color: '#38DCFA' },
    { name: 'Antigravity', model: 'gemini-3-pro · IDE', color: '#0EA5E9' },
  ]
  agents.forEach((a, idx) => {
    const col = idx % 2
    const row = Math.floor(idx / 2)
    const x = 220 + col * 392
    const y = 80 + row * 176
    ctx.fillStyle = isLight ? '#FFFFFF' : '#151E30'
    ctx.strokeStyle = isLight ? 'rgba(15,23,42,0.1)' : 'rgba(148,163,184,0.16)'
    ctx.lineWidth = 1.5
    ctx.beginPath()
    ctx.roundRect(x, y, 372, 156, 16)
    ctx.fill()
    ctx.stroke()

    ctx.fillStyle = a.color
    ctx.beginPath()
    ctx.roundRect(x + 18, y + 18, 34, 34, 9)
    ctx.fill()

    ctx.fillStyle = isLight ? '#0F172A' : '#F8FAFC'
    ctx.font = '800 18px system-ui, sans-serif'
    ctx.fillText(a.name, x + 64, y + 40)

    ctx.fillStyle = isLight ? '#2563EB' : '#38DCFA'
    ctx.font = '600 14px Consolas, monospace'
    ctx.fillText(a.model, x + 20, y + 92)

    ctx.fillStyle = isLight ? '#E2E8F0' : '#1E293B'
    ctx.beginPath()
    ctx.roundRect(x + 20, y + 112, 140, 26, 8)
    ctx.fill()
    ctx.fillStyle = isLight ? '#334155' : '#CBD5E1'
    ctx.font = '600 12px system-ui, sans-serif'
    ctx.fillText('一键切换上游 · 打开', x + 32, y + 129)
  })

  const tex = new THREE.CanvasTexture(canvas)
  tex.colorSpace = THREE.SRGBColorSpace
  tex.anisotropy = 4
  tex.needsUpdate = true
  return tex
}
