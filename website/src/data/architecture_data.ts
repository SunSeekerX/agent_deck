export interface StorageLayerSpec {
  id: string
  waferIndex: number
  tierCode: string
  engineName: string
  analogyZh: string
  analogyEn: string
  pathLabel: string
  accentHex: string
  titleZh: string
  titleEn: string
  descZh: string
  descEn: string
  metricZh: string
  metricEn: string
}

export const STORAGE_LAYERS = [
  {
    id: 'hot_cache',
    waferIndex: 0,
    tierCode: 'L1 · CACHE',
    engineName: 'Otter v2 + FastCache',
    analogyZh: '进程内 Redis 位',
    analogyEn: 'In-Process Redis Tier',
    pathLabel: 'RAM · Off-Heap Zero-GC',
    accentHex: '#38DCFA',
    titleZh: '无锁 S3-FIFO 热缓存层',
    titleEn: 'Lock-Free S3-FIFO Hot Cache',
    descZh:
      'Otter v2 无锁高命中率对象缓存叠加 FastCache 堆外零 GC 字节池，保证 60/120fps 列表筛选、Agent 指纹比对与图标绘制纳秒级零卡顿响应。',
    descEn:
      'Lock-free Otter v2 S3-FIFO object cache paired with off-heap zero-GC FastCache buffers for sub-microsecond UI filtering and frame-locked rendering.',
    metricZh: '纳秒级命中 · 零 GC 停顿',
    metricEn: 'Nanosecond Hit · Zero GC',
  },
  {
    id: 'core_tx',
    waferIndex: 1,
    tierCode: 'L2 · CORE DB',
    engineName: 'Turso Rust (tursogo)',
    analogyZh: 'MVCC 核心事务主库',
    analogyEn: 'MVCC Relational Core',
    pathLabel: 'core/agent_deck.db',
    accentHex: '#3B82F6',
    titleZh: 'MVCC 并发写核心关系库',
    titleEn: 'MVCC Concurrent Relational Store',
    descZh:
      '通过 purego 零头文件加载 Turso Rust 内核，消除传统 SQLite 单写者锁竞争；统一承载会话元数据、SSH 主机树、DPAPI 加密 OAuth 多账号保险库与配置变更审计。',
    descEn:
      'Loads Turso Rust via purego to eliminate single-writer lock contention, hosting session metadata, SSH topology, DPAPI encrypted OAuth vaults, and audit logs.',
    metricZh: '多协程并发写 · DPAPI 加密',
    metricEn: 'Concurrent MVCC · DPAPI Vault',
  },
  {
    id: 'kv_lsm',
    waferIndex: 2,
    tierCode: 'L3 · KV LSM',
    engineName: 'CockroachDB Pebble v2',
    analogyZh: '高吞吐持久化 KV 层',
    analogyEn: 'High-Throughput LSM KV',
    pathLabel: 'kv/pebble/',
    accentHex: '#818CF8',
    titleZh: 'Zstd 压缩 LSM-Tree 存储引擎',
    titleEn: 'Zstd Compressed LSM-Tree Engine',
    descZh:
      '承接高密度读写负载：zstd 实时压缩存储跨 Agent 对话详情缓存、多并发终端滚动落盘页与代理网关抓包缓冲，兼顾极高写入吞吐与极低磁盘膨胀。',
    descEn:
      'Handles high-write workloads with zstd compression for parsed session details, terminal scrollback paging, and gateway payload capture buffers.',
    metricZh: 'Zstd 实时压缩 · 顺序高吞吐',
    metricEn: 'Zstd Compression · High Write IOPS',
  },
  {
    id: 'columnar',
    waferIndex: 3,
    tierCode: 'L4 · OLAP',
    engineName: 'DuckDB 2.0 LTS',
    analogyZh: '本地 ClickHouse 列存位',
    analogyEn: 'Embedded ClickHouse OLAP',
    pathLabel: 'analytics/metrics.duckdb',
    accentHex: '#10B981',
    titleZh: '列存分析与 Parquet 冷归档',
    titleEn: 'Columnar Analytics & Parquet Archive',
    descZh:
      '静态链接 DuckDB 2.0 LTS，驱动协议网关请求流水、P50/P95 延迟分位、5h/7d 费用与缓存命中核算、SSH 监控时序与多线程测速历史，支持 ZSTD Parquet 冷归档。',
    descEn:
      'Statically linked DuckDB 2.0 LTS powers gateway telemetry, P50/P95 latency quantiles, 5h/7d token cost ledgers, SSH metrics, and ZSTD Parquet cold archives.',
    metricZh: 'P50/P95 毫秒聚合 · Parquet 归档',
    metricEn: 'Instant OLAP · ZSTD Parquet',
  },
  {
    id: 'hybrid_search',
    waferIndex: 4,
    tierCode: 'L5 · HYBRID',
    engineName: 'Alibaba Zvec + SQLite FTS5',
    analogyZh: '向量 + 倒排混合检索位',
    analogyEn: 'Vector + Trigram Hybrid Search',
    pathLabel: 'search/zvec/ + fallback_fts.db',
    accentHex: '#F59E0B',
    titleZh: 'Proxima HNSW + FTS5 RRF 混合召回',
    titleEn: 'Proxima HNSW + FTS5 RRF Fusion',
    descZh:
      'Alibaba Zvec Proxima 128 维语义向量索引与原生 C SQLite FTS5 trigram 精确倒排经 RRF 倒数排名融合，彻底消灭中文子串全表扫盘，毫秒召回跨 Agent 历史记忆。',
    descEn:
      'Fuses Alibaba Zvec Proxima 128-dim semantic vectors with native C SQLite FTS5 trigram indexing via RRF for instant exact CJK substring & semantic recall.',
    metricZh: '128 维语义 + 精确中文子串',
    metricEn: '128-d Semantic + CJK Substring',
  },
] as const satisfies readonly StorageLayerSpec[]

