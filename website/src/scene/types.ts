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
    labelZh: 'Nexus 光路由核心',
    labelEn: 'Nexus Optical Core',
    badgeZh: 'Canonical IR · Fast-Path',
    badgeEn: 'Canonical IR · Fast-Path',
    titleZh: '星型多协议编织内核',
    titleEn: 'Star-Topology Woven Protocol Core',
    descZh:
      '基于 AgentDeck 标志性双臂编织几何打造。内部运行 6 大官方协议的 Canonical IR 转换矩阵与同协议 Fast-Path 零损透传，429/5xx 自动故障转移并经 DuckDB 实时记录每笔流水。',
    descEn:
      'Modeled directly on AgentDeck’s woven Nexus geometry. Drives 6 official protocol codecs via Canonical IR with lossless same-protocol Fast-Path, automatic 429/5xx failover, and live DuckDB telemetry.',
    metrics: [
      { labelZh: '官方协议矩阵', labelEn: 'Official Protocols', value: '6 × 6' },
      { labelZh: '透传损耗', labelEn: 'Fast-Path Loss', value: '0%' },
      { labelZh: '自动故障切换', labelEn: 'Auto Failover', value: '429 / 5xx' },
    ],
  },
  {
    id: 'storage_stack',
    preset: 'storage',
    waferIndex: 0,
    labelZh: '五层原生数据晶圆',
    labelEn: '5-Layer Storage Wafers',
    badgeZh: 'Otter · Turso · Pebble · DuckDB · Zvec',
    badgeEn: 'Otter · Turso · Pebble · DuckDB · Zvec',
    titleZh: '本地重炮五层混合数据底座',
    titleEn: 'Five-Tier Embedded Native Storage Hub',
    descZh:
      '拖动下方「爆炸拆解」可逐层审视 5 块硅晶数据板：Otter v2 纳秒缓存、Turso Rust MVCC 并发写、Pebble v2 Zstd KV、DuckDB 2.0 LTS 列存分析与 Alibaba Zvec + SQLite FTS5 RRF 混合检索。',
    descEn:
      'Slide Explode to inspect all 5 silicon data blades: Otter v2 lock-free cache, Turso Rust MVCC, Pebble v2 Zstd KV, DuckDB 2.0 LTS OLAP, and Alibaba Zvec + SQLite FTS5 hybrid RRF search.',
    metrics: [
      { labelZh: 'C 盘 MFT 扫描', labelEn: 'NTFS MFT Scan', value: '2.35s / 317万' },
      { labelZh: 'WSL 扫描速度', labelEn: 'WSL Native Scan', value: '0.24s / 37.6万' },
      { labelZh: '凭据加密底座', labelEn: 'Vault Encryption', value: 'DPAPI + AES-GCM' },
    ],
  },
  {
    id: 'agent_orbit',
    preset: 'overview',
    labelZh: '8 大主力 Agent 星座',
    labelEn: '8 Flagship Agent Satellites',
    badgeZh: 'Windows + WSL + SSH',
    badgeEn: 'Windows + WSL + SSH',
    titleZh: '31 款 AI 智能体全形态统一纳管',
    titleEn: '31 AI Agents Across Win · WSL · SSH',
    descZh:
      '外环 8 枚卫星对应 Claude Code、Codex CLI、Gemini CLI、Grok Build、OpenCode、Kiro、Cursor、Antigravity 主力深度驱动，连同 23 款声明式长尾驱动实现零阻塞探测、保注释原子写入与精准客户端重载。',
    descEn:
      '8 orbital satellites represent deep drivers for Claude Code, Codex, Gemini, Grok Build, OpenCode, Kiro, Cursor, and Antigravity—plus 23 extended agents with comment-safe atomic writes and smart reload.',
    metrics: [
      { labelZh: '覆盖 Agent 总数', labelEn: 'Supported Agents', value: '31 款' },
      { labelZh: '内置中转预设', labelEn: 'Provider Presets', value: '22 家' },
      { labelZh: '官方命令速查', labelEn: 'Verified Commands', value: '178 条' },
    ],
  },
  {
    id: 'gpu_display',
    preset: 'workstation',
    labelZh: '原生 GPU 悬浮屏',
    labelEn: 'Native GPU Spatial Display',
    badgeZh: 'Go 1.27 + MyGo · 0 WebView2',
    badgeEn: 'Go 1.27 + MyGo · 0 WebView2',
    titleZh: '60/120fps 原生 GPU 工作台视窗',
    titleEn: '60/120fps Native GPU Workbench Viewport',
    descZh:
      '抛弃 Electron 与 WebView2 内存黑洞，采用纯 Go + MyGo 立即模式 GPU 渲染。内置 Ghostty VT 并发终端指挥塔、无限画布代码工作台、17 套护眼日夜主题与 16 种语言含阿拉伯语 RTL 无重启热切换。',
    descEn:
      'Zero Electron or WebView2 overhead. Immediate-mode Go + MyGo GPU rendering with Ghostty VT Terminal Commander, infinite canvas workspace, 17 eye-care themes, and 16 live languages including RTL.',
    metrics: [
      { labelZh: 'WebView2 依赖', labelEn: 'WebView2 Bloat', value: '0 MB' },
      { labelZh: '内置护眼主题', labelEn: 'Eye-Care Themes', value: '17 套' },
      { labelZh: '原生语言热切', labelEn: 'Live Languages', value: '16 语 + RTL' },
    ],
  },
]
