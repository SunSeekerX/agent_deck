import {
  ArrowRight,
  CheckCircle2,
  FileCode2,
  Globe2,
  HardDrive,
  Network,
  ShieldCheck,
  Terminal,
} from 'lucide-react'
import { useState } from 'react'
import { OFFICIAL_PROTOCOLS, SUPPORTED_LANGUAGES } from '../data/architecture_data'
import type { AppLocaleCode, SiteCopyShape } from '../data/locales_16'
import { getLocaleDetails } from '../data/locale_details'
import { getSectionUiExtras } from '../data/locale_ui_extras'

interface FeatureBentoProps {
  localeCode: AppLocaleCode
  copy: SiteCopyShape
}

export function FeatureBento({ localeCode, copy }: FeatureBentoProps) {
  const b = getSectionUiExtras(localeCode).bento
  const details = getLocaleDetails(localeCode)
  const t = copy.bento
  const [srcProto, setSrcProto] = useState(0)
  const [dstProto, setDstProto] = useState(1)
  const [patchView, setPatchView] = useState<'diff' | 'raw'>('diff')

  const isFastPath = srcProto === dstProto
  const sourceItem = OFFICIAL_PROTOCOLS[srcProto]
  const targetItem = OFFICIAL_PROTOCOLS[dstProto]

  return (
    <section id="features" className="relative py-20 sm:py-24">
      <div className="mx-auto max-w-[1760px] px-5 sm:px-8 xl:px-12">
        <div className="max-w-3xl">
          <div className="font-mono-tech text-[12px] font-bold tracking-widest text-[var(--accent-cyan)] uppercase">
            {t.eyebrow}
          </div>
          <h2 className="mt-3 text-[28px] leading-tight font-extrabold tracking-tight text-[var(--text-primary)] sm:text-[38px]">
            {t.title}
          </h2>
          <p className="mt-3 text-[15px] leading-relaxed text-[var(--text-secondary)]">
            {t.subtitle}
          </p>
        </div>

        {/* Asymmetric 12-col High-Craft Bento Grid */}
        <div className="mt-10 grid gap-5 lg:grid-cols-12">
          {/* Card 1: Interactive 6-Protocol Star Gateway Simulator (7 cols) */}
          <div className="deck-card min-w-0 rounded-3xl p-6 lg:col-span-7">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="inline-flex items-center gap-2 text-[13px] font-bold text-[var(--accent-cyan)]">
                <Network className="h-4 w-4" />
                {b.gatewayTag}
              </span>
              <span
                className={`font-mono-tech rounded-full px-2.5 py-0.5 text-[11px] font-bold ${
                  isFastPath
                    ? 'bg-emerald-500/15 text-emerald-400'
                    : 'bg-sky-500/15 text-[var(--accent-cyan)]'
                }`}
              >
                {isFastPath ? b.fastPathBadge : b.canonicalBadge}
              </span>
            </div>

            <h3 className="mt-3 text-[20px] font-extrabold text-[var(--text-primary)]">
              {b.gatewayTitle}
            </h3>
            <p className="mt-2 text-[13.5px] leading-relaxed text-[var(--text-secondary)]">
              {b.gatewayDesc}
            </p>

            {/* Interactive protocol matrix selector */}
            <div className="mt-4 grid gap-3 rounded-2xl border border-[var(--border-subtle)] bg-[var(--bg-void)]/65 p-4 sm:grid-cols-11 sm:items-center">
              <div className="space-y-1.5 sm:col-span-5">
                <div className="font-mono-tech text-[11px] font-bold text-[var(--text-muted)] uppercase">
                  {b.inboundLabel}
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {OFFICIAL_PROTOCOLS.map((p, idx) => (
                    <button
                      key={p.id}
                      type="button"
                      onClick={() => setSrcProto(idx)}
                      className={`rounded-lg px-2 py-1 text-[11px] font-bold transition-colors ${
                        srcProto === idx
                          ? 'bg-blue-600 text-white'
                          : 'bg-[var(--bg-pill)] text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                      }`}
                    >
                      {p.vendor}
                    </button>
                  ))}
                </div>
              </div>

              <div className="flex items-center justify-center sm:col-span-1">
                <div className="flex h-9 w-9 items-center justify-center rounded-full border border-[var(--border-active)] bg-sky-500/15 text-[var(--accent-cyan)]">
                  <ArrowRight className="h-4 w-4" />
                </div>
              </div>

              <div className="space-y-1.5 sm:col-span-5">
                <div className="font-mono-tech text-[11px] font-bold text-[var(--text-muted)] uppercase">
                  {b.targetLabel}
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {OFFICIAL_PROTOCOLS.map((p, idx) => (
                    <button
                      key={p.id}
                      type="button"
                      onClick={() => setDstProto(idx)}
                      className={`rounded-lg px-2 py-1 text-[11px] font-bold transition-colors ${
                        dstProto === idx
                          ? 'bg-sky-500 text-white'
                          : 'bg-[var(--bg-pill)] text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                      }`}
                    >
                      {p.vendor}
                    </button>
                  ))}
                </div>
              </div>
            </div>

            <div className="mt-3 flex flex-wrap items-center justify-between gap-2 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-pill)]/50 px-3.5 py-2.5 text-[12px]">
              <div className="font-mono-tech text-[var(--text-primary)]">
                <span style={{ color: sourceItem.accentHex }}>{sourceItem.name}</span>
                <span className="mx-2 text-[var(--text-muted)]">→</span>
                <span className="text-[var(--accent-cyan)]">
                  {isFastPath ? 'Fast-Path' : 'Canonical IR'}
                </span>
                <span className="mx-2 text-[var(--text-muted)]">→</span>
                <span style={{ color: targetItem.accentHex }}>{targetItem.name}</span>
              </div>
              <div className="text-[11.5px] text-[var(--text-secondary)]">
                {details.protocols[targetItem.id]}
              </div>
            </div>
          </div>

          {/* Card 2: Comment-Preserving Atomic Config Patch Lab (5 cols) */}
          <div className="deck-card min-w-0 rounded-3xl p-6 lg:col-span-5">
            <div className="flex items-center justify-between gap-2">
              <span className="inline-flex items-center gap-2 text-[13px] font-bold text-[var(--accent-cyan)]">
                <FileCode2 className="h-4 w-4" />
                {b.patchTag}
              </span>
              <div className="flex gap-1">
                <button
                  type="button"
                  onClick={() => setPatchView('diff')}
                  className={`rounded-lg px-2 py-0.5 text-[11px] font-bold ${
                    patchView === 'diff'
                      ? 'bg-sky-500/20 text-[var(--accent-cyan)]'
                      : 'text-[var(--text-secondary)]'
                  }`}
                >
                  {b.diffBtn}
                </button>
                <button
                  type="button"
                  onClick={() => setPatchView('raw')}
                  className={`rounded-lg px-2 py-0.5 text-[11px] font-bold ${
                    patchView === 'raw'
                      ? 'bg-sky-500/20 text-[var(--accent-cyan)]'
                      : 'text-[var(--text-secondary)]'
                  }`}
                >
                  {b.rawBtn}
                </button>
              </div>
            </div>

            <h3 className="mt-3 text-[20px] font-extrabold text-[var(--text-primary)]">
              {b.patchTitle}
            </h3>

            <pre dir="ltr" className="font-mono-tech mt-3 overflow-x-auto rounded-2xl border border-[var(--border-subtle)] bg-[#070b13] p-3.5 text-[11.5px] leading-relaxed text-slate-200">
              {patchView === 'diff' ? (
                <code>
                  <span className="text-slate-500">{`${b.patchComment}\n`}</span>
                  <span className="text-rose-400">{'- "ANTHROPIC_BASE_URL": "https://api.anthropic.com"\n'}</span>
                  <span className="text-emerald-400">
                    {'+ "ANTHROPIC_BASE_URL": "http://127.0.0.1:18787/proxy/claude"\n'}
                  </span>
                  <span className="text-slate-300">{'  "permissions": { "defaultMode": "acceptEdits" }\n'}</span>
                  <span className="text-sky-400">{b.patchSnapshotOk}</span>
                </code>
              ) : (
                <code>
                  <span className="text-slate-500">{'// opencode.jsonc — comment-preserving AST patch\n'}</span>
                  {'{\n  "provider": "anthropic",\n  "model": "claude-sonnet-4-5",\n  "mcp": { "agentdeck": { "enabled": true } }\n}'}
                </code>
              )}
            </pre>

            <div className="mt-3 flex flex-wrap gap-2 text-[11.5px] font-semibold text-[var(--text-secondary)]">
              <span className="inline-flex items-center gap-1 rounded-lg bg-[var(--bg-pill)] px-2.5 py-1">
                <CheckCircle2 className="h-3.5 w-3.5 text-emerald-400" />
                JSONC / TOML / YAML / .env
              </span>
              <span className="inline-flex items-center gap-1 rounded-lg bg-[var(--bg-pill)] px-2.5 py-1">
                <ShieldCheck className="h-3.5 w-3.5 text-sky-400" />
                {b.neverKillsCli}
              </span>
            </div>
          </div>

          {/* Card 3: Terminal Commander & Infinite Canvas (4 cols) */}
          <div className="deck-card min-w-0 rounded-3xl p-6 lg:col-span-4">
            <span className="inline-flex items-center gap-2 text-[13px] font-bold text-[var(--accent-cyan)]">
              <Terminal className="h-4 w-4" />
              {b.terminalTag}
            </span>
            <h3 className="mt-3 text-[19px] font-extrabold text-[var(--text-primary)]">
              {b.terminalTitle}
            </h3>
            <p className="mt-2 text-[13.5px] leading-relaxed text-[var(--text-secondary)]">
              {b.terminalDesc}
            </p>
            <div className="mt-4 flex flex-wrap gap-1.5 text-[11px] font-bold">
              {b.terminalChips.map((chip) => (
                <span
                  key={chip}
                  className="rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-pill)] px-2.5 py-1 text-[var(--text-primary)]"
                >
                  {chip}
                </span>
              ))}
            </div>
          </div>

          {/* Card 4: Ultra-Fast NTFS $MFT + WSL Disk Lens Benchmarks (4 cols) */}
          <div className="deck-card min-w-0 rounded-3xl p-6 lg:col-span-4">
            <span className="inline-flex items-center gap-2 text-[13px] font-bold text-[var(--accent-emerald)]">
              <HardDrive className="h-4 w-4" />
              {b.diskTag}
            </span>
            <h3 className="mt-3 text-[19px] font-extrabold text-[var(--text-primary)]">
              {b.diskTitle}
            </h3>

            <div className="mt-4 space-y-2.5">
              {[
                { label: b.diskRows[0], time: '2.35s', pct: '92%', color: 'from-blue-500 to-cyan-400' },
                { label: b.diskRows[1], time: '1.07s', pct: '58%', color: 'from-sky-500 to-teal-400' },
                { label: b.diskRows[2], time: '0.24s', pct: '24%', color: 'from-emerald-500 to-green-400' },
              ].map((row) => (
                <div key={row.label}>
                  <div className="flex justify-between text-[11.5px] font-semibold">
                    <span className="text-[var(--text-secondary)]">{row.label}</span>
                    <span className="font-mono-tech font-bold text-[var(--accent-cyan)]">{row.time}</span>
                  </div>
                  <div className="mt-1 h-2 overflow-hidden rounded-full bg-[var(--bg-pill)]">
                    <div
                      className={`h-full rounded-full bg-gradient-to-r ${row.color}`}
                      style={{ width: row.pct }}
                    />
                  </div>
                </div>
              ))}
            </div>
          </div>

          {/* Card 5: 16-Lang Native Hot-Switch + SSH/SFTP & Win Ops (4 cols) */}
          <div className="deck-card min-w-0 rounded-3xl p-6 lg:col-span-4">
            <span className="inline-flex items-center gap-2 text-[13px] font-bold text-[var(--accent-amber)]">
              <Globe2 className="h-4 w-4" />
              {b.opsTag}
            </span>
            <h3 className="mt-3 text-[19px] font-extrabold text-[var(--text-primary)]">
              {b.opsTitle}
            </h3>
            <p className="mt-2 text-[13px] leading-relaxed text-[var(--text-secondary)]">
              {b.opsDesc}
            </p>
            <div className="mt-3 flex flex-wrap gap-1">
              {SUPPORTED_LANGUAGES.slice(0, 12).map((lang) => (
                <span
                  key={lang.code}
                  className="rounded-md bg-[var(--bg-pill)] px-2 py-0.5 text-[10.5px] font-semibold text-[var(--text-secondary)]"
                >
                  {lang.native}
                </span>
              ))}
              <span className="rounded-md bg-sky-500/15 px-2 py-0.5 text-[10.5px] font-bold text-[var(--accent-cyan)]">
                العربية (RTL) +3
              </span>
            </div>
          </div>
        </div>
      </div>
    </section>
  )
}
