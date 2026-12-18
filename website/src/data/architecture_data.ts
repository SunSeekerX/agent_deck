export interface DeckLayerSpec {
  id: string
  waferIndex: number
  tierCode: string
  labelEn: string
  subtitleEn: string
  accentHex: string
}

export const DECK_LAYERS = [
  {
    id: 'agents',
    waferIndex: 0,
    tierCode: '01 · AGENTS',
    labelEn: 'Agent Configs',
    subtitleEn: 'WINDOWS · WSL · SSH',
    accentHex: '#38DCFA',
  },
  {
    id: 'terminal',
    waferIndex: 1,
    tierCode: '02 · TERMINAL',
    labelEn: 'Terminal Tower',
    subtitleEn: 'MULTI-AGENT · SPLIT',
    accentHex: '#3B82F6',
  },
  {
    id: 'gateway',
    waferIndex: 2,
    tierCode: '03 · GATEWAY',
    labelEn: 'Local Gateway',
    subtitleEn: 'ROUTING · FAILOVER',
    accentHex: '#818CF8',
  },
  {
    id: 'sessions',
    waferIndex: 3,
    tierCode: '04 · SESSIONS',
    labelEn: 'Session History',
    subtitleEn: 'SEARCH · RESUME',
    accentHex: '#10B981',
  },
  {
    id: 'toolkit',
    waferIndex: 4,
    tierCode: '05 · TOOLKIT',
    labelEn: 'Dev & System',
    subtitleEn: 'SSH · SFTP · DISK',
    accentHex: '#F59E0B',
  },
] as const satisfies readonly DeckLayerSpec[]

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
    streamFormat: 'SSE Messages',
    featuresZh: '支持思考过程、提示词缓存、工具调用与同协议直连转发',
    featuresEn: 'Extended thinking, prompt caching, tool use, and direct passthrough',
  },
  {
    id: 'openai_responses',
    name: 'OpenAI Responses',
    vendor: 'Codex / OpenAI',
    accentHex: '#10B981',
    endpoint: '/v1/responses',
    streamFormat: 'SSE Responses',
    featuresZh: '兼容 Codex CLI 请求规范、推理摘要与工具调用流式响应',
    featuresEn: 'Aligned with Codex CLI responses, reasoning summaries, and tool calls',
  },
  {
    id: 'openai_chat',
    name: 'OpenAI Chat Completions',
    vendor: 'OpenAI Compatible',
    accentHex: '#38DCFA',
    endpoint: '/v1/chat/completions',
    streamFormat: 'SSE Chat',
    featuresZh: '兼容主流中转站与本地 Ollama / vLLM，统一处理工具调用与用量统计',
    featuresEn: 'Connects relay providers and local Ollama/vLLM with tool calls and usage tracking',
  },
  {
    id: 'gemini',
    name: 'Google Gemini API',
    vendor: 'Gemini / Antigravity',
    accentHex: '#3B82F6',
    endpoint: '/v1beta/models/*:streamGenerateContent',
    streamFormat: 'SSE Candidates',
    featuresZh: '支持系统指令、思考内容与 Gemini / Antigravity 多种认证方式',
    featuresEn: 'Supports system instructions, thinking traces, and Gemini / Antigravity auth',
  },
  {
    id: 'grok_responses',
    name: 'xAI Grok Responses',
    vendor: 'Grok Build',
    accentHex: '#E2E8F0',
    endpoint: 'cli-chat-proxy.grok.com/v1',
    streamFormat: 'SSE xAI Responses',
    featuresZh: '兼容 Grok Build CLI 协议与登录态，支持流式输出与工具调用',
    featuresEn: 'Compatible with Grok Build CLI sessions, streaming reasoning, and tool calls',
  },
  {
    id: 'kiro',
    name: 'Kiro Protocol',
    vendor: 'Kiro IDE / CLI',
    accentHex: '#A855F7',
    endpoint: 'EventStream',
    streamFormat: 'Streaming Events',
    featuresZh: '支持 Kiro 认证识别与流式对话转换，完整保留工具调用上下文',
    featuresEn: 'Supports Kiro authentication and streaming translation with tool context',
  },
] as const satisfies readonly ProtocolSpec[]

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