export interface ProtocolSpec {
  id: string
  name: string
  vendor: string
  accentHex: string
  endpoint: string
  streamFormat: string
  featuresZh: string
  featuresEn: string
}

export const OFFICIAL_PROTOCOLS = [
  {
    id: 'anthropic',
    name: 'Anthropic Messages',
    vendor: 'Claude',
    accentHex: '#F97316',
    endpoint: '/v1/messages',
    streamFormat: 'SSE message_start / content_block_delta',
    featuresZh: '支持 Extended Thinking、Prompt Caching、Tool Use 与无损 Fast-Path 透传',
    featuresEn: 'Extended Thinking, Prompt Caching, Tool Use & lossless Fast-Path passthrough',
  },
  {
    id: 'openai_responses',
    name: 'OpenAI Responses',
    vendor: 'Codex / OpenAI',
    accentHex: '#10B981',
    endpoint: '/v1/responses',
    streamFormat: 'SSE response.output_text.delta / function_call',
    featuresZh: '官方 Codex CLI 原生对齐：reasoning summary、apply_patch 工具与指令映射',
    featuresEn: 'Codex CLI native alignment: reasoning summary, apply_patch tools & instructions',
  },
  {
    id: 'openai_chat',
    name: 'OpenAI Chat Completions',
    vendor: 'OpenAI Compatible',
    accentHex: '#38DCFA',
    endpoint: '/v1/chat/completions',
    streamFormat: 'SSE chat.completion.chunk',
    featuresZh: '无缝桥接 22 家中转与本地 Ollama/vLLM，自动归一化 tool_calls 与 usage',
    featuresEn: 'Bridges 22 relay providers & local Ollama/vLLM with normalized tool_calls & usage',
  },
  {
    id: 'gemini',
    name: 'Google Gemini API',
    vendor: 'Gemini / Antigravity',
    accentHex: '#3B82F6',
    endpoint: '/v1beta/models/*:streamGenerateContent',
    streamFormat: 'SSE Candidates + Thought Parts',
    featuresZh: '对齐 systemInstruction、thought:true 思维链与三端认证轨道（公开 API / CCPA / Gateway）',
    featuresEn: 'Aligns systemInstruction, thought traces & multi-track Gemini/Antigravity auth',
  },
  {
    id: 'grok_responses',
    name: 'xAI Grok Responses',
    vendor: 'Grok Build',
    accentHex: '#E2E8F0',
    endpoint: 'cli-chat-proxy.grok.com/v1',
    streamFormat: 'SSE xAI Responses Stream',
    featuresZh: '官方 Grok Build CLI 协议与 OIDC 会话对齐，支持流式推理与多工具调用互转',
    featuresEn: 'Official Grok Build CLI & OIDC alignment with streaming reasoning translation',
  },
  {
    id: 'kiro',
    name: 'Kiro AWS EventStream',
    vendor: 'Kiro IDE / CLI',
    accentHex: '#A855F7',
    endpoint: 'AWS Binary EventStream',
    streamFormat: 'Framed EventStream -> Canonical IR',
    featuresZh: '支持 Social / IdC 认证识别与 Canonical IR 双向桥接，RawExtras 保留官方专有字段',
    featuresEn: 'Social / IdC auth detection with Canonical IR bridging and RawExtras preservation',
  },
] as const satisfies readonly ProtocolSpec[]

export interface ArchLayerRing {
  code: string
  path: string
  accentHex: string
  nameZh: string
  nameEn: string
  ruleZh: string
  ruleEn: string
  packages: readonly string[]
}

