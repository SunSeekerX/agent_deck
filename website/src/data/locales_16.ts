import { LOCALE_PACKS_CJK_RTL } from './locale_packs_cjk_rtl'
import { LOCALE_PACKS_EURO } from './locale_packs_euro'
import { LOCALE_PACKS_MORE } from './locale_packs_more'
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
    storage: string
    ecosystem: string
    architecture: string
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
    inspectIn3d: string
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
    nativeResLabel: string
    pipelineLabel: string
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
  storage: { eyebrow: string; title: string; subtitle: string }
  ecosystem: {
    eyebrow: string
    title: string
    subtitle: string
    filterAll: string
    filterCore: string
    filterExtended: string
    searchPlaceholder: string
  }
  architecture: { eyebrow: string; title: string; subtitle: string }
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
    deployHintTitle: string
    deployHintDesc: string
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
    dark: '曜石夜色',
    light: '冷雾纸白',
    modern: '现代质感',
    guofeng: '国风雅韵',
    classic: '管理端经典',
    autoLang: '跟随系统语言',
    syncHint: '17 套主题与日夜偏好自动持久保存，并实时同步驱动 3D 展台光影色板。',
  },
  hero: {
    ...SITE_COPY.zh.hero,
    pureStudioTitle: 'AgentDeck Nexus Rig · 纯享 3D 工坊',
    pureStudioHint: '左键 360° 旋转 · 滚轮无级缩放 · 右键平移 · 双击复位 · H 隐藏界面 · Esc 退出',
  },
  previews: {
    ...SITE_COPY.zh.previews,
    nativeResLabel: '原始渲染分辨率',
    pipelineLabel: '图形管线',
    inspectOn3d: '投射到上方 3D 悬浮屏检视',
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
    dark: 'Obsidian',
    light: 'Mist Day',
    modern: 'Modern',
    guofeng: 'Guofeng',
    classic: 'Classic',
    autoLang: 'Auto (System)',
    syncHint: 'All 17 themes & light/dark modes persist automatically and live-sync the 3D WebGL stage.',
  },
  hero: {
    ...SITE_COPY.en.hero,
    pureStudioTitle: 'AgentDeck Nexus Rig · Pure 3D Studio',
    pureStudioHint: 'Left-drag orbit · Scroll zoom · Right-drag pan · Double-click reset · H hide HUD · Esc exit',
  },
  previews: {
    ...SITE_COPY.en.previews,
    nativeResLabel: 'Native Capture Resolution',
    pipelineLabel: 'Rendering Pipeline',
    inspectOn3d: 'Inspect on 3D Floating Display',
  },
}

const ALL_LOCALE_PACKS: Record<AppLocaleCode, SiteCopyShape> = {
  'zh-Hans': BASE_ZH_HANS,
  en: BASE_EN,
  ...LOCALE_PACKS_CJK_RTL,
  ...LOCALE_PACKS_EURO,
  ...LOCALE_PACKS_MORE,
}

export function getLocalizedCopy(code: AppLocaleCode): SiteCopyShape {
  return ALL_LOCALE_PACKS[code] ?? BASE_EN
}

// 简体中文 -> 繁体中文（完整覆盖全站数据表与交互卡片中的简体用字与常用术语，消除繁体模式下的简体残留）
const ZH_HANT_PHRASES: ReadonlyArray<readonly [string, string]> = [
  ['配置文件', '設定檔'],
  ['配置', '設定'],
  ['默认', '預設'],
  ['软件', '軟體'],
  ['内存', '記憶體'],
  ['数据', '資料'],
  ['网络', '網路'],
  ['文件', '檔案'],
  ['恢复', '恢復'],
  ['复位', '復位'],
  ['复制', '複製'],
  ['干净', '乾淨'],
  ['联系', '聯繫'],
  ['关系', '關係'],
  ['系统', '系統'],
  ['网关', '閘道'],
  ['屏幕', '螢幕'],
  ['悬浮屏', '懸浮螢幕'],
  ['便携', '可攜'],
  ['卸载', '解除安裝'],
  ['进程', '處理程序'],
  ['线程', '執行緒'],
  ['日志', '日誌'],
  ['注释', '註解'],
  ['窗口', '視窗'],
  ['菜单', '選單'],
  ['滚轮', '滾輪'],
  ['拖拽', '拖曳'],
  ['拉起', '啟動'],
]

