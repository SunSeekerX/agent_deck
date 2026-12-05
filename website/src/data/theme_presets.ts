export type AppearanceMode = 'system' | 'dark' | 'light'
export type ResolvedTheme = 'dark' | 'light'

export type ThemeGroupId = 'modern' | 'guofeng' | 'classic'

export type ThemePresetId =
  | 'default'
  | 'liquid_glass'
  | 'macos'
  | 'azure'
  | 'smartisan'
  | 'neon_hk'
  | 'celadon'
  | 'cinnabar'
  | 'jade'
  | 'indigo'
  | 'amber'
  | 'rouge'
  | 'slate'
  | 'zinc'
  | 'emerald'
  | 'classic'
  | 'muted'

export interface ThemePresetSpec {
  id: ThemePresetId
  group: ThemeGroupId
  nameZh: string
  nameEn: string
  previewBg: string
  previewCard: string
  previewAccent: string
  dark: {
    void: string
    surface: string
    elevated: string
    accent: string
    accentGlow: string
  }
  light: {
    void: string
    surface: string
    elevated: string
    accent: string
    accentGlow: string
  }
  gl: {
    primary: string
    secondary: string
  }
}

export const THEME_PRESETS: ThemePresetSpec[] = [
  // 现代质感 (6)
  {
    id: 'default',
    group: 'modern',
    nameZh: '护眼默认',
    nameEn: 'Eye-Care Default',
    previewBg: '#ECEFF4',
    previewCard: '#F5F7FA',
    previewAccent: '#2563EB',
    dark: { void: '#060911', surface: '#0d121d', elevated: '#141c2c', accent: '#3b82f6', accentGlow: '#38dcfa' },
    light: { void: '#eceff4', surface: '#f5f7fa', elevated: '#ffffff', accent: '#2563eb', accentGlow: '#0284c7' },
    gl: { primary: '#38dcfa', secondary: '#3b82f6' },
  },
  {
    id: 'liquid_glass',
    group: 'modern',
    nameZh: '液态玻璃',
    nameEn: 'Liquid Glass',
    previewBg: '#DCE9F8',
    previewCard: '#FFFFFF',
    previewAccent: '#007AFF',
    dark: { void: '#050b16', surface: '#0b1628', elevated: '#13223b', accent: '#0a84ff', accentGlow: '#5ac8fa' },
    light: { void: '#e2eefb', surface: '#f0f6fe', elevated: '#ffffff', accent: '#007aff', accentGlow: '#0ea5e9' },
    gl: { primary: '#5ac8fa', secondary: '#0a84ff' },
  },
  {
    id: 'macos',
    group: 'modern',
    nameZh: 'macOS 雅致',
    nameEn: 'macOS Graphite',
    previewBg: '#F5F5F7',
    previewCard: '#FFFFFF',
    previewAccent: '#007AFF',
    dark: { void: '#0d0e11', surface: '#16171c', elevated: '#202229', accent: '#0a84ff', accentGlow: '#64d2ff' },
    light: { void: '#f5f5f7', surface: '#fafafa', elevated: '#ffffff', accent: '#007aff', accentGlow: '#2563eb' },
    gl: { primary: '#64d2ff', secondary: '#007aff' },
  },
  {
    id: 'azure',
    group: 'modern',
    nameZh: '蔚蓝天际',
    nameEn: 'Azure Horizon',
    previewBg: '#DFF1FE',
    previewCard: '#F8FCFF',
    previewAccent: '#2563EB',
    dark: { void: '#050d18', surface: '#0b192c', elevated: '#122540', accent: '#38bdf8', accentGlow: '#7dd3fc' },
    light: { void: '#e2f2fe', surface: '#f2f9ff', elevated: '#ffffff', accent: '#0284c7', accentGlow: '#2563eb' },
    gl: { primary: '#7dd3fc', secondary: '#0284c7' },
  },
  {
    id: 'smartisan',
    group: 'modern',
    nameZh: '锤子拟物',
    nameEn: 'Smartisan Craft',
    previewBg: '#3C3028',
    previewCard: '#F5F0EB',
    previewAccent: '#C0392B',
    dark: { void: '#130e0b', surface: '#1d1612', elevated: '#2a201a', accent: '#e05344', accentGlow: '#f59e0b' },
    light: { void: '#f3ede7', surface: '#f9f6f2', elevated: '#ffffff', accent: '#c0392b', accentGlow: '#d97706' },
    gl: { primary: '#f59e0b', secondary: '#e05344' },
  },
  {
    id: 'neon_hk',
    group: 'modern',
    nameZh: '霓虹港风',
    nameEn: 'Neon Hong Kong',
    previewBg: '#110D1E',
    previewCard: '#1E1530',
    previewAccent: '#E63950',
    dark: { void: '#0b0714', surface: '#140e24', elevated: '#201638', accent: '#e63950', accentGlow: '#f472b6' },
    light: { void: '#f5eff9', surface: '#faf6fd', elevated: '#ffffff', accent: '#d92648', accentGlow: '#9333ea' },
    gl: { primary: '#f472b6', secondary: '#e63950' },
  },

  // 国风雅韵 (6)
  {
    id: 'celadon',
    group: 'guofeng',
    nameZh: '天青汝窑',
    nameEn: 'Celadon Porcelain',
    previewBg: '#D4EAEC',
    previewCard: '#F6FBFC',
    previewAccent: '#52858A',
    dark: { void: '#071214', surface: '#0e1d20', elevated: '#152b30', accent: '#2dd4bf', accentGlow: '#5eead4' },
    light: { void: '#e2f0f2', surface: '#f1f8f9', elevated: '#ffffff', accent: '#3d7479', accentGlow: '#0d9488' },
    gl: { primary: '#5eead4', secondary: '#2dd4bf' },
  },
  {
    id: 'cinnabar',
    group: 'guofeng',
    nameZh: '朱砂印泥',
    nameEn: 'Cinnabar Seal',
    previewBg: '#E8DBD5',
    previewCard: '#F8F0EB',
    previewAccent: '#B84A4A',
    dark: { void: '#140b0b', surface: '#201212', elevated: '#2e1a1a', accent: '#e05c5c', accentGlow: '#fb7185' },
    light: { void: '#f1e7e2', surface: '#faf4f1', elevated: '#ffffff', accent: '#b84a4a', accentGlow: '#dc2626' },
    gl: { primary: '#fb7185', secondary: '#b84a4a' },
  },
  {
    id: 'jade',
    group: 'guofeng',
    nameZh: '翠玉青松',
    nameEn: 'Imperial Jade',
    previewBg: '#1F4A30',
    previewCard: '#356649',
    previewAccent: '#7EB08C',
    dark: { void: '#07130d', surface: '#0e2017', elevated: '#163023', accent: '#34d399', accentGlow: '#6ee7b7' },
    light: { void: '#e5f1ea', surface: '#f2f8f4', elevated: '#ffffff', accent: '#1f6a45', accentGlow: '#059669' },
    gl: { primary: '#6ee7b7', secondary: '#10b981' },
  },
  {
    id: 'indigo',
    group: 'guofeng',
    nameZh: '靛蓝扎染',
    nameEn: 'Indigo Dye',
    previewBg: '#F0ECE4',
    previewCard: '#FFFDF8',
    previewAccent: '#3A5A8C',
    dark: { void: '#090e19', surface: '#111a2b', elevated: '#1a2740', accent: '#60a5fa', accentGlow: '#93c5fd' },
    light: { void: '#f2eee6', surface: '#faf8f3', elevated: '#ffffff', accent: '#3a5a8c', accentGlow: '#2563eb' },
    gl: { primary: '#93c5fd', secondary: '#3a5a8c' },
  },
  {
    id: 'amber',
    group: 'guofeng',
    nameZh: '琥珀琉璃',
    nameEn: 'Glazed Amber',
    previewBg: '#F0E4CC',
    previewCard: '#FFFAEB',
    previewAccent: '#C49A3A',
    dark: { void: '#130f07', surface: '#1e170b', elevated: '#2c2210', accent: '#f59e0b', accentGlow: '#fcd34d' },
    light: { void: '#f5ebd8', surface: '#fcf7ec', elevated: '#ffffff', accent: '#b78322', accentGlow: '#d97706' },
    gl: { primary: '#fcd34d', secondary: '#f59e0b' },
  },
  {
    id: 'rouge',
    group: 'guofeng',
    nameZh: '胭脂海棠',
    nameEn: 'Begonia Rouge',
    previewBg: '#FCE8EC',
    previewCard: '#FFFCFE',
    previewAccent: '#B85A6A',
    dark: { void: '#150a0e', surface: '#221118', elevated: '#311822', accent: '#f472b6', accentGlow: '#f9a8d4' },
    light: { void: '#fbedf0', surface: '#fef7f9', elevated: '#ffffff', accent: '#b85a6a', accentGlow: '#db2777' },
    gl: { primary: '#f9a8d4', secondary: '#db2777' },
  },

  // 管理端经典 (5)
  {
    id: 'slate',
    group: 'classic',
    nameZh: '靛灰极客',
    nameEn: 'Slate Indigo',
    previewBg: '#1E293B',
    previewCard: '#F6F7F9',
    previewAccent: '#585CE5',
    dark: { void: '#090c16', surface: '#111626', elevated: '#1b2238', accent: '#6366f1', accentGlow: '#a5b4fc' },
    light: { void: '#eef0f6', surface: '#f7f8fb', elevated: '#ffffff', accent: '#4f46e5', accentGlow: '#6366f1' },
    gl: { primary: '#a5b4fc', secondary: '#6366f1' },
  },
  {
    id: 'zinc',
    group: 'classic',
    nameZh: '钛灰极简',
    nameEn: 'Minimal Zinc',
    previewBg: '#E2E3E7',
    previewCard: '#F2F2F4',
    previewAccent: '#32353E',
    dark: { void: '#0a0b0e', surface: '#13151a', elevated: '#1e2128', accent: '#94a3b8', accentGlow: '#e2e8f0' },
    light: { void: '#e8eaee', surface: '#f4f5f7', elevated: '#ffffff', accent: '#334155', accentGlow: '#475569' },
    gl: { primary: '#cbd5e1', secondary: '#64748b' },
  },
  {
    id: 'emerald',
    group: 'classic',
    nameZh: '翡翠终端',
    nameEn: 'Terminal Emerald',
    previewBg: '#192D24',
    previewCard: '#EEF4F0',
    previewAccent: '#167554',
    dark: { void: '#06110c', surface: '#0c1c15', elevated: '#142a20', accent: '#10b981', accentGlow: '#34d399' },
    light: { void: '#e8f3ec', surface: '#f4f9f6', elevated: '#ffffff', accent: '#059669', accentGlow: '#10b981' },
    gl: { primary: '#34d399', secondary: '#10b981' },
  },
  {
    id: 'classic',
    group: 'classic',
    nameZh: '深海经典',
    nameEn: 'Classic Navy',
    previewBg: '#283647',
    previewCard: '#F2F4F7',
    previewAccent: '#1F64BA',
    dark: { void: '#070c14', surface: '#0f1724', elevated: '#182436', accent: '#2b7de9', accentGlow: '#60a5fa' },
    light: { void: '#ebeff5', surface: '#f5f7fb', elevated: '#ffffff', accent: '#1f64ba', accentGlow: '#2563eb' },
    gl: { primary: '#60a5fa', secondary: '#1f64ba' },
  },
  {
    id: 'muted',
    group: 'classic',
    nameZh: '暖灰侘寂',
    nameEn: 'Warm Wabi-Sabi',
    previewBg: '#282522',
    previewCard: '#F3F0EA',
    previewAccent: '#675E56',
    dark: { void: '#100e0c', surface: '#1a1714', elevated: '#26221e', accent: '#d6b38c', accentGlow: '#f3dec2' },
    light: { void: '#f1ede6', surface: '#f8f6f2', elevated: '#ffffff', accent: '#786858', accentGlow: '#a1866a' },
    gl: { primary: '#e6c8a2', secondary: '#a1866a' },
  },
]

