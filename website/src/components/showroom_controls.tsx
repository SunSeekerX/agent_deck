import {
  Camera,
  Eye,
  EyeOff,
  Gauge,
  Layers,
  Monitor,
  Moon,
  Pause,
  Play,
  RotateCcw,
  Sparkles,
  Sun,
} from 'lucide-react'
import { memo } from 'react'
import type { AppLocaleCode, SiteCopyShape } from '../data/locales_16'
import { getSectionUiExtras } from '../data/locale_ui_extras'
import type { CameraPresetId, DisplayScreenId, MaterialModeId, SiteTheme } from '../scene/types'

interface ShowroomControlsProps {
  localeCode: AppLocaleCode
  copy: SiteCopyShape
  theme?: SiteTheme
  pureMode?: boolean
  compact?: boolean
  preset: CameraPresetId
  materialMode: MaterialModeId
  explode: number
  timeScale?: number
  autoRotate: boolean
  showHotspots: boolean
  displayScreen: DisplayScreenId
  onSelectPreset: (preset: CameraPresetId) => void
  onSelectMaterial: (mode: MaterialModeId) => void
  onChangeExplode: (val: number) => void
  onChangeTimeScale?: (val: number) => void
  onToggleTheme?: () => void
  onToggleAutoRotate: () => void
  onToggleHotspots: () => void
  onSelectScreen: (screen: DisplayScreenId) => void
  onReset: () => void
}

const PRESET_ORDER: CameraPresetId[] = ['overview', 'storage', 'gateway', 'workstation', 'blueprint']
const MATERIAL_ORDER: MaterialModeId[] = ['obsidian', 'ceramic', 'wireframe', 'hologram']
const SCREEN_ORDER: DisplayScreenId[] = [
  'agents_dark',
  'terminal_dark',
  'gateway_dark',
  'software_dark',
  'agents_light',
  'canvas_light',
]

