export interface ReleaseManifest {
  version: string
  channel: string
  publishedAt: string
  notes: string
  portableUrl: string
  portableSha256: string
  portableSizeBytes?: number
  installerUrl: string
  installerSha256: string
  installerSizeBytes?: number
}

export type ReleaseFetchErrorReason = 'network' | 'http' | 'invalid_manifest'

export type ReleaseFetchResult =
  | {
      status: 'ready'
      manifest: ReleaseManifest
      feedUrl: string
    }
  | {
      status: 'error'
      reason: ReleaseFetchErrorReason
      httpStatus?: number
      feedUrl: string
    }

export type ReleaseFeedState = { status: 'loading' } | ReleaseFetchResult

export const DEFAULT_RELEASE_BASE_URL = 'https://ossacc.itssx.com/releases/agent_deck'
export const GITHUB_REPO_URL = 'https://github.com/SunSeekerX/agent_deck'
export const GITHUB_RELEASES_URL = `${GITHUB_REPO_URL}/releases`

export function isValidSha256Hex(raw: unknown): raw is string {
  if (typeof raw !== 'string') return false
  return /^[0-9a-f]{64}$/i.test(raw.trim())
}

export function formatFileSizeMB(bytes: number | undefined): string {
  if (typeof bytes !== 'number' || !Number.isFinite(bytes) || bytes <= 0) {
    return ''
  }
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

export function extractFileName(fileOrUrl: string): string {
  const cleaned = fileOrUrl.split(/[?#]/)[0]
  const idx = cleaned.lastIndexOf('/')
  const rawName = idx >= 0 ? cleaned.slice(idx + 1) : cleaned
  try {
    return decodeURIComponent(rawName)
  } catch {
    return rawName
  }
}

export function applyVersionText(text: string, version: string | null): string {
  if (version) {
    return text.replace(/\bV1\b/g, `V${version}`).replace(/\bv1\b/g, `v${version}`)
  }
  return text
    .replace(/\bRELEASE V1\b/g, 'LATEST RELEASE')
    .replace(/\s*\bv1\b\s*/gi, ' ')
    .replace(/\s{2,}/g, ' ')
    .trim()
}

export function getReleaseBaseUrl(): string {
  const metaEnv = (import.meta as unknown as { env?: Record<string, string | undefined> }).env
  const configured = metaEnv?.VITE_RELEASE_BASE_URL
  if (configured && configured.trim().length > 0) {
    return configured.trim().replace(/\/+$/, '')
  }
  return DEFAULT_RELEASE_BASE_URL
}

export function buildDownloadHref(fileOrUrl: string, baseUrl?: string): string {
  const trimmed = fileOrUrl.trim()
  if (/^https?:\/\//i.test(trimmed)) {
    return trimmed
  }
  const resolvedBase = (baseUrl ?? getReleaseBaseUrl()).replace(/\/+$/, '')
  return `${resolvedBase}/${trimmed.replace(/^\/+/, '')}`
}

// 严格解析并校验远端清单：缺少或非法 64 位 SHA256 时直接判定清单无效，绝不拼接旧版本哈希或旧版本体积
export function parseReleaseManifest(data: unknown, baseUrl?: string): ReleaseManifest | null {
  if (!data || typeof data !== 'object') {
    return null
  }
  const obj = data as Partial<ReleaseManifest>
  const version = String(obj.version ?? '')
    .trim()
    .replace(/^v/i, '')
  const portableRaw = typeof obj.portableUrl === 'string' ? obj.portableUrl.trim() : ''
  const installerRaw = typeof obj.installerUrl === 'string' ? obj.installerUrl.trim() : ''

  if (!version || !portableRaw || !installerRaw) {
    return null
  }
  if (!isValidSha256Hex(obj.portableSha256) || !isValidSha256Hex(obj.installerSha256)) {
    return null
  }

  const portableBytes = Number(obj.portableSizeBytes)
  const installerBytes = Number(obj.installerSizeBytes)

  return {
    version,
    channel: typeof obj.channel === 'string' && obj.channel.trim() ? obj.channel.trim() : 'stable',
    publishedAt: typeof obj.publishedAt === 'string' ? obj.publishedAt.trim() : '',
    notes: typeof obj.notes === 'string' ? obj.notes.trim() : '',
    portableUrl: buildDownloadHref(portableRaw, baseUrl),
    portableSha256: obj.portableSha256.trim().toLowerCase(),
    portableSizeBytes: Number.isFinite(portableBytes) && portableBytes > 0 ? portableBytes : undefined,
    installerUrl: buildDownloadHref(installerRaw, baseUrl),
    installerSha256: obj.installerSha256.trim().toLowerCase(),
    installerSizeBytes: Number.isFinite(installerBytes) && installerBytes > 0 ? installerBytes : undefined,
  }
}

export async function fetchLatestReleaseManifest(
  signal?: AbortSignal,
  options?: { baseUrl?: string; fetchImpl?: typeof fetch }
): Promise<ReleaseFetchResult> {
  const baseUrl = (options?.baseUrl ?? getReleaseBaseUrl()).replace(/\/+$/, '')
  const feedUrl = `${baseUrl}/update-windows-amd64.json`
  const fetchFn = options?.fetchImpl ?? fetch

  try {
    const res = await fetchFn(feedUrl, {
      cache: 'no-cache',
      signal,
    })
    if (!res.ok) {
      return {
        status: 'error',
        reason: 'http',
        httpStatus: res.status,
        feedUrl,
      }
    }
    const raw: unknown = await res.json()
    const parsed = parseReleaseManifest(raw, baseUrl)
    if (!parsed) {
      return {
        status: 'error',
        reason: 'invalid_manifest',
        feedUrl,
      }
    }
    return {
      status: 'ready',
      manifest: parsed,
      feedUrl,
    }
  } catch {
    return {
      status: 'error',
      reason: 'network',
      feedUrl,
    }
  }
}

export interface CliCommandExample {
  id: string
  command: string
  zhLabel: string
  enLabel: string
}

export const CLI_QUICK_COMMANDS = [
  {
    id: 'portable',
    command: '.\\agent_deck.exe --portable',
    zhLabel: '绿色便携模式（全部配置/数据库/缓存/日志隔离在同目录 .\\data\\）',
    enLabel: 'Portable mode (isolates all config, DBs, cache & logs inside .\\data\\)',
  },
  {
    id: 'demo',
    command: '.\\agent_deck.exe --demo --theme dark',
    zhLabel: '隔离演示模式启动深邃曜石主题，零触碰本机真实 Agent 配置',
    enLabel: 'Launch isolated demo mode in Obsidian Night without touching real configs',
  },
  {
    id: 'module',
    command: '.\\agent_deck.exe --module terminal',
    zhLabel: '启动直达多 Agent 并发终端指挥塔（支持 agents / gateway / sessions / disk 等）',
    enLabel: 'Jump straight into Terminal Commander (supports agents / gateway / sessions / disk)',
  },
  {
    id: 'mcp_serve',
    command: '.\\agent_deck.exe mcp-serve',
    zhLabel: '启用内置只读本地 MCP Server（stdio 传输，向外部 AI 提供跨 Agent 记忆检索）',
    enLabel: 'Run built-in read-only local MCP Server (stdio) for cross-agent memory recall',
  },
] as const satisfies readonly CliCommandExample[]