const ZH_HANT_CHAR_MAP: Record<string, string> = {
  万: '萬',
  与: '與',
  专: '專',
  业: '業',
  严: '嚴',
  个: '個',
  为: '為',
  义: '義',
  争: '爭',
  于: '於',
  仅: '僅',
  仓: '倉',
  优: '優',
  会: '會',
  传: '傳',
  体: '體',
  储: '儲',
  关: '關',
  册: '冊',
  写: '寫',
  冲: '衝',
  净: '淨',
  准: '準',
  几: '幾',
  凭: '憑',
  击: '擊',
  删: '刪',
  别: '別',
  务: '務',
  动: '動',
  区: '區',
  协: '協',
  单: '單',
  卫: '衛',
  历: '歷',
  压: '壓',
  双: '雙',
  发: '發',
  变: '變',
  号: '號',
  后: '後',
  启: '啟',
  响: '響',
  国: '國',
  图: '圖',
  圆: '圓',
  块: '塊',
  声: '聲',
  壳: '殼',
  处: '處',
  备: '備',
  复: '複',
  头: '頭',
  实: '實',
  审: '審',
  对: '對',
  层: '層',
  屉: '屜',
  并: '並',
  库: '庫',
  应: '應',
  开: '開',
  弃: '棄',
  归: '歸',
  录: '錄',
  彻: '徹',
  径: '徑',
  忆: '憶',
  态: '態',
  总: '總',
  悬: '懸',
  户: '戶',
  扩: '擴',
  扫: '掃',
  护: '護',
  拟: '擬',
  挥: '揮',
  损: '損',
  换: '換',
  据: '據',
  携: '攜',
  数: '數',
  无: '無',
  旧: '舊',
  时: '時',
  暂: '暫',
  机: '機',
  杀: '殺',
  条: '條',
  极: '極',
  构: '構',
  标: '標',
  栈: '棧',
  栏: '欄',
  树: '樹',
  档: '檔',
  桥: '橋',
  检: '檢',
  测: '測',
  滚: '滾',
  灭: '滅',
  点: '點',
  热: '熱',
  独: '獨',
  环: '環',
  现: '現',
  画: '畫',
  监: '監',
  盖: '蓋',
  盘: '盤',
  码: '碼',
  础: '礎',
  确: '確',
  离: '離',
  种: '種',
  积: '積',
  窑: '窯',
  竞: '競',
  笔: '筆',
  筛: '篩',
  简: '簡',
  类: '類',
  约: '約',
  级: '級',
  纯: '純',
  纳: '納',
  纹: '紋',
  线: '線',
  织: '織',
  终: '終',
  经: '經',
  绘: '繪',
  绝: '絕',
  统: '統',
  续: '續',
  维: '維',
  绿: '綠',
  缓: '緩',
  编: '編',
  缝: '縫',
  缩: '縮',
  网: '網',
  联: '聯',
  胀: '脹',
  脱: '脫',
  节: '節',
  获: '獲',
  蓝: '藍',
  补: '補',
  装: '裝',
  观: '觀',
  规: '規',
  视: '視',
  触: '觸',
  计: '計',
  认: '認',
  议: '議',
  记: '記',
  设: '設',
  证: '證',
  识: '識',
  译: '譯',
  试: '試',
  话: '話',
  详: '詳',
  语: '語',
  误: '誤',
  请: '請',
  读: '讀',
  调: '調',
  负: '負',
  败: '敗',
  账: '帳',
  质: '質',
  费: '費',
  赖: '賴',
  踪: '蹤',
  轨: '軌',
  转: '轉',
  轮: '輪',
  软: '軟',
  轴: '軸',
  载: '載',
  辑: '輯',
  输: '輸',
  达: '達',
  过: '過',
  运: '運',
  进: '進',
  远: '遠',
  连: '連',
  迟: '遲',
  选: '選',
  释: '釋',
  钛: '鈦',
  铁: '鐵',
  链: '鏈',
  锁: '鎖',
  锤: '錘',
  键: '鍵',
  长: '長',
  闭: '閉',
  间: '間',
  队: '隊',
  阵: '陣',
  际: '際',
  险: '險',
  隐: '隱',
  韵: '韻',
  页: '頁',
  项: '項',
  顺: '順',
  顾: '顧',
  顿: '頓',
  预: '預',
  题: '題',
  风: '風',
  驱: '驅',
  驻: '駐',
  验: '驗',
  齐: '齊',
}

export function toZhHant(text: string): string {
  let out = text
  for (const [src, dst] of ZH_HANT_PHRASES) {
    if (out.includes(src)) {
      out = out.split(src).join(dst)
    }
  }
  let res = ''
  for (let i = 0; i < out.length; i++) {
    const ch = out[i]
    res += ZH_HANT_CHAR_MAP[ch] ?? ch
  }
  return res
}

export function pickZhOrEn(localeCode: AppLocaleCode, zh: string, en: string): string {
  if (localeCode === 'zh-Hans') return zh
  if (localeCode === 'zh-Hant') return toZhHant(zh)
  return en
}
