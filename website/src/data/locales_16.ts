import { getLocaleDetails, loadLocaleDetails } from './locale_details'
import { SITE_COPY } from './site_content'

export type AppLocaleCode =
  | 'zh-Hans'
  | 'en'
  | 'zh-Hant'
  | 'ja'
  | 'ko'
  | 'de'
  | 'fr'
  | 'es'
  | 'pt-BR'
  | 'ru'
  | 'it'
  | 'pl'
  | 'vi'
  | 'id'
  | 'tr'
  | 'ar'

export type LanguagePreference = 'auto' | AppLocaleCode

export interface LocaleMeta {
  code: AppLocaleCode
  nativeName: string
  englishName: string
  dir: 'ltr' | 'rtl'
}

export const APP_LOCALES: LocaleMeta[] = [
  { code: 'zh-Hans', nativeName: '简体中文', englishName: 'Simplified Chinese', dir: 'ltr' },
  { code: 'en', nativeName: 'English', englishName: 'English', dir: 'ltr' },
  { code: 'zh-Hant', nativeName: '繁體中文', englishName: 'Traditional Chinese', dir: 'ltr' },
  { code: 'ja', nativeName: '日本語', englishName: 'Japanese', dir: 'ltr' },
  { code: 'ko', nativeName: '한국어', englishName: 'Korean', dir: 'ltr' },
  { code: 'de', nativeName: 'Deutsch', englishName: 'German', dir: 'ltr' },
  { code: 'fr', nativeName: 'Français', englishName: 'French', dir: 'ltr' },
  { code: 'es', nativeName: 'Español', englishName: 'Spanish', dir: 'ltr' },
  { code: 'pt-BR', nativeName: 'Português', englishName: 'Portuguese (BR)', dir: 'ltr' },
  { code: 'ru', nativeName: 'Русский', englishName: 'Russian', dir: 'ltr' },
  { code: 'it', nativeName: 'Italiano', englishName: 'Italian', dir: 'ltr' },
  { code: 'pl', nativeName: 'Polski', englishName: 'Polish', dir: 'ltr' },
  { code: 'vi', nativeName: 'Tiếng Việt', englishName: 'Vietnamese', dir: 'ltr' },
  { code: 'id', nativeName: 'Bahasa Indonesia', englishName: 'Indonesian', dir: 'ltr' },
  { code: 'tr', nativeName: 'Türkçe', englishName: 'Turkish', dir: 'ltr' },
  { code: 'ar', nativeName: 'العربية', englishName: 'Arabic (RTL)', dir: 'rtl' },
]

export const APP_LOCALE_MAP: Record<AppLocaleCode, LocaleMeta> = Object.fromEntries(
  APP_LOCALES.map((l) => [l.code, l])
) as Record<AppLocaleCode, LocaleMeta>

export function resolveLanguageCode(pref: string | undefined): AppLocaleCode {
  if (pref && pref !== 'auto' && pref in APP_LOCALE_MAP) {
    return pref as AppLocaleCode
  }
  const nav = typeof navigator !== 'undefined' ? (navigator.language || 'zh-Hans').toLowerCase() : 'zh-hans'
  if (nav.startsWith('zh-tw') || nav.startsWith('zh-hk') || nav.startsWith('zh-hant')) return 'zh-Hant'
  if (nav.startsWith('zh')) return 'zh-Hans'
  if (nav.startsWith('ja')) return 'ja'
  if (nav.startsWith('ko')) return 'ko'
  if (nav.startsWith('de')) return 'de'
  if (nav.startsWith('fr')) return 'fr'
  if (nav.startsWith('es')) return 'es'
  if (nav.startsWith('pt')) return 'pt-BR'
  if (nav.startsWith('ru')) return 'ru'
  if (nav.startsWith('it')) return 'it'
  if (nav.startsWith('pl')) return 'pl'
  if (nav.startsWith('vi')) return 'vi'
  if (nav.startsWith('id')) return 'id'
  if (nav.startsWith('tr')) return 'tr'
  if (nav.startsWith('ar')) return 'ar'
  return 'en'
}

export interface SiteCopyShape {
  brandSub: string
  nav: {
    stage: string
    previews: string
    features: string
    ecosystem: string
    download: string
  }
  actions: {
    downloadNow: string
    enterExplode: string
    enterPureMode: string
    exitPureMode: string
    browserFullscreen: string
    exitBrowserFullscreen: string
    hideHud: string
    showHud: string
    exportSnapshot: string
    snapshotSaved: string
    speedLabel: string
    resetCamera: string
    autoRotateOn: string
    autoRotateOff: string
    hotspotsOn: string
    hotspotsOff: string
    themeToLight: string
    themeToDark: string
    langSwitch: string
    copy: string
    copied: string
    zoomIn: string
    zoomOut: string
  }
  appearancePanel: {
    buttonLabel: string
    menuLabel: string
    system: string
    dark: string
    light: string
    modern: string
    guofeng: string
    classic: string
    autoLang: string
    syncHint: string
  }
  hero: {
    eyebrow: string
    titleLine1: string
    titleLine2: string
    subtitle: string
    dragHint: string
    pureStudioTitle: string
    pureStudioHint: string
    kpiStrip: ReadonlyArray<{ value: string; label: string }>
  }
  controls: {
    cameraGroup: string
    materialGroup: string
    explodeLabel: string
    displayGroup: string
    presets: Record<'overview' | 'storage' | 'gateway' | 'workstation' | 'blueprint', string>
    materials: Record<'obsidian' | 'ceramic' | 'wireframe' | 'hologram', string>
    screens: Record<
      'agents_dark' | 'terminal_dark' | 'gateway_dark' | 'software_dark' | 'agents_light' | 'canvas_light',
      string
    >
  }
  previews: {
    eyebrow: string
    title: string
    subtitle: string
    inspectOn3d: string
    items: ReadonlyArray<{
      id: string
      tab: string
      badge: string
      title: string
      desc: string
      src: string
    }>
  }
  bento: { eyebrow: string; title: string; subtitle: string }
  ecosystem: {
    eyebrow: string
    title: string
    subtitle: string
    filterAll: string
    filterCore: string
    filterExtended: string
    searchPlaceholder: string
  }
  download: {
    eyebrow: string
    title: string
    subtitle: string
    portableTitle: string
    portableDesc: string
    portableCta: string
    installerTitle: string
    installerDesc: string
    installerCta: string
    shaLabel: string
    cliTitle: string
    openSourceTitle: string
    openSourceDesc: string
  }
  footer: { tagline: string; builtWith: string }
}

