export type CameraPresetId = 'overview' | 'storage' | 'gateway' | 'workstation' | 'blueprint'
export type MaterialModeId = 'obsidian' | 'ceramic' | 'wireframe' | 'hologram'
export type DisplayScreenId = 'agents_dark' | 'terminal_dark' | 'gateway_dark' | 'software_dark' | 'agents_light' | 'canvas_light'
export type SiteTheme = 'dark' | 'light'
export type HotspotId = 'nexus_core' | 'storage_stack' | 'agent_orbit' | 'gpu_display'

export interface HotspotDefinition {
  id: HotspotId
  preset: CameraPresetId
  waferIndex?: number
  labelZh: string
  labelEn: string
  badgeZh: string
  badgeEn: string
  titleZh: string
  titleEn: string
  descZh: string
  descEn: string
  metrics: Array<{ labelZh: string; labelEn: string; value: string }>
}

export interface ProjectedHotspot {
  id: string
  x: number
  y: number
  visible: boolean
  depth: number
}

export interface EngineTelemetry {
  fps: number
  triangles: number
  drawCalls: number
  rendererLabel: string
  webglSupported: boolean
}

export interface StageStateSnapshot {
  preset: CameraPresetId
  materialMode: MaterialModeId
  explode: number
  autoRotate: boolean
  showHotspots: boolean
  displayScreen: DisplayScreenId
  focusedWafer: number | null
  theme: SiteTheme
}

export const HOTSPOT_DEFINITIONS: HotspotDefinition[] = [
  {
    id: 'nexus_core',
    preset: 'gateway',
    labelZh: '协议路由网关',
    labelEn: 'Protocol Gateway',
    badgeZh: 'Claude · OpenAI · Gemini · Grok · Kiro',
    badgeEn: 'Claude · OpenAI · Gemini · Grok · Kiro',
    titleZh: '多协议转发与故障切换',
    titleEn: 'Multi-Protocol Routing & Failover',
    descZh:
      '支持直连、按规则路由与聚合模式，兼容主流 AI 编程工具协议，遇到限流或异常时自动切换到备用线路并统计请求用量。',
    descEn:
      'Supports direct, routing, and aggregation modes across major AI coding protocols with automatic failover on rate limits or errors plus usage tracking.',
    metrics: [
      { labelZh: '主流协议', labelEn: 'Protocols', value: '6' },
      { labelZh: '转发模式', labelEn: 'Routing Modes', value: '3' },
      { labelZh: '自动切换', labelEn: 'Auto Failover', value: '429 / 5xx' },
    ],
  },
  {
    id: 'storage_stack',
    preset: 'storage',
    waferIndex: 0,
    labelZh: '本地数据与检索',
    labelEn: 'Local Data & Search',
    badgeZh: '本地保存 · 备份还原',
    badgeEn: 'Local First · Safe Backups',
    titleZh: '本地保存、全文搜索与自动备份',
    titleEn: 'Local Storage, Search & Automatic Backups',
    descZh:
      '配置快照、对话记录、费用统计与账号凭据全部保存在本机（便携版集中在程序目录），支持跨工具搜索历史对话与升级前自动备份。',
    descEn:
      'Configs, transcripts, usage logs, and credentials stay on your machine (isolated in .\\data\\ for portable builds) with instant search and automatic backups.',
    metrics: [
      { labelZh: '全本地存储', labelEn: 'Local Data', value: '100%' },
      { labelZh: '跨环境扫描', labelEn: 'Environments', value: 'Win + WSL' },
      { labelZh: '变更保护', labelEn: 'Auto Backup', value: 'Auto' },
    ],
  },
  {
    id: 'agent_orbit',
    preset: 'overview',
    labelZh: 'AI 工具生态',
    labelEn: 'AI Tool Ecosystem',
    badgeZh: 'Windows · WSL · SSH',
    badgeEn: 'Windows · WSL · SSH',
    titleZh: '统一管理 39 种 AI 编程工具形态',
    titleEn: '39 AI Coding Tools & Forms in One Place',
    descZh:
      '自动识别桌面端、IDE、CLI 与插件形态，支持保留注释编辑配置、一键切换多套上游方案并检测官方版本更新。',
    descEn:
      'Detects desktop apps, IDEs, CLIs, and extensions automatically, with comment-safe config editing, one-click upstream switching, and update checks.',
    metrics: [
      { labelZh: '支持工具形态', labelEn: 'Supported Forms', value: '39' },
      { labelZh: '内置供应商预设', labelEn: 'Provider Presets', value: '22' },
      { labelZh: '官方命令速查', labelEn: 'Command Guide', value: '178' },
    ],
  },
  {
    id: 'gpu_display',
    preset: 'workstation',
    labelZh: '工作台界面',
    labelEn: 'Workbench UI',
    badgeZh: '17 套主题 · 16 种语言',
    badgeEn: '17 Themes · 16 Languages',
    titleZh: '多终端并发与护眼工作台',
    titleEn: 'Multi-Agent Terminals & Eye-Care Themes',
    descZh:
      '内置并发终端、代码工作台、SSH/SFTP 与常用系统工具，提供 17 套深浅护眼主题与 16 种界面语言实时切换。',
    descEn:
      'Includes concurrent agent terminals, a code workspace, SSH/SFTP, and system utilities with 17 light/dark themes and 16 live languages.',
    metrics: [
      { labelZh: '内置护眼主题', labelEn: 'Color Themes', value: '17' },
      { labelZh: '界面语言', labelEn: 'Languages', value: '16 + RTL' },
      { labelZh: '并发监看视图', labelEn: 'Grid View', value: '2×2' },
    ],
  },
]
