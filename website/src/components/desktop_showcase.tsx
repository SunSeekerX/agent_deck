import { ArrowUpRight, Monitor, Sparkles } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import type { AppLocaleCode, SiteCopyShape } from '../data/locales_16'
import type { DisplayScreenId } from '../scene/types'

interface DesktopShowcaseProps {
  localeCode: AppLocaleCode
  copy: SiteCopyShape
  onOpenIn3DDisplay: (screenId: DisplayScreenId) => void
}

const VALID_3D_SCREENS = new Set<string>([
  'agents_dark',
  'terminal_dark',
  'gateway_dark',
  'software_dark',
  'agents_light',
  'canvas_light',
])

export function DesktopShowcase({ copy, onOpenIn3DDisplay }: DesktopShowcaseProps) {
  const t = copy.previews
  const [activeIndex, setActiveIndex] = useState(0)
  const containerRef = useRef<HTMLDivElement | null>(null)
  const frameRef = useRef<HTMLDivElement | null>(null)
  const rafRef = useRef<number>(0)
  const pointerPosRef = useRef<{ x: number; y: number }>({ x: 0, y: 0 })

  const active = t.items[activeIndex] || t.items[0]

  useEffect(() => {
    return () => {
      if (rafRef.current) {
        window.cancelAnimationFrame(rafRef.current)
        rafRef.current = 0
      }
    }
  }, [])

  const handlePointerMove = (ev: React.PointerEvent<HTMLDivElement>) => {
    pointerPosRef.current.x = ev.clientX
    pointerPosRef.current.y = ev.clientY
    if (rafRef.current !== 0) return
    rafRef.current = window.requestAnimationFrame(() => {
      rafRef.current = 0
      const frame = frameRef.current
      const host = containerRef.current
      if (!frame || !host) return
      const rect = host.getBoundingClientRect()
      if (rect.width <= 0 || rect.height <= 0) return
      const nx = (pointerPosRef.current.x - rect.left) / rect.width - 0.5
      const ny = (pointerPosRef.current.y - rect.top) / rect.height - 0.5
      const rx = (-ny * 6.5).toFixed(2)
      const ry = (nx * 8.0).toFixed(2)
      frame.style.transform = `rotateX(${rx}deg) rotateY(${ry}deg)`
    })
  }

  const handlePointerLeave = () => {
    if (rafRef.current !== 0) {
      window.cancelAnimationFrame(rafRef.current)
      rafRef.current = 0
    }
    if (frameRef.current) {
      frameRef.current.style.transform = 'rotateX(0deg) rotateY(0deg)'
    }
  }

  return (
    <section id="previews" className="relative py-20 sm:py-24">
      <div className="mx-auto max-w-[1760px] px-5 sm:px-8 xl:px-12">
        <div className="max-w-3xl">
          <div className="font-mono-tech inline-flex items-center gap-2 text-[12px] font-bold tracking-widest text-[var(--accent-cyan)] uppercase">
            <Monitor className="h-3.5 w-3.5" />
            <span>{t.eyebrow}</span>
          </div>
          <h2 className="mt-3 text-[28px] leading-tight font-extrabold tracking-tight text-[var(--text-primary)] sm:text-[38px]">
            {t.title}
          </h2>
          <p className="mt-3 text-[15px] leading-relaxed text-[var(--text-secondary)]">
            {t.subtitle}
          </p>
        </div>

        {/* Module selector tabs */}
        <div className="mt-8 flex flex-wrap gap-2">
          {t.items.map((item, idx) => {
            const selected = idx === activeIndex
            return (
              <button
                key={item.id}
                type="button"
                onClick={() => setActiveIndex(idx)}
                className={`rounded-xl px-3.5 py-2 text-[13px] font-bold transition-all ${
                  selected
                    ? 'btn-brand'
                    : 'border border-[var(--border-subtle)] bg-[var(--bg-card)] text-[var(--text-secondary)] hover:border-[var(--border-hover)] hover:text-[var(--text-primary)]'
                }`}
              >
                {item.tab}
              </button>
            )
          })}
        </div>

        {/* 3D Perspective Bezel Showcase Frame */}
        <div className="mt-6 grid items-center gap-6 lg:grid-cols-12">
          <div
            ref={containerRef}
            className="min-w-0 lg:col-span-8"
            style={{ perspective: '1600px' }}
            onPointerMove={handlePointerMove}
            onPointerLeave={handlePointerLeave}
          >
            <div
              ref={frameRef}
              className="relative overflow-hidden rounded-2xl border border-[var(--border-hover)] bg-[#0b101b] p-2 shadow-2xl transition-transform duration-200 ease-out will-change-transform"
              style={{
                transformStyle: 'preserve-3d',
              }}
            >
              {/* Metallic top reflection bar */}
              <div className="pointer-events-none absolute inset-x-0 top-0 h-px bg-gradient-to-r from-transparent via-sky-400/70 to-transparent" />
              <div className="relative overflow-hidden rounded-xl bg-[#0b101b]">
                <img
                  src={active.src}
                  alt={active.title}
                  loading="lazy"
                  decoding="async"
                  className="block aspect-[16/10] w-full object-cover"
                />
              </div>
            </div>
          </div>

          {/* Right editorial spec panel */}
          <div className="deck-card flex min-w-0 flex-col justify-between rounded-2xl p-6 lg:col-span-4 lg:min-h-[380px]">
            <div>
              <span className="font-mono-tech inline-flex items-center gap-1.5 rounded-full border border-[var(--border-hover)] bg-sky-500/10 px-3 py-1 text-[11px] font-bold text-[var(--accent-cyan)]">
                <Sparkles className="h-3 w-3" />
                {active.badge}
              </span>
              <h3 className="mt-4 text-[22px] leading-snug font-extrabold text-[var(--text-primary)]">
                {active.title}
              </h3>
              <p className="mt-3 text-[14px] leading-relaxed text-[var(--text-secondary)]">
                {active.desc}
              </p>
            </div>

            <div className="mt-6 space-y-3 border-t border-[var(--border-subtle)] pt-5">
              <div className="flex items-center justify-between text-[12px] text-[var(--text-secondary)]">
                <span>{t.nativeResLabel}</span>
                <span className="font-mono-tech font-bold text-[var(--text-primary)]">2560 × 1600 (2x)</span>
              </div>
              <div className="flex items-center justify-between text-[12px] text-[var(--text-secondary)]">
                <span>{t.pipelineLabel}</span>
                <span className="font-mono-tech font-bold text-[var(--accent-emerald)]">MyGo Native GPU</span>
              </div>

              {VALID_3D_SCREENS.has(active.id) && (
                <button
                  type="button"
                  onClick={() => onOpenIn3DDisplay(active.id as DisplayScreenId)}
                  className="mt-2 inline-flex h-10 w-full items-center justify-center gap-2 rounded-xl border border-[var(--border-hover)] bg-[var(--bg-pill)] px-4 text-[13px] font-bold text-[var(--accent-cyan)] transition-colors hover:border-[var(--border-active)]"
                >
                  <span>{t.inspectOn3d}</span>
                  <ArrowUpRight className="h-4 w-4" />
                </button>
              )}
            </div>
          </div>
        </div>
      </div>
    </section>
  )
}
