import { SUPPORTED_LANGUAGES } from '../data/architecture_data'
import type { SiteCopyShape } from '../data/locales_16'

interface SiteFooterProps {
  copy: SiteCopyShape
  version: string | null
}

export function SiteFooter({ copy, version }: SiteFooterProps) {
  const t = copy.footer

  return (
    <footer className="border-t border-[var(--border-subtle)] bg-[var(--bg-surface)]/80 py-12">
      <div className="mx-auto max-w-[1760px] px-5 sm:px-8 xl:px-12">
        <div className="flex flex-col justify-between gap-6 md:flex-row md:items-center">
          <div className="flex items-center gap-3">
            <img src="./brand_nexus.svg" alt="AgentDeck" width={36} height={36} className="h-9 w-9 rounded-xl" />
            <div>
              <div className="flex items-center gap-2">
                <span className="text-[16px] font-extrabold tracking-tight text-[var(--text-primary)]">
                  AgentDeck
                </span>
                {version && (
                  <span className="font-mono-tech rounded-md bg-[var(--bg-pill)] px-2 py-0.5 text-[11px] font-bold text-[var(--accent-cyan)]">
                    v{version}
                  </span>
                )}
              </div>
              <p className="mt-0.5 text-[12.5px] text-[var(--text-secondary)]">{t.tagline}</p>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2 text-[11.5px] font-semibold text-[var(--text-secondary)]">
            {['Go 1.27', 'MyGo Native GPU', 'Turso MVCC', 'DuckDB 2.0', 'Zvec Proxima', 'Three.js WebGL2'].map(
              (tag) => (
                <span
                  key={tag}
                  className="font-mono-tech rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-pill)] px-2.5 py-1"
                >
                  {tag}
                </span>
              )
            )}
          </div>
        </div>

        <div className="mt-6 flex flex-wrap items-center justify-between gap-4 border-t border-[var(--border-subtle)] pt-6 text-[12px] text-[var(--text-muted)]">
          <div>{t.builtWith}</div>
          <div className="flex flex-wrap gap-1.5">
            {SUPPORTED_LANGUAGES.slice(0, 8).map((l) => (
              <span key={l.code}>{l.native}</span>
            ))}
            <span>+{SUPPORTED_LANGUAGES.length - 8}</span>
          </div>
        </div>
      </div>
    </footer>
  )
}