export type FullLocalePack = SiteCopyShape

const BASE_ZH_HANS: SiteCopyShape = {
  ...SITE_COPY.zh,
  actions: {
    ...SITE_COPY.zh.actions,
    zoomIn: '放大',
    zoomOut: '缩小',
  },
  appearancePanel: {
    buttonLabel: '外观主题',
    menuLabel: '菜单',
    system: '跟随系统',
    dark: '深色模式',
    light: '浅色模式',
    modern: '现代质感',
    guofeng: '国风雅韵',
    classic: '经典风格',
    autoLang: '跟随系统语言',
    syncHint: '17 套主题与深浅外观会自动保存，并实时同步页面与 3D 展示配色。',
  },
  hero: {
    ...SITE_COPY.zh.hero,
    pureStudioTitle: 'AgentDeck · 3D 互动展示',
    pureStudioHint: '左键旋转 · 滚轮缩放 · 右键平移 · 双击复位 · H 隐藏界面 · Esc 退出',
  },
  previews: {
    ...SITE_COPY.zh.previews,
    inspectOn3d: '在上方 3D 屏幕预览',
  },
}

const BASE_EN: SiteCopyShape = {
  ...SITE_COPY.en,
  actions: {
    ...SITE_COPY.en.actions,
    zoomIn: 'Zoom +',
    zoomOut: 'Zoom -',
  },
  appearancePanel: {
    buttonLabel: 'Appearance',
    menuLabel: 'Menu',
    system: 'System',
    dark: 'Dark',
    light: 'Light',
    modern: 'Modern',
    guofeng: 'Guofeng',
    classic: 'Classic',
    autoLang: 'Auto (System)',
    syncHint: 'All 17 themes and light/dark preferences save automatically and sync with the 3D preview.',
  },
  hero: {
    ...SITE_COPY.en.hero,
    pureStudioTitle: 'AgentDeck · Interactive 3D',
    pureStudioHint: 'Left-drag orbit · Scroll zoom · Right-drag pan · Double-click reset · H hide controls · Esc exit',
  },
  previews: {
    ...SITE_COPY.en.previews,
    inspectOn3d: 'Preview on 3D Display',
  },
}

const packLoaders: Partial<Record<AppLocaleCode, () => Promise<{ default: SiteCopyShape }>>> = {
  'zh-Hant': () => import('./locale_packs/zh-Hant.json'),
  ja: () => import('./locale_packs/ja.json'),
  ko: () => import('./locale_packs/ko.json'),
  de: () => import('./locale_packs/de.json'),
  fr: () => import('./locale_packs/fr.json'),
  es: () => import('./locale_packs/es.json'),
  'pt-BR': () => import('./locale_packs/pt-BR.json'),
  ru: () => import('./locale_packs/ru.json'),
  it: () => import('./locale_packs/it.json'),
  pl: () => import('./locale_packs/pl.json'),
  vi: () => import('./locale_packs/vi.json'),
  id: () => import('./locale_packs/id.json'),
  tr: () => import('./locale_packs/tr.json'),
  ar: () => import('./locale_packs/ar.json'),
}

const loadedPacks = new Map<AppLocaleCode, SiteCopyShape>([
  ['zh-Hans', BASE_ZH_HANS],
  ['en', BASE_EN],
])
const pendingPacks = new Map<AppLocaleCode, Promise<SiteCopyShape>>()

export function loadLocalePack(code: AppLocaleCode): Promise<SiteCopyShape> {
  const cached = loadedPacks.get(code)
  if (cached) return Promise.resolve(cached)
  const inflight = pendingPacks.get(code)
  if (inflight) return inflight
  const loader = packLoaders[code]
  if (!loader) {
    return Promise.resolve(BASE_EN)
  }
  const next = loader()
    .then((mod) => {
      loadedPacks.set(code, mod.default)
      return mod.default
    })
    .finally(() => {
      pendingPacks.delete(code)
    })
  pendingPacks.set(code, next)
  return next
}

export async function loadLocaleResources(code: AppLocaleCode): Promise<void> {
  await Promise.all([loadLocaleDetails(code), loadLocalePack(code)])
}

export function getLocalizedCopy(code: AppLocaleCode): SiteCopyShape {
  const base = loadedPacks.get(code)
  if (!base) {
    throw new Error(`Locale pack ${code} has not finished loading`)
  }
  const { eyebrows } = getLocaleDetails(code)
  return {
    ...base,
    previews: { ...base.previews, eyebrow: eyebrows.previews },
    bento: { ...base.bento, eyebrow: eyebrows.bento },
    ecosystem: { ...base.ecosystem, eyebrow: eyebrows.ecosystem },
    download: { ...base.download, eyebrow: eyebrows.download },
  }
}