export const CONCENTRIC_LAYERS = [
  {
    code: 'L0',
    path: 'internal/kit/',
    accentHex: '#38DCFA',
    nameZh: '零业务原子基础件',
    nameEn: 'Zero-Domain Atomic Kit',
    ruleZh: '零上层依赖 · 仅含纯技术底座',
    ruleEn: 'Zero upward deps · pure foundational primitives',
    packages: [
      'i18n (16语 O(1))',
      'uistore (EventBus / Memo)',
      'formats (JSONC/TOML/YAML/.env)',
      'filelock (Restart Manager)',
      'secret_vault (DPAPI/AES-GCM)',
      'applog (崩溃落盘 + 脱敏)',
      'winicon (零 CGO 图标提取)',
      'syspower / netproxy / devnet',
    ],
  },
  {
    code: 'L1',
    path: 'internal/core/',
    accentHex: '#3B82F6',
    nameZh: '平台微内核与设计系统',
    nameEn: 'Microkernel & Design System',
    ruleZh: '仅依赖 L0 · 窄端口契约 + 17 套护眼主题',
    ruleEn: 'Depends only on L0 · Narrow host ports & 17 themes',
    packages: [
      'host (Feature / Port 契约)',
      'uikit (MyGo GPU 控件与主题)',
      'storage (五层数据底座 + Migration)',
      'config (域配置节注册与原子快照)',
      'env (Win + WSL + SSH 统一发现)',
      'updater (单整数版本 + SHA256 升级)',
      'diagnostics / telemetry / model',
    ],
  },
  {
    code: 'L2',
    path: 'internal/drivers/',
    accentHex: '#818CF8',
    nameZh: '双轴可插拔驱动层',
    nameEn: 'Dual-Axis Pluggable Drivers',
    ruleZh: '协议轴 × Agent 轴开闭注册 · 零业务页面',
    ruleEn: 'Protocol × Agent OCP registries · zero UI pages',
    packages: [
      'protocols/ir (Canonical IR + Fast-Path)',
      'protocols/{anthropic,openai,gemini,grok,kiro}',
      'agents/{claude,codex,gemini,grok,kiro,cursor,opencode,antigravity}',
      'agents/declarative (23 款长尾 Agent)',
      'terminal (ConPTY + Ghostty VT)',
      'ssh / git (Worktree) / sysnet',
    ],
  },
  {
    code: 'L3',
    path: 'internal/modules/',
    accentHex: '#10B981',
    nameZh: '20 垂直业务积木（零水平互引）',
    nameEn: '20 Vertical Feature Modules (Zero Cross-Imports)',
    ruleZh: '删 1 目录 + 删 1 行注册 = 干净移除功能且全仓编译全绿',
    ruleEn: 'Delete 1 folder + 1 line = cleanly remove feature with green build',
    packages: [
      'agents',
      'accounts',
      'sessions',
      'mcp_sync',
      'gateway',
      'quickstart',
      'terminal',
      'code_workspace',
      'chat',
      'cmd_guide',
      'cost_ledger',
      'ssh',
      'sftp',
      'env_manager',
      'network',
      'disk_lens',
      'software_manager',
      'win_tweak',
      'mcp_server',
      'settings',
    ],
  },
  {
    code: 'L4',
    path: 'internal/shell/',
    accentHex: '#F59E0B',
    nameZh: '极薄工作台外壳 (< 2,500 LOC)',
    nameEn: 'Ultra-Thin Workbench Shell (< 2,500 LOC)',
    ruleZh: '仅装配窗口、托盘、浮层栈与命令面板 · 零业务规则',
    ruleEn: 'Window, tray, overlay stack & command palette only · zero domain rules',
    packages: ['Window & Tray Host', 'OverlayStack Z-Order', 'Ctrl+K Command Palette', 'Global Notifications'],
  },
] as const satisfies readonly ArchLayerRing[]

export const SUPPORTED_LANGUAGES = [
  { code: 'zh-Hans', native: '简体中文' },
  { code: 'en', native: 'English' },
  { code: 'zh-Hant', native: '繁體中文' },
  { code: 'ja', native: '日本語' },
  { code: 'ko', native: '한국어' },
  { code: 'de', native: 'Deutsch' },
  { code: 'fr', native: 'Français' },
  { code: 'es', native: 'Español' },
  { code: 'pt-BR', native: 'Português' },
  { code: 'ru', native: 'Русский' },
  { code: 'it', native: 'Italiano' },
  { code: 'pl', native: 'Polski' },
  { code: 'vi', native: 'Tiếng Việt' },
  { code: 'id', native: 'Bahasa Indonesia' },
  { code: 'tr', native: 'Türkçe' },
  { code: 'ar', native: 'العربية (RTL)' },
] as const
