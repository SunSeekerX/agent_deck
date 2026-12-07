import { Box, Check, Shield } from 'lucide-react'
import { useState } from 'react'
import { CONCENTRIC_LAYERS } from '../data/architecture_data'
import type { AppLocaleCode, SiteCopyShape } from '../data/locales_16'
import { getLocaleDetails } from '../data/locale_details'
import { getSectionUiExtras } from '../data/locale_ui_extras'

interface ArchitectureRingsProps {
  localeCode: AppLocaleCode
  copy: SiteCopyShape
}

export function ArchitectureRings({ localeCode, copy }: ArchitectureRingsProps) {
  const extras = getSectionUiExtras(localeCode)
  const details = getLocaleDetails(localeCode)
  const t = copy.architecture
  const [selectedIdx, setSelectedIdx] = useState(3) // Default highlight L3 20 modules
  const active = CONCENTRIC_LAYERS[selectedIdx]

  return (
    <section id="architecture" className="relative py-20 sm:py-24">
      <div className="mx-auto max-w-[1760px] px-5 sm:px-8 xl:px-12">
        <div className="max-w-3xl">
          <div className="font-mono-tech inline-flex items-center gap-2 text-[12px] font-bold tracking-widest text-[var(--accent-cyan)] uppercase">
            <Shield className="h-3.5 w-3.5" />
            <span>{t.eyebrow}</span>
          </div>
          <h2 className="mt-3 text-[28px] leading-tight font-extrabold tracking-tight text-[var(--text-primary)] sm:text-[38px]">
            {t.title}
          </h2>
          <p className="mt-3 text-[15px] leading-relaxed text-[var(--text-secondary)]">
            {t.subtitle}
          </p>
        </div>

        <div className="mt-10 grid items-stretch gap-6 lg:grid-cols-12">
          {/* Left Interactive Layer Stack */}
          <div className="flex min-w-0 flex-col gap-2.5 lg:col-span-5">
            {CONCENTRIC_LAYERS.map((layer, idx) => {
              const isSelected = idx === selectedIdx
              return (
                <button
                  key={layer.code}
                  type="button"
                  onClick={() => setSelectedIdx(idx)}
                  className={`flex items-center justify-between rounded-2xl border p-4 text-left transition-all ${
                    isSelected
                      ? 'border-[var(--border-active)] bg-[var(--bg-elevated)] shadow-lg'
                      : 'border-[var(--border-subtle)] bg-[var(--bg-card)] hover:border-[var(--border-hover)]'
                  }`}
                >
                  <div className="flex items-center gap-3.5">
                    <span
                      className="font-mono-tech flex h-10 w-10 shrink-0 items-center justify-center rounded-xl text-[13px] font-extrabold"
                      style={{
                        backgroundColor: `${layer.accentHex}22`,
                        color: layer.accentHex,
                      }}
                    >
                      {layer.code}
                    </span>
                    <div>
                      <div className="text-[15px] font-extrabold text-[var(--text-primary)]">
                        {details.architecture[layer.code].name}
                      </div>
                      <div dir="ltr" className="font-mono-tech mt-0.5 text-[11.5px] text-[var(--text-muted)]">
                        {layer.path}
                      </div>
                    </div>
                  </div>
                  <span className="font-mono-tech text-[11px] font-bold text-[var(--text-secondary)]">
                    {layer.packages.length} {extras.pkgsUnit}
                  </span>
                </button>
              )
            })}
          </div>

          {/* Right Active Layer Deep Inspection Panel */}
          <div className="deck-card flex min-w-0 flex-col justify-between rounded-3xl p-6 sm:p-8 lg:col-span-7">
            <div>
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span
                  dir="ltr"
                  className="font-mono-tech rounded-lg px-3 py-1 text-[12px] font-extrabold"
                  style={{
                    backgroundColor: `${active.accentHex}20`,
                    color: active.accentHex,
                  }}
                >
                  {active.code} · {active.path}
                </span>
                <span className="inline-flex items-center gap-1.5 text-[12px] font-bold text-emerald-400">
                  <Check className="h-4 w-4" />
                  {extras.astGuardBadge}
                </span>
              </div>

              <h3 className="mt-4 text-[24px] font-extrabold text-[var(--text-primary)]">
                {details.architecture[active.code].name}
              </h3>
              <p className="mt-2 text-[14px] leading-relaxed text-[var(--text-secondary)]">
                {details.architecture[active.code].rule}
              </p>

              <div className="mt-6 grid gap-2.5 sm:grid-cols-2">
                {details.architecture[active.code].packages.map((pkg) => (
                  <div
                    key={pkg}
                    className="flex items-center gap-2.5 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-void)]/55 px-3.5 py-2.5"
                  >
                    <Box className="h-4 w-4 shrink-0" style={{ color: active.accentHex }} />
                    <span className="font-mono-tech text-[12.5px] font-semibold text-[var(--text-primary)]">
                      {pkg}
                    </span>
                  </div>
                ))}
              </div>
            </div>

            <div className="mt-6 flex flex-wrap items-center justify-between gap-3 border-t border-[var(--border-subtle)] pt-4 text-[12px] text-[var(--text-secondary)]">
              <span>{extras.dagRule}</span>
              <span className="font-mono-tech font-bold text-[var(--accent-cyan)]">
                app/arch_guard_test.go
              </span>
            </div>
          </div>
        </div>
      </div>
    </section>
  )
}
