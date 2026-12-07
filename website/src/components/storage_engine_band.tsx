import { Database, Layers } from 'lucide-react'
import { STORAGE_LAYERS } from '../data/architecture_data'
import type { AppLocaleCode, SiteCopyShape } from '../data/locales_16'
import { getLocaleDetails } from '../data/locale_details'

interface StorageEngineBandProps {
  localeCode: AppLocaleCode
  copy: SiteCopyShape
  onInspectWaferIn3D: (waferIndex: number) => void
}

export function StorageEngineBand({ localeCode, copy, onInspectWaferIn3D }: StorageEngineBandProps) {
  const t = copy
  const details = getLocaleDetails(localeCode)

  return (
    <section id="storage" className="relative py-20 sm:py-24">
      <div className="mx-auto max-w-[1760px] px-5 sm:px-8 xl:px-12">
        <div className="max-w-3xl">
          <div className="font-mono-tech inline-flex items-center gap-2 text-[12px] font-bold tracking-widest text-[var(--accent-cyan)] uppercase">
            <Database className="h-3.5 w-3.5" />
            <span>{t.storage.eyebrow}</span>
          </div>
          <h2 className="mt-3 text-[28px] leading-tight font-extrabold tracking-tight text-[var(--text-primary)] sm:text-[38px]">
            {t.storage.title}
          </h2>
          <p className="mt-3 text-[15px] leading-relaxed text-[var(--text-secondary)]">
            {t.storage.subtitle}
          </p>
        </div>

        <div className="mt-10 grid gap-4 md:grid-cols-2 lg:grid-cols-5">
          {STORAGE_LAYERS.map((layer) => (
            <div
              key={layer.id}
              className="deck-card group relative flex flex-col justify-between overflow-hidden rounded-2xl p-5"
            >
              {/* Top color accent line */}
              <div
                className="absolute inset-x-0 top-0 h-1"
                style={{ backgroundColor: layer.accentHex }}
              />

              <div>
                <div className="flex items-center justify-between gap-2">
                  <span
                    className="font-mono-tech rounded-md px-2 py-0.5 text-[11px] font-bold"
                    style={{
                      backgroundColor: `${layer.accentHex}20`,
                      color: layer.accentHex,
                    }}
                  >
                    {layer.tierCode}
                  </span>
                  <span className="text-[11px] font-semibold text-[var(--text-muted)]">
                    {details.storage[layer.id].analogy}
                  </span>
                </div>

                <h3 className="mt-3.5 text-[17px] font-extrabold text-[var(--text-primary)]">
                  {layer.engineName}
                </h3>
                <div dir="ltr" className="font-mono-tech mt-1 text-[11px] font-semibold text-[var(--text-muted)]">
                  {layer.pathLabel}
                </div>

                <p className="mt-3 text-[13px] leading-relaxed text-[var(--text-secondary)]">
                  {details.storage[layer.id].desc}
                </p>
              </div>

              <div className="mt-5 space-y-3 border-t border-[var(--border-subtle)] pt-3.5">
                <div
                  className="font-mono-tech text-[11.5px] font-bold"
                  style={{ color: layer.accentHex }}
                >
                  {details.storage[layer.id].metric}
                </div>

                <button
                  type="button"
                  onClick={() => onInspectWaferIn3D(layer.waferIndex)}
                  className="inline-flex w-full items-center justify-center gap-1.5 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-pill)] px-3 py-2 text-[12px] font-bold text-[var(--text-primary)] transition-all hover:border-[var(--border-active)] hover:text-[var(--accent-cyan)]"
                >
                  <Layers className="h-3.5 w-3.5" />
                  <span>{t.actions.inspectIn3d}</span>
                </button>
              </div>
            </div>
          ))}
        </div>
      </div>
    </section>
  )
}