export const ShowroomControls = memo(function ShowroomControls({
  localeCode,
  copy,
  theme = 'dark',
  pureMode = false,
  compact = false,
  preset,
  materialMode,
  explode,
  timeScale = 1,
  autoRotate,
  showHotspots,
  displayScreen,
  onSelectPreset,
  onSelectMaterial,
  onChangeExplode,
  onChangeTimeScale,
  onToggleTheme,
  onToggleAutoRotate,
  onToggleHotspots,
  onSelectScreen,
  onReset,
}: ShowroomControlsProps) {
  const extras = getSectionUiExtras(localeCode)
  const explodePct = Math.round(explode * 100)

  return (
    <div
      className={
        compact
          ? 'p-0'
          : 'glass-panel-strong rounded-2xl p-3.5 shadow-2xl sm:px-5 sm:py-3.5'
      }
    >
      <div className="flex flex-col gap-3">
        {/* Row 1: Camera Presets & Material Shaders */}
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="mr-1 inline-flex items-center gap-1.5 text-[11px] font-bold tracking-wider text-[var(--text-muted)] uppercase">
              <Camera className="h-3.5 w-3.5 text-[var(--accent-cyan)]" />
              {copy.controls.cameraGroup}
            </span>
            {PRESET_ORDER.map((id) => {
              const active = preset === id
              return (
                <button
                  key={id}
                  type="button"
                  onClick={() => onSelectPreset(id)}
                  className={`rounded-xl px-2.5 py-1.5 text-[12px] font-semibold transition-all ${
                    active
                      ? 'btn-brand'
                      : 'border border-[var(--border-subtle)] bg-[var(--bg-pill)] text-[var(--text-secondary)] hover:border-[var(--border-hover)] hover:text-[var(--text-primary)]'
                  }`}
                >
                  {copy.controls.presets[id]}
                </button>
              )
            })}
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            <span className="mr-1 inline-flex items-center gap-1.5 text-[11px] font-bold tracking-wider text-[var(--text-muted)] uppercase">
              <Sparkles className="h-3.5 w-3.5 text-[var(--accent-cyan)]" />
              {copy.controls.materialGroup}
            </span>
            {MATERIAL_ORDER.map((id) => {
              const active = materialMode === id
              return (
                <button
                  key={id}
                  type="button"
                  onClick={() => onSelectMaterial(id)}
                  className={`rounded-xl px-2.5 py-1.5 text-[12px] font-semibold transition-all ${
                    active
                      ? 'border border-[var(--border-active)] bg-[var(--bg-elevated)] text-[var(--accent-cyan)]'
                      : 'border border-[var(--border-subtle)] bg-[var(--bg-pill)] text-[var(--text-secondary)] hover:border-[var(--border-hover)] hover:text-[var(--text-primary)]'
                  }`}
                >
                  {copy.controls.materials[id]}
                </button>
              )
            })}
          </div>
        </div>

        {/* Row 2: Physical Explode Slider + Flow Speed + Screen Switcher + Utilities */}
        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-[var(--border-subtle)] pt-3">
          <div className={compact ? 'flex w-full flex-col gap-3' : 'flex flex-wrap items-center gap-4'}>
            <div className={compact ? 'flex w-full items-center gap-2.5' : 'flex min-w-[215px] items-center gap-2.5 sm:w-[270px]'} dir="ltr">
              <label
                htmlFor="deck-explode-slider"
                className="inline-flex shrink-0 items-center gap-1.5 text-[12px] font-semibold text-[var(--text-primary)]"
              >
                <Layers className="h-3.5 w-3.5 text-[var(--accent-cyan)]" />
                <span>{copy.controls.explodeLabel}</span>
              </label>
              <input
                id="deck-explode-slider"
                type="range"
                min={0}
                max={100}
                value={explodePct}
                onChange={(e) => onChangeExplode(Number(e.target.value) / 100)}
                className="deck-slider flex-1"
              />
              <span className="font-mono-tech w-10 text-right text-[12px] font-bold text-[var(--accent-cyan)]">
                {explodePct}%
              </span>
            </div>

            {pureMode && onChangeTimeScale && (
              <div className={compact ? 'flex w-full items-center gap-2.5' : 'flex min-w-[195px] items-center gap-2.5 sm:w-[235px]'} dir="ltr">
                <label
                  htmlFor="deck-speed-slider"
                  className="inline-flex shrink-0 items-center gap-1.5 text-[12px] font-semibold text-[var(--text-primary)]"
                >
                  <Gauge className="h-3.5 w-3.5 text-[var(--accent-cyan)]" />
                  <span>{copy.actions.speedLabel}</span>
                </label>
                <input
                  id="deck-speed-slider"
                  type="range"
                  min={0}
                  max={250}
                  step={10}
                  value={Math.round(timeScale * 100)}
                  onChange={(e) => onChangeTimeScale(Number(e.target.value) / 100)}
                  className="deck-slider flex-1"
                />
                <span className="font-mono-tech w-10 text-right text-[12px] font-bold text-[var(--accent-cyan)]">
                  {timeScale === 0 ? extras.freezeLabel : `${timeScale.toFixed(1)}x`}
                </span>
              </div>
            )}
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            <span className="mr-0.5 inline-flex items-center gap-1 text-[11px] font-bold tracking-wider text-[var(--text-muted)] uppercase">
              <Monitor className="h-3.5 w-3.5 text-[var(--accent-cyan)]" />
              {copy.controls.displayGroup}
            </span>
            {SCREEN_ORDER.map((id) => {
              const active = displayScreen === id
              return (
                <button
                  key={id}
                  type="button"
                  onClick={() => onSelectScreen(id)}
                  className={`rounded-lg px-2 py-1 text-[11px] font-semibold transition-colors ${
                    active
                      ? 'bg-[var(--bg-elevated)] text-[var(--accent-cyan)] ring-1 ring-[var(--border-active)]'
                      : 'bg-[var(--bg-pill)] text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                  }`}
                >
                  {copy.controls.screens[id]}
                </button>
              )
            })}
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            {pureMode && onToggleTheme && (
              <button
                type="button"
                onClick={onToggleTheme}
                className="inline-flex items-center gap-1.5 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-pill)] px-2.5 py-1.5 text-[12px] font-semibold text-[var(--text-primary)] transition-colors hover:border-[var(--border-hover)]"
              >
                {theme === 'dark' ? <Sun className="h-3.5 w-3.5 text-amber-400" /> : <Moon className="h-3.5 w-3.5 text-blue-500" />}
                <span>{theme === 'dark' ? copy.actions.themeToLight : copy.actions.themeToDark}</span>
              </button>
            )}

            <button
              type="button"
              onClick={onToggleAutoRotate}
              className="inline-flex items-center gap-1.5 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-pill)] px-2.5 py-1.5 text-[12px] font-semibold text-[var(--text-primary)] transition-colors hover:border-[var(--border-hover)]"
            >
              {autoRotate ? <Pause className="h-3.5 w-3.5" /> : <Play className="h-3.5 w-3.5" />}
              <span>{autoRotate ? copy.actions.autoRotateOn : copy.actions.autoRotateOff}</span>
            </button>

            <button
              type="button"
              onClick={onToggleHotspots}
              className="inline-flex items-center gap-1.5 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-pill)] px-2.5 py-1.5 text-[12px] font-semibold text-[var(--text-primary)] transition-colors hover:border-[var(--border-hover)]"
            >
              {showHotspots ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
              <span>{showHotspots ? copy.actions.hotspotsOn : copy.actions.hotspotsOff}</span>
            </button>

            <button
              type="button"
              onClick={onReset}
              className="inline-flex items-center gap-1.5 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-pill)] px-2.5 py-1.5 text-[12px] font-semibold text-[var(--text-primary)] transition-colors hover:border-[var(--border-hover)]"
            >
              <RotateCcw className="h-3.5 w-3.5" />
              <span>{copy.actions.resetCamera}</span>
            </button>
          </div>
        </div>
      </div>
    </div>
  )
})