export const THEME_PRESET_MAP: Record<ThemePresetId, ThemePresetSpec> = Object.fromEntries(
  THEME_PRESETS.map((p) => [p.id, p])
) as Record<ThemePresetId, ThemePresetSpec>

export function getThemePreset(id: string | undefined): ThemePresetSpec {
  if (id && id in THEME_PRESET_MAP) {
    return THEME_PRESET_MAP[id as ThemePresetId]
  }
  return THEME_PRESET_MAP.default
}

export function resolveAppearance(mode: AppearanceMode): ResolvedTheme {
  if (mode === 'light' || mode === 'dark') return mode
  if (typeof window !== 'undefined' && window.matchMedia) {
    return window.matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark'
  }
  return 'dark'
}

function hexToRgba(hex: string, alpha: number): string {
  const clean = hex.replace('#', '')
  const r = parseInt(clean.slice(0, 2), 16)
  const g = parseInt(clean.slice(2, 4), 16)
  const b = parseInt(clean.slice(4, 6), 16)
  return `rgba(${r}, ${g}, ${b}, ${alpha})`
}

export function applyThemeTokensToDocument(resolved: ResolvedTheme, presetId: ThemePresetId) {
  const preset = getThemePreset(presetId)
  const pal = resolved === 'light' ? preset.light : preset.dark
  const root = document.documentElement

  root.classList.toggle('dark', resolved === 'dark')
  root.classList.toggle('light', resolved === 'light')
  root.dataset.themePreset = preset.id

  root.style.setProperty('--bg-void', pal.void)
  root.style.setProperty('--bg-surface', pal.surface)
  root.style.setProperty('--bg-elevated', pal.elevated)
  root.style.setProperty('--bg-card-solid', pal.surface)
  root.style.setProperty('--bg-card', hexToRgba(pal.surface, resolved === 'light' ? 0.82 : 0.74))
  root.style.setProperty('--bg-glass', hexToRgba(pal.surface, resolved === 'light' ? 0.84 : 0.78))
  root.style.setProperty('--bg-glass-strong', hexToRgba(pal.elevated, resolved === 'light' ? 0.94 : 0.92))
  root.style.setProperty('--accent-blue', pal.accent)
  root.style.setProperty('--accent-cyan', pal.accentGlow)
  root.style.setProperty('--border-hover', hexToRgba(pal.accentGlow, resolved === 'light' ? 0.36 : 0.40))
  root.style.setProperty('--border-active', hexToRgba(pal.accentGlow, resolved === 'light' ? 0.62 : 0.68))

  const metaTheme = document.querySelector('meta[name="theme-color"]')
  if (metaTheme) {
    metaTheme.setAttribute('content', pal.void)
  }
}

