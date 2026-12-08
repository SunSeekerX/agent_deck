import {
  AlertTriangle,
  Check,
  Copy,
  Download,
  ExternalLink,
  FolderArchive,
  Loader2,
  Package,
  RefreshCw,
  Server,
  Terminal,
} from 'lucide-react'
import { useState } from 'react'
import {
  applyVersionText,
  buildDownloadHref,
  CLI_QUICK_COMMANDS,
  extractFileName,
  formatFileSizeMB,
  GITHUB_RELEASES_URL,
  GITHUB_REPO_URL,
  type ReleaseFeedState,
} from '../data/release_info'
import { GitHubMark } from './github_mark'
import type { AppLocaleCode, SiteCopyShape } from '../data/locales_16'
import { getLocaleDetails } from '../data/locale_details'
import { getSectionUiExtras } from '../data/locale_ui_extras'

interface DownloadSectionProps {
  localeCode: AppLocaleCode
  copy: SiteCopyShape
  releaseState: ReleaseFeedState
  onRetryManifest: () => void
}

export function DownloadSection({ localeCode, copy, releaseState, onRetryManifest }: DownloadSectionProps) {
  const extras = getSectionUiExtras(localeCode)
  const details = getLocaleDetails(localeCode)
  const t = copy
  const [copiedKey, setCopiedKey] = useState<string | null>(null)

  const copyText = async (key: string, text: string) => {
    try {
      await navigator.clipboard.writeText(text)
    } catch {
      const ta = document.createElement('textarea')
      ta.value = text
      document.body.appendChild(ta)
      ta.select()
      document.execCommand('copy')
      document.body.removeChild(ta)
    }
    setCopiedKey(key)
    window.setTimeout(() => {
      setCopiedKey((prev) => (prev === key ? null : prev))
    }, 1800)
  }

  const readyManifest = releaseState.status === 'ready' ? releaseState.manifest : null
  const displayVersion = readyManifest?.version ?? null
  const portableFileName = readyManifest ? extractFileName(readyManifest.portableUrl) : ''
  const installerFileName = readyManifest ? extractFileName(readyManifest.installerUrl) : ''
  const portableSizeLabel = readyManifest ? formatFileSizeMB(readyManifest.portableSizeBytes) : ''
  const installerSizeLabel = readyManifest ? formatFileSizeMB(readyManifest.installerSizeBytes) : ''

  return (
    <section id="download" className="relative py-20 sm:py-28">
      <div className="mx-auto max-w-[1760px] px-5 sm:px-8 xl:px-12">
        <div className="max-w-3xl">
          <div className="font-mono-tech inline-flex items-center gap-2 text-[12px] font-bold tracking-widest text-[var(--accent-cyan)] uppercase">
            <Download className="h-3.5 w-3.5" />
            <span>{applyVersionText(t.download.eyebrow, displayVersion)}</span>
          </div>
          <h2 className="mt-3 text-[28px] leading-tight font-extrabold tracking-tight text-[var(--text-primary)] sm:text-[38px]">
            {applyVersionText(t.download.title, displayVersion)}
          </h2>
          <p className="mt-3 text-[15px] leading-relaxed text-[var(--text-secondary)]">
            {t.download.subtitle}
          </p>
        </div>

        {/* Loading State */}
        {releaseState.status === 'loading' && (
          <div className="deck-card mt-10 flex items-center gap-3 rounded-3xl p-8 text-[14px] font-semibold text-[var(--text-secondary)]">
            <Loader2 className="h-5 w-5 animate-spin text-[var(--accent-cyan)]" />
            <span>{extras.loadingManifest}</span>
          </div>
        )}

        {/* Error / Invalid Manifest State (never falls back to stale/deleted v1 links or mismatched checksums) */}
        {releaseState.status === 'error' && (
          <div className="deck-card mt-10 rounded-3xl border border-amber-500/35 p-6 sm:p-8">
            <div className="flex flex-col gap-5 sm:flex-row sm:items-center sm:justify-between">
              <div className="flex items-start gap-3.5">
                <span className="inline-flex h-11 w-11 shrink-0 items-center justify-center rounded-2xl bg-amber-500/15 text-amber-400">
                  <AlertTriangle className="h-5 w-5" />
                </span>
                <div>
                  <h3 className="text-[18px] font-extrabold text-[var(--text-primary)]">
                    {extras.manifestErrorTitle}
                  </h3>
                  <p className="mt-1.5 text-[13.5px] leading-relaxed text-[var(--text-secondary)]">
                    {releaseState.reason === 'invalid_manifest'
                      ? extras.invalidManifestDesc
                      : extras.networkErrorDesc}
                  </p>
                </div>
              </div>

              <div className="flex shrink-0 flex-wrap items-center gap-2.5">
                <button
                  type="button"
                  onClick={onRetryManifest}
                  className="btn-brand inline-flex h-11 items-center gap-2 rounded-xl px-4 text-[13.5px] font-bold"
                >
                  <RefreshCw className="h-4 w-4" />
                  <span>{extras.retryLabel}</span>
                </button>
                <a
                  href={GITHUB_RELEASES_URL}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex h-11 items-center gap-2 rounded-xl border border-[var(--border-hover)] bg-[var(--bg-elevated)] px-4 text-[13.5px] font-bold text-[var(--text-primary)] transition-colors hover:border-[var(--accent-cyan)] hover:text-[var(--accent-cyan)]"
                >
                  <ExternalLink className="h-4 w-4" />
                  <span>{extras.openGithubReleases}</span>
                </a>
              </div>
            </div>
          </div>
        )}

        {/* Dual Distribution Cards (only shown when verified manifest is ready) */}
        {readyManifest && (
          <div className="mt-10 grid gap-6 lg:grid-cols-2">
            {/* Card A: Portable ZIP */}
            <div className="deck-card relative flex min-w-0 flex-col justify-between overflow-hidden rounded-3xl p-6 sm:p-8">
              <div className="absolute inset-x-0 top-0 h-1 bg-gradient-to-r from-blue-600 via-sky-400 to-cyan-300" />
              <div>
                <div className="flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-2 rounded-xl bg-sky-500/15 px-3 py-1.5 text-[12px] font-bold text-[var(--accent-cyan)]">
                    <FolderArchive className="h-4 w-4" />
                    Windows x64 · {details.distribution.portable}
                  </span>
                  <span className="font-mono-tech text-[13px] font-bold text-[var(--text-secondary)]">
                    v{readyManifest.version}
                    {portableSizeLabel ? ` · ${portableSizeLabel}` : ''}
                  </span>
                </div>

                <h3 className="mt-5 text-[22px] font-extrabold text-[var(--text-primary)]">
                  {t.download.portableTitle}
                </h3>
                <p className="mt-2.5 text-[14px] leading-relaxed text-[var(--text-secondary)]">
                  {t.download.portableDesc}
                </p>

                {/* SHA256 */}
                <div className="mt-5 rounded-2xl border border-[var(--border-subtle)] bg-[var(--bg-void)]/65 p-3.5">
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-mono-tech text-[11px] font-bold text-[var(--text-muted)] uppercase">
                      {t.download.shaLabel} · {portableFileName}
                    </span>
                    <button
                      type="button"
                      onClick={() => copyText('sha_portable', readyManifest.portableSha256)}
                      className="inline-flex items-center gap-1 rounded-lg bg-[var(--bg-pill)] px-2.5 py-1 text-[11px] font-bold text-[var(--text-primary)] hover:text-[var(--accent-cyan)]"
                    >
                      {copiedKey === 'sha_portable' ? (
                        <Check className="h-3.5 w-3.5 text-emerald-400" />
                      ) : (
                        <Copy className="h-3.5 w-3.5" />
                      )}
                      <span>{copiedKey === 'sha_portable' ? t.actions.copied : t.actions.copy}</span>
                    </button>
                  </div>
                  <div dir="ltr" className="font-mono-tech mt-2 truncate text-[11.5px] text-[var(--accent-cyan)]">
                    {readyManifest.portableSha256}
                  </div>
                </div>
              </div>

              <div className="mt-6">
                <a
                  href={buildDownloadHref(readyManifest.portableUrl)}
                  download={portableFileName}
                  className="btn-brand inline-flex h-12 w-full items-center justify-center gap-2 rounded-xl px-5 text-[14.5px] font-bold"
                >
                  <Download className="h-4 w-4" />
                  <span>
                    {t.download.portableCta} (v{readyManifest.version})
                  </span>
                </a>
              </div>
            </div>

            {/* Card B: NSIS Installer */}
            <div className="deck-card relative flex min-w-0 flex-col justify-between overflow-hidden rounded-3xl p-6 sm:p-8">
              <div className="absolute inset-x-0 top-0 h-1 bg-gradient-to-r from-emerald-500 via-teal-400 to-sky-400" />
              <div>
                <div className="flex items-center justify-between gap-2">
                  <span className="inline-flex items-center gap-2 rounded-xl bg-emerald-500/15 px-3 py-1.5 text-[12px] font-bold text-emerald-400">
                    <Package className="h-4 w-4" />
                    Windows x64 · NSIS · {details.distribution.installer}
                  </span>
                  <span className="font-mono-tech text-[13px] font-bold text-[var(--text-secondary)]">
                    v{readyManifest.version}
                    {installerSizeLabel ? ` · ${installerSizeLabel}` : ''}
                  </span>
                </div>

                <h3 className="mt-5 text-[22px] font-extrabold text-[var(--text-primary)]">
                  {t.download.installerTitle}
                </h3>
                <p className="mt-2.5 text-[14px] leading-relaxed text-[var(--text-secondary)]">
                  {t.download.installerDesc}
                </p>

                {/* SHA256 */}
                <div className="mt-5 rounded-2xl border border-[var(--border-subtle)] bg-[var(--bg-void)]/65 p-3.5">
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-mono-tech text-[11px] font-bold text-[var(--text-muted)] uppercase">
                      {t.download.shaLabel} · {installerFileName}
                    </span>
                    <button
                      type="button"
                      onClick={() => copyText('sha_installer', readyManifest.installerSha256)}
                      className="inline-flex items-center gap-1 rounded-lg bg-[var(--bg-pill)] px-2.5 py-1 text-[11px] font-bold text-[var(--text-primary)] hover:text-[var(--accent-cyan)]"
                    >
                      {copiedKey === 'sha_installer' ? (
                        <Check className="h-3.5 w-3.5 text-emerald-400" />
                      ) : (
                        <Copy className="h-3.5 w-3.5" />
                      )}
                      <span>{copiedKey === 'sha_installer' ? t.actions.copied : t.actions.copy}</span>
                    </button>
                  </div>
                  <div dir="ltr" className="font-mono-tech mt-2 truncate text-[11.5px] text-emerald-400">
                    {readyManifest.installerSha256}
                  </div>
                </div>
              </div>

              <div className="mt-6">
                <a
                  href={buildDownloadHref(readyManifest.installerUrl)}
                  download={installerFileName}
                  className="inline-flex h-12 w-full items-center justify-center gap-2 rounded-xl border border-[var(--border-hover)] bg-[var(--bg-elevated)] px-5 text-[14.5px] font-bold text-[var(--text-primary)] transition-all hover:border-emerald-400 hover:text-emerald-400"
                >
                  <Download className="h-4 w-4" />
                  <span>
                    {t.download.installerCta} (v{readyManifest.version})
                  </span>
                </a>
              </div>
            </div>
          </div>
        )}

        {/* CLI Quick Launch Strip + Jenkins/Nginx Note */}
        <div className="mt-8 grid gap-6 lg:grid-cols-12">
          <div className="deck-card min-w-0 rounded-3xl p-6 lg:col-span-8">
            <div className="flex items-center gap-2 text-[13px] font-bold text-[var(--accent-cyan)]">
              <Terminal className="h-4 w-4" />
              <span>{t.download.cliTitle}</span>
            </div>

            <div className="mt-4 space-y-2.5">
              {CLI_QUICK_COMMANDS.map((item) => (
                <div
                  key={item.id}
                  className="flex flex-col justify-between gap-2 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-void)]/60 p-3 sm:flex-row sm:items-center"
                >
                  <div className="min-w-0">
                    <code dir="ltr" className="font-mono-tech block truncate text-[12.5px] font-bold text-[var(--accent-cyan)]">
                      {item.command}
                    </code>
                    <span className="mt-0.5 block text-[12px] text-[var(--text-secondary)]">
                      {details.cli[item.id]}
                    </span>
                  </div>
                  <button
                    type="button"
                    onClick={() => copyText(item.id, item.command)}
                    className="inline-flex shrink-0 items-center gap-1.5 self-start rounded-lg bg-[var(--bg-pill)] px-3 py-1.5 text-[11.5px] font-bold text-[var(--text-primary)] hover:text-[var(--accent-cyan)] sm:self-center"
                  >
                    {copiedKey === item.id ? (
                      <Check className="h-3.5 w-3.5 text-emerald-400" />
                    ) : (
                      <Copy className="h-3.5 w-3.5" />
                    )}
                    <span>{copiedKey === item.id ? t.actions.copied : t.actions.copy}</span>
                  </button>
                </div>
              ))}
            </div>
          </div>

          <div className="deck-card flex min-w-0 flex-col justify-between rounded-3xl p-6 lg:col-span-4">
            <div>
              <span className="inline-flex items-center gap-2 rounded-xl bg-sky-500/15 px-3 py-1.5 text-[12px] font-bold text-[var(--accent-cyan)]">
                <Server className="h-4 w-4" />
                {details.distribution.deployment}
              </span>
              <h3 className="mt-4 text-[18px] font-extrabold text-[var(--text-primary)]">
                {t.download.deployHintTitle}
              </h3>
              <p className="mt-2.5 text-[13px] leading-relaxed text-[var(--text-secondary)]">
                {t.download.deployHintDesc}
              </p>
            </div>

            <div className="mt-5 space-y-3">
              <div className="rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-void)]/65 p-3 font-mono-tech text-[11.5px] leading-relaxed text-[var(--text-secondary)]">
                <div className="text-[var(--accent-cyan)]"># Static Website + Auto-Feed</div>
                <div>website/dist/ → agentdeck.itssx.com</div>
                <div>dist/*        → ossacc.itssx.com/releases/agent_deck/</div>
              </div>

              <div className="flex flex-wrap gap-2">
                <a
                  href={GITHUB_REPO_URL}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex h-10 flex-1 items-center justify-center gap-2 rounded-xl border border-[var(--border-hover)] bg-[var(--bg-pill)] px-3.5 text-[12.5px] font-bold text-[var(--text-primary)] transition-colors hover:border-[var(--accent-cyan)] hover:text-[var(--accent-cyan)]"
                >
                  <GitHubMark className="h-4 w-4 shrink-0" />
                  <span dir="ltr">GitHub</span>
                  <ExternalLink className="h-3.5 w-3.5 shrink-0 opacity-75" />
                </a>
                <a
                  href={GITHUB_RELEASES_URL}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex h-10 flex-1 items-center justify-center gap-1.5 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-void)]/55 px-3.5 text-[12.5px] font-semibold text-[var(--text-secondary)] transition-colors hover:border-[var(--border-hover)] hover:text-[var(--text-primary)]"
                >
                  <span>Releases</span>
                  <ExternalLink className="h-3.5 w-3.5 shrink-0 opacity-75" />
                </a>
              </div>
            </div>
          </div>
        </div>
      </div>
    </section>
  )
}
