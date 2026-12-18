import { Cpu, Search } from 'lucide-react'
import { useMemo, useState } from 'react'
import { SUPPORTED_AGENTS, type AgentCategory, type AgentTier } from '../data/agents_catalog'
import type { AppLocaleCode, SiteCopyShape } from '../data/locales_16'
import { getLocaleDetails } from '../data/locale_details'
import { getSectionUiExtras } from '../data/locale_ui_extras'

interface EcosystemWallProps {
  localeCode: AppLocaleCode
  copy: SiteCopyShape
}

const CATEGORIES: Array<'ALL' | AgentCategory> = ['ALL', 'CLI', 'IDE', 'Desktop', 'Extension', 'Agent']

const MONO_DARK_SVGS = new Set([
  './brands/openai.svg',
  './brands/grok.svg',
  './brands/copilot.svg',
  './brands/cline.svg',
  './brands/roo.svg',
  './brands/goose.svg',
  './brands/cody.svg',
])

const LIGHT_TILE_SVGS = new Set([
  './brands/aws.svg',
  './brands/kimi.svg',
  './brands/kilocode.svg',
])

export function EcosystemWall({ localeCode, copy }: EcosystemWallProps) {
  const extras = getSectionUiExtras(localeCode)
  const details = getLocaleDetails(localeCode)
  const t = copy.ecosystem
  const [tierFilter, setTierFilter] = useState<'all' | AgentTier>('all')
  const [categoryFilter, setCategoryFilter] = useState<'ALL' | AgentCategory>('ALL')
  const [query, setQuery] = useState('')

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase()
    return SUPPORTED_AGENTS.filter((agent) => {
      if (tierFilter !== 'all' && agent.tier !== tierFilter) return false
      if (categoryFilter !== 'ALL' && agent.category !== categoryFilter) return false
      if (q) {
        const hay = `${agent.name} ${agent.id} ${agent.configFormat} ${agent.protocol} ${agent.summaryZh} ${agent.summaryEn} ${details.agents[agent.id]} ${details.categories[agent.category]}`.toLowerCase()
        if (!hay.includes(q)) return false
      }
      return true
    })
  }, [tierFilter, categoryFilter, query, details])

  return (
    <section id="ecosystem" className="relative py-20 sm:py-24">
      <div className="mx-auto max-w-[1760px] px-5 sm:px-8 xl:px-12">
        <div className="flex flex-col justify-between gap-6 lg:flex-row lg:items-end">
          <div className="max-w-3xl">
            <div className="font-mono-tech inline-flex items-center gap-2 text-[12px] font-bold tracking-widest text-[var(--accent-cyan)] uppercase">
              <Cpu className="h-3.5 w-3.5" />
              <span>{t.eyebrow}</span>
            </div>
            <h2 className="mt-3 text-[28px] leading-tight font-extrabold tracking-tight text-[var(--text-primary)] sm:text-[38px]">
              {t.title}
            </h2>
            <p className="mt-3 text-[15px] leading-relaxed text-[var(--text-secondary)]">
              {t.subtitle}
            </p>
          </div>

          {/* Search box */}
          <div className="relative w-full lg:w-72">
            <Search className="pointer-events-none absolute top-1/2 left-3.5 h-4 w-4 -translate-y-1/2 text-[var(--text-muted)]" />
            <input
              type="text"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={t.searchPlaceholder}
              className="h-10 w-full rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-card)] pr-3.5 pl-10 text-[13px] font-medium text-[var(--text-primary)] placeholder:text-[var(--text-muted)] focus:border-[var(--border-active)] focus:outline-none"
            />
          </div>
        </div>

        {/* Orthogonal Filters: Tier + Form Factor */}
        <div className="mt-6 flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap gap-1.5">
            {(
              [
                ['all', t.filterAll],
                ['core', t.filterCore],
                ['extended', t.filterExtended],
              ] as const
            ).map(([val, label]) => (
              <button
                key={val}
                type="button"
                onClick={() => setTierFilter(val)}
                className={`rounded-xl px-3.5 py-1.5 text-[12.5px] font-bold transition-all ${
                  tierFilter === val
                    ? 'btn-brand'
                    : 'border border-[var(--border-subtle)] bg-[var(--bg-card)] text-[var(--text-secondary)] hover:border-[var(--border-hover)] hover:text-[var(--text-primary)]'
                }`}
              >
                {label}
              </button>
            ))}
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            {CATEGORIES.map((cat) => (
              <button
                key={cat}
                type="button"
                onClick={() => setCategoryFilter(cat)}
                className={`rounded-lg px-2.5 py-1 text-[11.5px] font-bold transition-colors ${
                  categoryFilter === cat
                    ? 'bg-sky-500/20 text-[var(--accent-cyan)] ring-1 ring-[var(--border-active)]'
                    : 'bg-[var(--bg-pill)] text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                }`}
              >
                {cat === 'ALL' ? extras.allForms : details.categories[cat]}
              </button>
            ))}
          </div>
        </div>

        {/* 39 Agent Forms Responsive Grid (scales smoothly up to 5 columns on 2K/4K screens) */}
        <div className="mt-6 grid gap-3.5 sm:grid-cols-2 lg:grid-cols-4 2xl:grid-cols-5">
          {filtered.map((agent) => (
            <div
              key={agent.id}
              className="deck-card group flex flex-col justify-between rounded-2xl p-4"
            >
              <div>
                <div className="flex items-start justify-between gap-2.5">
                  <div className="flex items-center gap-3">
                    <div
                      className={`flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border border-[var(--border-subtle)] p-2 shadow-inner ${
                        LIGHT_TILE_SVGS.has(agent.icon) ? 'bg-slate-100' : 'bg-[#0f172a]'
                      }`}
                    >
                      <img
                        src={agent.icon}
                        alt={agent.name}
                        loading="lazy"
                        decoding="async"
                        className={`h-full w-full object-contain ${
                          MONO_DARK_SVGS.has(agent.icon) ? 'brightness-0 invert' : ''
                        }`}
                      />
                    </div>
                    <div>
                      <div className="flex items-center gap-1.5">
                        <h3 className="text-[14.5px] font-extrabold text-[var(--text-primary)]">
                          {agent.name}
                        </h3>
                      </div>
                      <div className="mt-0.5 flex items-center gap-1.5">
                        <span className="font-mono-tech rounded bg-[var(--bg-pill)] px-1.5 py-0.5 text-[10px] font-bold text-[var(--text-secondary)]">
                          {details.categories[agent.category]}
                        </span>
                        {agent.tier === 'core' && (
                          <span className="rounded bg-sky-500/15 px-1.5 py-0.5 text-[10px] font-bold text-[var(--accent-cyan)]">
                            {extras.tierCore}
                          </span>
                        )}
                      </div>
                    </div>
                  </div>
                </div>

                <p className="mt-3 text-[12px] leading-relaxed text-[var(--text-secondary)]">
                  {details.agents[agent.id]}
                </p>
              </div>

              <div className="mt-3.5 flex items-center justify-between gap-2 border-t border-[var(--border-subtle)] pt-2.5">
                <span dir="ltr" className="font-mono-tech truncate text-[10.5px] text-[var(--text-muted)]">
                  {agent.configFormat}
                </span>
                <div className="flex shrink-0 items-center gap-1.5">
                  {agent.winSupport && (
                    <span
                      title="Windows 10/11"
                      className="inline-flex items-center gap-1 rounded-md bg-[var(--bg-pill)] px-1.5 py-0.5 text-[10px] font-semibold text-[var(--text-secondary)]"
                    >
                      <img src="./os/windows11.svg" alt="Win" className="h-3 w-3" />
                      Win
                    </span>
                  )}
                  {agent.wslSupport && (
                    <span
                      title="WSL Linux"
                      className="inline-flex items-center gap-1 rounded-md bg-[var(--bg-pill)] px-1.5 py-0.5 text-[10px] font-semibold text-[var(--text-secondary)]"
                    >
                      <img src="./os/ubuntu.svg" alt="WSL" className="h-3 w-3" />
                      WSL
                    </span>
                  )}
                </div>
              </div>
            </div>
          ))}
        </div>

        {filtered.length === 0 && (
          <div className="mt-8 rounded-2xl border border-[var(--border-subtle)] bg-[var(--bg-card)] py-10 text-center text-[14px] text-[var(--text-secondary)]">
            {details.noAgentMatches}
          </div>
        )}
      </div>
    </section>
  )
}