export interface WebPreferences {
  appearance: AppearanceMode
  preset: ThemePresetId
  language: string
}

export const PREFS_STORAGE_KEY = 'agent_deck_web_prefs_v1'

export function loadSavedPreferences(): WebPreferences {
  const fallback: WebPreferences = {
    appearance: 'dark',
    preset: 'default',
    language: 'zh-Hans',
  }
  try {
    const raw = window.localStorage.getItem(PREFS_STORAGE_KEY)
    if (!raw) return fallback
    const parsed = JSON.parse(raw) as Partial<WebPreferences>
    const appearance: AppearanceMode =
      parsed.appearance === 'light' || parsed.appearance === 'dark' || parsed.appearance === 'system'
        ? parsed.appearance
        : fallback.appearance
    const preset: ThemePresetId =
      parsed.preset && parsed.preset in THEME_PRESET_MAP ? (parsed.preset as ThemePresetId) : fallback.preset
    const language = typeof parsed.language === 'string' && parsed.language.length > 0 ? parsed.language : fallback.language
    return { appearance, preset, language }
  } catch {
    return fallback
  }
}

export function savePreferences(prefs: WebPreferences) {
  try {
    window.localStorage.setItem(PREFS_STORAGE_KEY, JSON.stringify(prefs))
  } catch {
    // Ignore storage quota / private mode restriction
  }
}
