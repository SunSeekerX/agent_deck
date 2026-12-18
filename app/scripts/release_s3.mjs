#!/usr/bin/env node
// AgentDeck 零依赖 S3 / RustFS 一键发布与版本留存脚本
// 用法：
//   node app/scripts/release_s3.mjs                        # 极限压缩打包 + 自动建桶/策略 + 上传 + 保留最近 3 版
//   node app/scripts/release_s3.mjs --bump                 # 版本号 +1 后完整发布
//   node app/scripts/release_s3.mjs --skip-build           # 直接上传已有 dist/ 产物并清理旧版
//   node app/scripts/release_s3.mjs --with-test            # 带全量单元测试门禁发布
//   node app/scripts/release_s3.mjs --fast                 # 跳过 LZMA 极限压缩，用极速打包发布
//   node app/scripts/release_s3.mjs --notes "更新说明"      # 自定义本次发布说明
//   node app/scripts/release_s3.mjs --keep 3               # 指定保留最近版本数（默认 3）
//   node app/scripts/release_s3.mjs --timeout-sec 1200     # 本地打包子进程总超时（默认 1200 秒，由 Windows Job Object 托管）
//   node app/scripts/release_s3.mjs --skip-bucket-config   # 跳过自动写 Bucket Policy/CORS（仅当管理员已在控制台配好时显式使用）
//   node app/scripts/release_s3.mjs --overwrite-incomplete # 兼容旧命令，仅进行同内容续传，不再删除或覆盖文件
//   node app/scripts/release_s3.mjs --init-bucket-only     # 仅检查建桶 + 配置公开只读策略与 CORS
//   node app/scripts/release_s3.mjs --prune-only           # 仅按保留策略清理旧版本目录（自动保护根清单引用的生效版本）
//   node app/scripts/release_s3.mjs --rollback 2           # 校验完整保留的远端 v2 后回滚切换，不依赖本地构建产物
//   node app/scripts/release_s3.mjs --dry-run              # 安全演练模式，不执行任何远端写操作

import crypto from 'node:crypto'
import fs from 'node:fs'
import http from 'node:http'
import https from 'node:https'
import path from 'node:path'
import { spawn, spawnSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import { ReleaseStore, reuseImmutableFile, reuseImmutableText, runWithConcurrency } from './release_store.mjs'

const __filename = fileURLToPath(import.meta.url)
const __dirname = path.dirname(__filename)
const ROOT_DIR = path.resolve(__dirname, '..', '..')

export const DEFAULTS = Object.freeze({
  endpoint: '',
  publicBaseUrl: 'https://ossacc.itssx.com',
  bucket: 'releases',
  prefix: 'agent_deck',
  region: 'us-east-1',
  forcePathStyle: true,
  keepVersions: 3,
  deltasCount: 3,
  corsOrigins: '*',
  buildTimeoutSec: 1200,
  skipBucketConfig: false,
})

const PORTABLE_ARTIFACT_NAME = (ver) => `agent_deck_v${ver}_win64_portable.zip`
const INSTALLER_ARTIFACT_NAME = (ver) => `agent_deck_v${ver}_win64_setup.exe`
const DELTA_ARTIFACT_NAME = (fromVer, toVer) => `agent_deck_v${fromVer}_to_v${toVer}_win64.delta`
const LEGACY_PORTABLE_ARTIFACT_NAME = (ver) => `agent_deck_v${ver}_windows_amd64_portable.zip`
const LEGACY_INSTALLER_ARTIFACT_NAME = (ver) => `agent_deck_v${ver}_windows_amd64_setup.exe`

function isManagedVersionArtifactName(ver, fileName) {
  if (ALL_MANAGED_VERSION_ARTIFACTS(ver).includes(fileName)) return true
  const deltaRe = new RegExp(`^agent_deck_v\\d+_to_v${String(ver)}_win64\\.delta$`)
  return deltaRe.test(fileName)
}

const VERSION_ARTIFACTS = (ver) => [
  PORTABLE_ARTIFACT_NAME(ver),
  INSTALLER_ARTIFACT_NAME(ver),
  'SHA256SUMS.txt',
  'update-windows-amd64.json',
]

const LEGACY_VERSION_ARTIFACTS = (ver) => [
  LEGACY_PORTABLE_ARTIFACT_NAME(ver),
  LEGACY_INSTALLER_ARTIFACT_NAME(ver),
  'SHA256SUMS.txt',
  'update-windows-amd64.json',
]

const ALL_MANAGED_VERSION_ARTIFACTS = (ver) => [
  ...new Set([...VERSION_ARTIFACTS(ver), ...LEGACY_VERSION_ARTIFACTS(ver)]),
]

// 解析简单 .env 文件（忽略注释行与空行，支持单/双引号包裹）
export function parseEnvFile(content) {
  const result = {}
  for (const rawLine of String(content || '').split(/\r?\n/)) {
    const line = rawLine.trim()
    if (!line || line.startsWith('#')) continue
    const eqIdx = line.indexOf('=')
    if (eqIdx <= 0) continue
    const key = line.slice(0, eqIdx).trim()
    let val = line.slice(eqIdx + 1).trim()
    if (
      (val.startsWith('"') && val.endsWith('"') && val.length >= 2) ||
      (val.startsWith("'") && val.endsWith("'") && val.length >= 2)
    ) {
      val = val.slice(1, -1)
    }
    if (key) result[key] = val
  }
  return result
}

// 规范化 S3 端点，避免误填 RustFS Web 控制台后缀
export function normalizeS3Endpoint(raw) {
  let trimmed = String(raw || '').trim().replace(/\/+$/, '')
  if (!trimmed) return ''
  trimmed = trimmed.replace(/\/rustfs\/console$/i, '')
  if (!/^https?:\/\//i.test(trimmed)) {
    trimmed = `https://${trimmed}`
  }
  return trimmed
}

// 严格按 AWS SigV4 RFC 3986 规范编码单个路径段或参数
export function encodeRfc3986(str) {
  return encodeURIComponent(String(str)).replace(
    /[!'()*]/g,
    (ch) => `%${ch.charCodeAt(0).toString(16).toUpperCase()}`
  )
}

// 对原始未编码路径按段编码（不二次编码已编码字符时请先使用 safeDecodeSegment）
export function encodeS3Path(rawPath) {
  return String(rawPath || '/')
    .split('/')
    .map((seg) => encodeRfc3986(seg))
    .join('/')
}

function safeDecodeSegment(seg) {
  try {
    return decodeURIComponent(seg)
  } catch {
    return seg
  }
}

// 对 URL.pathname（已由 WHATWG URL 做过一次 percent-encoding）按段规范化为严格单次 RFC 3986 编码
export function canonicalizeUrlPathname(urlPathname) {
  const raw = String(urlPathname || '/')
  return raw
    .split('/')
    .map((seg) => encodeRfc3986(safeDecodeSegment(seg)))
    .join('/')
}

// 构造公网 URL（对路径段做精确一次 RFC 3986 编码，确保与 S3 上传键名字节级一致）
export function joinEncodedUrl(baseUrl, ...segments) {
  const cleanBase = String(baseUrl || '').replace(/\/+$/, '')
  const encodedParts = []
  for (const seg of segments) {
    if (seg === undefined || seg === null) continue
    for (const part of String(seg).split('/')) {
      if (!part) continue
      encodedParts.push(encodeRfc3986(part))
    }
  }
  return encodedParts.length > 0 ? `${cleanBase}/${encodedParts.join('/')}` : cleanBase
}

export function buildCanonicalQueryString(queryObj) {
  if (!queryObj || typeof queryObj !== 'object') return ''
  const pairs = []
  for (const [k, v] of Object.entries(queryObj)) {
    if (v === undefined || v === null) continue
    pairs.push([encodeRfc3986(k), encodeRfc3986(v === true ? '' : String(v))])
  }
  pairs.sort((a, b) => (a[0] === b[0] ? (a[1] < b[1] ? -1 : a[1] > b[1] ? 1 : 0) : a[0] < b[0] ? -1 : 1))
  return pairs.map(([k, v]) => `${k}=${v}`).join('&')
}

function sha256Hex(data) {
  return crypto.createHash('sha256').update(data).digest('hex')
}

function hmacSha256(key, data) {
  return crypto.createHmac('sha256', key).update(data).digest()
}

function md5Base64(data) {
  return crypto.createHash('md5').update(data).digest('base64')
}

// 生成 AWS Signature V4 请求头（支持 rawPathname 或已由 URL 编码过的 url，绝不重复编码 %20 / 中文）
export function signAwsV4({
  method,
  url,
  rawPathname = null,
  query,
  headers = {},
  payloadHash,
  accessKey,
  secretKey,
  region = DEFAULTS.region,
  service = 's3',
  now = new Date(),
}) {
  const parsed = new URL(url)
  const amzDate = now.toISOString().replace(/[:-]|\.\d{3}/g, '')
  const dateStamp = amzDate.slice(0, 8)

  const isDefaultPort =
    (parsed.protocol === 'https:' && (!parsed.port || parsed.port === '443')) ||
    (parsed.protocol === 'http:' && (!parsed.port || parsed.port === '80'))
  const hostHeader = isDefaultPort ? parsed.hostname : `${parsed.hostname}:${parsed.port}`

  const normalized = new Map()
  for (const [k, v] of Object.entries(headers)) {
    if (v === undefined || v === null) continue
    normalized.set(k.toLowerCase(), String(v).trim().replace(/\s+/g, ' '))
  }
  normalized.set('host', hostHeader)
  normalized.set('x-amz-date', amzDate)
  normalized.set('x-amz-content-sha256', payloadHash)

  const sortedKeys = Array.from(normalized.keys()).sort()
  const canonicalHeaders = sortedKeys.map((k) => `${k}:${normalized.get(k)}\n`).join('')
  const signedHeaders = sortedKeys.join(';')

  const canonicalUri = rawPathname !== null ? encodeS3Path(rawPathname) : canonicalizeUrlPathname(parsed.pathname || '/')
  const canonicalQuery = buildCanonicalQueryString(query)
  const canonicalRequest = [
    method.toUpperCase(),
    canonicalUri,
    canonicalQuery,
    canonicalHeaders,
    signedHeaders,
    payloadHash,
  ].join('\n')

  const credentialScope = `${dateStamp}/${region}/${service}/aws4_request`
  const stringToSign = ['AWS4-HMAC-SHA256', amzDate, credentialScope, sha256Hex(canonicalRequest)].join('\n')

  const kDate = hmacSha256(`AWS4${secretKey}`, dateStamp)
  const kRegion = hmacSha256(kDate, region)
  const kService = hmacSha256(kRegion, service)
  const kSigning = hmacSha256(kService, 'aws4_request')
  const signature = crypto.createHmac('sha256', kSigning).update(stringToSign).digest('hex')

  const outHeaders = {}
  for (const [k, v] of normalized.entries()) {
    outHeaders[k] = v
  }
  outHeaders.authorization = `AWS4-HMAC-SHA256 Credential=${accessKey}/${credentialScope}, SignedHeaders=${signedHeaders}, Signature=${signature}`

  return {
    headers: outHeaders,
    canonicalUri,
    pathWithQuery: canonicalQuery ? `${canonicalUri}?${canonicalQuery}` : canonicalUri,
  }
}

function decodeXmlEntities(str) {
  return String(str || '')
    .replace(/&amp;/g, '&')
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&quot;/g, '"')
    .replace(/&apos;/g, "'")
}

// 解析 S3 ListObjectsV2 XML 响应
export function parseListObjectsV2Xml(xml) {
  const objects = []
  const blockRe = /<Contents>([\s\S]*?)<\/Contents>/g
  let match
  while ((match = blockRe.exec(xml)) !== null) {
    const block = match[1]
    const keyMatch = /<Key>([\s\S]*?)<\/Key>/.exec(block)
    const sizeMatch = /<Size>(\d+)<\/Size>/.exec(block)
    if (keyMatch) {
      objects.push({
        key: decodeXmlEntities(keyMatch[1]),
        size: sizeMatch ? Number(sizeMatch[1]) : 0,
      })
    }
  }
  const truncatedMatch = /<IsTruncated>(true|false)<\/IsTruncated>/i.exec(xml)
  const nextTokenMatch = /<NextContinuationToken>([\s\S]*?)<\/NextContinuationToken>/.exec(xml)
  return {
    objects,
    isTruncated: truncatedMatch ? truncatedMatch[1].toLowerCase() === 'true' : false,
    nextContinuationToken: nextTokenMatch ? decodeXmlEntities(nextTokenMatch[1]) : '',
  }
}

// 解析版本正整数
export function parseStrictPositiveVersion(raw) {
  const s = String(raw ?? '').trim().replace(/^v/i, '')
  if (!/^\d+$/.test(s)) return null
  const num = Number.parseInt(s, 10)
  return Number.isSafeInteger(num) && num > 0 ? num : null
}

// 从发布清单中提取所有被引用的版本号（version 字段 + portableUrl/installerUrl 路径中的 /v<N>/）
export function extractReferencedVersionsFromManifest(manifest, prefix = DEFAULTS.prefix) {
  const versions = new Set()
  if (!manifest || typeof manifest !== 'object') return []
  const declared = parseStrictPositiveVersion(manifest.version)
  if (declared !== null) versions.add(declared)

  const cleanPrefix = String(prefix || '').replace(/^\/+|\/+$/g, '')
  const segPattern = cleanPrefix
    ? new RegExp(`(?:^|/)${cleanPrefix.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}/v(\\d+)/`)
    : /(?:^|\/)v(\d+)\//

  for (const field of [manifest.portableUrl, manifest.installerUrl]) {
    if (typeof field !== 'string' || !field.trim()) continue
    let candidate = field.trim()
    try {
      if (/^https?:\/\//i.test(candidate)) {
        candidate = decodeURIComponent(new URL(candidate).pathname)
      } else {
        candidate = decodeURIComponent(candidate)
      }
    } catch {
      // 保留原始文本继续匹配
    }
    const m = segPattern.exec(candidate)
    if (m) {
      const v = parseStrictPositiveVersion(m[1])
      if (v !== null) versions.add(v)
    }
  }
  return Array.from(versions).sort((a, b) => b - a)
}

// 判断某版本目录是否具备全部 4 个正式发布文件（同时兼容新版 win64 与历史 windows_amd64 命名）
export function isCompleteVersionFiles(verNum, relativeFilesSet) {
  return (
    VERSION_ARTIFACTS(verNum).every((name) => relativeFilesSet.has(name)) ||
    LEGACY_VERSION_ARTIFACTS(verNum).every((name) => relativeFilesSet.has(name))
  )
}

// 规划历史版本留存与清理方案：
// 1. 仅识别 <prefix>/v<正整数>/，绝不误删根目录清单或非版本目录（如 feeds/）；
// 2. 只有具备完整 4 件套的版本目录才计入「最近 keepVersions 个正式版本」；残缺目录绝不挤掉线上正式版本；
// 3. 强制保护根清单当前生效版本（liveVersions），同时保证最终保留的正式版本数严格 <= keepVersions（除非 liveVersions 本身超数）。
export function planVersionPrune(
  objects,
  { prefix = DEFAULTS.prefix, keepVersions = 3, protectVersion = null, liveVersions = [] }
) {
  const cleanPrefix = String(prefix || '').replace(/^\/+|\/+$/g, '')
  const versionRe = cleanPrefix
    ? new RegExp(`^${cleanPrefix.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}/v(\\d+)/(.+)$`)
    : /^v(\d+)\/(.+)$/

  const byVersion = new Map()
  const filesByVersion = new Map()
  for (const obj of objects) {
    const m = versionRe.exec(obj.key)
    if (!m) continue
    const verNum = parseStrictPositiveVersion(m[1])
    if (verNum === null || m[1] !== String(verNum)) continue
    if (!byVersion.has(verNum)) {
      byVersion.set(verNum, [])
      filesByVersion.set(verNum, new Set())
    }
    byVersion.get(verNum).push(obj)
    filesByVersion.get(verNum).add(m[2])
  }

  const allVersionsDesc = Array.from(byVersion.keys()).sort((a, b) => b - a)
  const completeVersionsDesc = allVersionsDesc.filter((v) => isCompleteVersionFiles(v, filesByVersion.get(v)))
  const incompleteVersionsDesc = allVersionsDesc.filter((v) => !isCompleteVersionFiles(v, filesByVersion.get(v)))

  const keepCount = Math.max(1, Number.parseInt(String(keepVersions), 10) || 3)
  const mandatoryKeep = new Set()

  for (const lv of Array.isArray(liveVersions) ? liveVersions : []) {
    const n = parseStrictPositiveVersion(lv)
    if (n !== null && byVersion.has(n)) mandatoryKeep.add(n)
  }
  const protectedNum = parseStrictPositiveVersion(protectVersion)
  if (protectedNum !== null && byVersion.has(protectedNum)) {
    mandatoryKeep.add(protectedNum)
  }

  // 先保底放进必须保护的线上活版本，再按完整版本降序填满 keepCount，严格不超过 keepCount
  const keepSet = new Set(mandatoryKeep)
  for (const v of completeVersionsDesc) {
    if (keepSet.size >= keepCount) break
    keepSet.add(v)
  }

  // 仅清理超出保留集的「完整历史版本」；对于未完成上传的残缺目录，绝不占名额也不误删可能仍在并发上传中的目录
  const keptVersions = completeVersionsDesc.filter((v) => keepSet.has(v))
  for (const v of mandatoryKeep) {
    if (!keptVersions.includes(v)) keptVersions.push(v)
  }
  keptVersions.sort((a, b) => b - a)

  const prunedVersions = completeVersionsDesc.filter((v) => !keepSet.has(v))
  const deleteObjects = []
  let deleteBytes = 0
  for (const v of prunedVersions) {
    for (const obj of byVersion.get(v)) {
      const base = cleanPrefix ? `${cleanPrefix}/v${v}/` : `v${v}/`
      if (!isManagedVersionArtifactName(v, obj.key.slice(base.length))) continue
      deleteObjects.push(obj)
      deleteBytes += obj.size || 0
    }
  }

  return {
    keptVersions,
    prunedVersions,
    incompleteVersions: incompleteVersionsDesc,
    deleteObjects,
    deleteBytes,
  }
}

// 构造规范化的发布清单（确保 portableUrl / installerUrl / deltas 指向公网单次编码绝对 URL 且包含精确字节数、SHA256 与可选 Ed25519 签名）
export function buildNormalizedManifest(
  rawManifest,
  { version, publicVersionBaseUrl, portableFile, installerFile, deltaFiles = [] }
) {
  const out = {
    version: String(version),
    channel: rawManifest?.channel || 'stable',
    publishedAt: rawManifest?.publishedAt || new Date().toISOString().replace(/\.\d{3}Z$/, 'Z'),
    notes:
      rawManifest?.notes ||
      `AgentDeck v${version}：五层本地高性能数据底座（Otter/FastCache + Turso MVCC + Pebble v2 + DuckDB 2.0 LTS + Zvec Proxima）与平滑双形态升级体系。`,
    portableUrl: joinEncodedUrl(publicVersionBaseUrl, portableFile.name),
    portableSha256: portableFile.sha256,
    portableSizeBytes: portableFile.sizeBytes,
    ...(portableFile.signature ? { portableSignature: portableFile.signature } : {}),
    installerUrl: joinEncodedUrl(publicVersionBaseUrl, installerFile.name),
    installerSha256: installerFile.sha256,
    installerSizeBytes: installerFile.sizeBytes,
    ...(installerFile.signature ? { installerSignature: installerFile.signature } : {}),
  }
  if (Array.isArray(deltaFiles) && deltaFiles.length > 0) {
    out.deltas = deltaFiles.map((d) => ({
      fromVersion: String(d.fromVersion),
      url: joinEncodedUrl(publicVersionBaseUrl, d.name),
      sha256: d.sha256,
      sizeBytes: d.sizeBytes,
      ...(d.signature ? { signature: d.signature } : {}),
    }))
  }
  return out
}

export function buildPublicReadPolicy(bucket) {
  return JSON.stringify(
    {
      Version: '2012-10-17',
      Statement: [
        {
          Sid: 'PublicReadReleaseObjectsOnly',
          Effect: 'Allow',
          Principal: '*',
          Action: ['s3:GetObject'],
          Resource: [`arn:aws:s3:::${bucket}/*`],
        },
      ],
    },
    null,
    2
  )
}

export function buildCorsXml(originsRaw) {
  const origins = String(originsRaw || '*')
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean)
  const list = origins.length > 0 ? origins : ['*']
  const originTags = list.map((o) => `    <AllowedOrigin>${o}</AllowedOrigin>`).join('\n')
  return [
    '<?xml version="1.0" encoding="UTF-8"?>',
    '<CORSConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/">',
    '  <CORSRule>',
    originTags,
    '    <AllowedMethod>GET</AllowedMethod>',
    '    <AllowedMethod>HEAD</AllowedMethod>',
    '    <AllowedHeader>*</AllowedHeader>',
    '    <ExposeHeader>ETag</ExposeHeader>',
    '    <ExposeHeader>Content-Length</ExposeHeader>',
    '    <ExposeHeader>Accept-Ranges</ExposeHeader>',
    '    <MaxAgeSeconds>86400</MaxAgeSeconds>',
    '  </CORSRule>',
    '</CORSConfiguration>',
    '',
  ].join('\n')
}

const SHA256_HEX_RE = /^[0-9a-f]{64}$/i
const UPLOAD_CONCURRENCY = 4

async function computeFileSha256(filePath) {
  return new Promise((resolve, reject) => {
    const hash = crypto.createHash('sha256')
    const stream = fs.createReadStream(filePath, { highWaterMark: 256 * 1024 })
    stream.on('data', (chunk) => hash.update(chunk))
    stream.on('error', reject)
    stream.on('end', () => resolve(hash.digest('hex')))
  })
}

export function parseSha256Sums(content) {
  const map = new Map()
  for (const rawLine of String(content || '').split(/\r?\n/)) {
    const line = rawLine.trim()
    if (!line) continue
    const m = /^([0-9a-f]{64})\s+\*?(.+)$/i.exec(line)
    if (m) {
      map.set(m[2].trim(), m[1].toLowerCase())
    }
  }
  return map
}

export async function resolveDistArtifacts({
  distDir,
  version,
  rawManifest = {},
  skipBuild = false,
  buildStartedAtMs = 0,
  hashFile = computeFileSha256,
}) {
  const portableName = PORTABLE_ARTIFACT_NAME(version)
  const installerName = INSTALLER_ARTIFACT_NAME(version)
  const portablePath = path.join(distDir, portableName)
  const installerPath = path.join(distDir, installerName)

  for (const p of [portablePath, installerPath]) {
    if (!fs.existsSync(p)) {
      throw new Error(`找不到发布产物: ${p}（请去掉 --skip-build 或先执行 npm run pkg:small）`)
    }
  }

  const portableStat = fs.statSync(portablePath)
  const installerStat = fs.statSync(installerPath)

  // 仅当本次流水线刚完成本地打包，且 SHA256SUMS.txt 与清单中的哈希、体积、修改时间均一致时复用，跳过重复读盘哈希。
  let reusedSums = false
  let portableSha = ''
  let installerSha = ''
  const sumsPath = path.join(distDir, 'SHA256SUMS.txt')
  if (!skipBuild && fs.existsSync(sumsPath)) {
    const sumsStat = fs.statSync(sumsPath)
    const sumsFresh =
      sumsStat.mtimeMs >= buildStartedAtMs - 2000 &&
      portableStat.mtimeMs <= sumsStat.mtimeMs + 2000 &&
      installerStat.mtimeMs <= sumsStat.mtimeMs + 2000
    if (sumsFresh) {
      const sumsMap = parseSha256Sums(fs.readFileSync(sumsPath, 'utf8').replace(/^\uFEFF/, ''))
      const sumP = sumsMap.get(portableName) || ''
      const sumI = sumsMap.get(installerName) || ''
      const manifestP = typeof rawManifest?.portableSha256 === 'string' ? rawManifest.portableSha256.trim().toLowerCase() : ''
      const manifestI = typeof rawManifest?.installerSha256 === 'string' ? rawManifest.installerSha256.trim().toLowerCase() : ''
      const sizesMatch =
        Number(rawManifest?.portableSizeBytes) === portableStat.size &&
        Number(rawManifest?.installerSizeBytes) === installerStat.size
      if (
        SHA256_HEX_RE.test(sumP) &&
        SHA256_HEX_RE.test(sumI) &&
        sumP === manifestP &&
        sumI === manifestI &&
        sizesMatch
      ) {
        portableSha = sumP
        installerSha = sumI
        reusedSums = true
      }
    }
  }

  if (!reusedSums) {
    ;[portableSha, installerSha] = await Promise.all([hashFile(portablePath), hashFile(installerPath)])
  }

  return {
    portableFile: {
      name: portableName,
      path: portablePath,
      sizeBytes: portableStat.size,
      sha256: portableSha,
    },
    installerFile: {
      name: installerName,
      path: installerPath,
      sizeBytes: installerStat.size,
      sha256: installerSha,
    },
    reusedSums,
  }
}

function formatMB(bytes) {
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`
}

export class S3Client {
  constructor(cfg) {
    this.endpoint = normalizeS3Endpoint(cfg.endpoint)
    this.bucket = cfg.bucket
    this.region = cfg.region || DEFAULTS.region
    this.forcePathStyle = cfg.forcePathStyle !== false
    this.accessKey = cfg.accessKey
    this.secretKey = cfg.secretKey
    this.retryDelayMs = typeof cfg.retryDelayMs === 'number' ? cfg.retryDelayMs : 1500
    this.requestTimeoutMs = typeof cfg.requestTimeoutMs === 'number' ? cfg.requestTimeoutMs : 10 * 60 * 1000
    this.httpAgent = new http.Agent({ keepAlive: true, maxSockets: 8, keepAliveMsecs: 30_000 })
    this.httpsAgent = new https.Agent({ keepAlive: true, maxSockets: 8, keepAliveMsecs: 30_000 })
  }

  close() {
    this.httpAgent?.destroy()
    this.httpsAgent?.destroy()
  }

  buildTarget(objectKey = '') {
    const ep = new URL(this.endpoint)
    const cleanKey = String(objectKey || '').replace(/^\/+/, '')
    if (this.forcePathStyle) {
      const basePath = ep.pathname
        .replace(/\/+$/, '')
        .split('/')
        .map((s) => safeDecodeSegment(s))
        .join('/')
      const rawPathname = cleanKey ? `${basePath}/${this.bucket}/${cleanKey}` : `${basePath}/${this.bucket}`
      const encodedPathname = encodeS3Path(rawPathname)
      return {
        url: `${ep.origin}${encodedPathname}`,
        rawPathname,
      }
    }
    const host = `${this.bucket}.${ep.host}`
    const rawPathname = cleanKey ? `/${cleanKey}` : '/'
    const encodedPathname = encodeS3Path(rawPathname)
    return {
      url: `${ep.protocol}//${host}${encodedPathname}`,
      rawPathname,
    }
  }

  buildUrl(objectKey = '') {
    return this.buildTarget(objectKey).url
  }

  async request({
    method,
    objectKey = '',
    query = {},
    headers = {},
    body = null,
    bodyFilePath = null,
    onProgress = null,
    expectedSha256 = '',
    expectedSizeBytes = null,
    attachSha256Meta = false,
    digestResponse = false,
  }) {
    const { url: targetUrl, rawPathname } = this.buildTarget(objectKey)
    const parsed = new URL(targetUrl)
    const isHttps = parsed.protocol === 'https:'
    const transport = isHttps ? https : http
    const agent = isHttps ? this.httpsAgent : this.httpAgent

    let payloadHash = sha256Hex('')
    let contentLength = 0
    const hasExpectedFileSha = Boolean(bodyFilePath && expectedSha256 && SHA256_HEX_RE.test(expectedSha256))
    if (bodyFilePath) {
      const st = fs.statSync(bodyFilePath)
      contentLength = st.size
      if (expectedSizeBytes !== null && expectedSizeBytes !== undefined && contentLength !== expectedSizeBytes) {
        const err = new Error(`发布产物在校验后发生变化，已中止上传: ${objectKey}`)
        err.noRetry = true
        throw err
      }
      payloadHash = hasExpectedFileSha ? expectedSha256.toLowerCase() : await computeFileSha256(bodyFilePath)
    } else if (body !== null && body !== undefined) {
      const buf = Buffer.isBuffer(body) ? body : Buffer.from(String(body), 'utf8')
      body = buf
      contentLength = buf.length
      payloadHash = sha256Hex(buf)
    }

    const reqHeaders = { ...headers }
    if (bodyFilePath || (body !== null && body !== undefined)) {
      reqHeaders['content-length'] = String(contentLength)
      if (attachSha256Meta) {
        const hasMetaSha = Object.keys(reqHeaders).some((k) => k.toLowerCase() === 'x-amz-meta-sha256')
        if (!hasMetaSha) {
          reqHeaders['x-amz-meta-sha256'] = payloadHash
        }
      }
    }

    const signed = signAwsV4({
      method,
      url: targetUrl,
      rawPathname,
      query,
      headers: reqHeaders,
      payloadHash,
      accessKey: this.accessKey,
      secretKey: this.secretKey,
      region: this.region,
    })

    return new Promise((resolve, reject) => {
      let settled = false
      let gotResponse = false
      let rs = null
      let streamSent = 0
      let streamDigestHex = ''
      let uploadHash = null

      const finish = (err, val) => {
        if (settled) return
        settled = true
        if (rs && !rs.destroyed) {
          rs.unpipe(req)
          rs.destroy()
        }
        // 服务端可能在文件流发出 end 前返回响应；未完成的请求不能留在连接池中等待空闲超时。
        if (err || !req.writableFinished) req.destroy()
        if (err) {
          reject(err)
        } else {
          resolve(val)
        }
      }

      const verifyUploadedStream = () => {
        if (!hasExpectedFileSha) return null
        if (streamSent !== contentLength) {
          const err = new Error(`发布产物在校验后发生变化，已中止上传: ${objectKey}`)
          err.noRetry = true
          return err
        }
        if (uploadHash) {
          streamDigestHex = uploadHash.digest('hex')
          uploadHash = null
        }
        if (streamDigestHex !== payloadHash) {
          const err = new Error(`发布产物在校验后发生变化，已中止上传: ${objectKey}`)
          err.noRetry = true
          return err
        }
        return null
      }

      const req = transport.request(
        {
          protocol: parsed.protocol,
          hostname: parsed.hostname,
          port: parsed.port || undefined,
          method,
          path: signed.pathWithQuery,
          headers: signed.headers,
          agent,
        },
        (res) => {
          gotResponse = true
          const chunks = []
          const hash = digestResponse ? crypto.createHash('sha256') : null
          let responseBytes = 0
          res.on('data', (c) => {
            responseBytes += c.length
            if (hash) {
              hash.update(c)
            } else if (responseBytes <= 2 * 1024 * 1024) {
              chunks.push(c)
            } else {
              const err = new Error(`S3 元数据响应超过 2 MiB: ${method} ${objectKey}`)
              req.destroy(err)
              finish(err)
            }
          })
          res.on('error', (err) => finish(new Error(`S3 响应读取错误 (${method} ${objectKey}): ${err.message}`)))
          res.on('aborted', () => finish(new Error(`S3 响应流异常中止 (${method} ${objectKey})`)))
          res.on('close', () => {
            if (!settled && !res.complete) {
              finish(new Error(`S3 响应在完整结束前断开 (${method} ${objectKey})`))
            }
          })
          res.on('end', () => {
            if (!res.complete) {
              finish(new Error(`S3 响应流被截断 (${method} ${objectKey})`))
              return
            }
            const status = res.statusCode || 0
            if (bodyFilePath && hasExpectedFileSha && status >= 200 && status < 300) {
              const mismatchErr = verifyUploadedStream()
              if (mismatchErr) {
                finish(mismatchErr)
                return
              }
            }
            finish(null, {
              status,
              headers: res.headers,
              body: Buffer.concat(chunks).toString('utf8'),
              sha256: hash ? hash.digest('hex') : '',
              sizeBytes: responseBytes,
            })
          })
        }
      )

      req.setTimeout(this.requestTimeoutMs, () => {
        const err = new Error(`S3 请求超时: ${method} ${objectKey}`)
        req.destroy(err)
        finish(err)
      })
      req.on('error', (err) => finish(err))
      req.on('close', () => {
        if (!settled && !gotResponse) {
          finish(new Error(`S3 连接在收到响应前关闭 (${method} ${objectKey})`))
        }
      })

      if (bodyFilePath) {
        rs = fs.createReadStream(bodyFilePath, { highWaterMark: 256 * 1024 })
        uploadHash = hasExpectedFileSha ? crypto.createHash('sha256') : null
        const startedAt = Date.now()
        let lastLogAt = 0
        rs.on('data', (chunk) => {
          streamSent += chunk.length
          if (uploadHash) {
            uploadHash.update(chunk)
            if (streamSent > contentLength) {
              const err = new Error(`发布产物在校验后发生变化，已中止上传: ${objectKey}`)
              err.noRetry = true
              req.destroy(err)
              finish(err)
              return
            }
          }
          const nowMs = Date.now()
          if (onProgress && (nowMs - lastLogAt >= 250 || streamSent >= contentLength)) {
            lastLogAt = nowMs
            onProgress(streamSent, contentLength, (nowMs - startedAt) / 1000)
          }
        })
        rs.on('end', () => {
          const mismatchErr = verifyUploadedStream()
          if (mismatchErr) {
            req.destroy(mismatchErr)
            finish(mismatchErr)
          }
        })
        rs.on('error', (err) => {
          req.destroy(err)
          finish(err)
        })
        rs.pipe(req)
      } else {
        if (body && body.length > 0) {
          req.write(body)
        }
        req.end()
      }
    })
  }

  async requestWithRetry(opts, maxAttempts = 3) {
    let lastErr = null
    for (let attempt = 1; attempt <= maxAttempts; attempt++) {
      try {
        const res = await this.request(opts)
        if (res.status >= 500 && attempt < maxAttempts) {
          if (this.retryDelayMs > 0) {
            await new Promise((r) => setTimeout(r, attempt * this.retryDelayMs))
          }
          continue
        }
        return res
      } catch (err) {
        lastErr = err
        if (err?.noRetry) throw err
        if (attempt < maxAttempts) {
          console.warn(`  [重试 ${attempt}/${maxAttempts - 1}] ${err.message}`)
          if (this.retryDelayMs > 0) {
            await new Promise((r) => setTimeout(r, attempt * this.retryDelayMs))
          }
        }
      }
    }
    throw lastErr
  }

  async headBucket() {
    return this.requestWithRetry({ method: 'HEAD' })
  }

  async headObject(objectKey) {
    return this.requestWithRetry({ method: 'HEAD', objectKey, headers: { 'cache-control': 'no-cache' } })
  }

  async createBucket() {
    return this.requestWithRetry({ method: 'PUT' })
  }

  async getObjectText(objectKey) {
    return this.requestWithRetry({ method: 'GET', objectKey, headers: { 'cache-control': 'no-cache' } })
  }

  async getObjectDigest(objectKey) {
    return this.requestWithRetry({ method: 'GET', objectKey, digestResponse: true, headers: { 'cache-control': 'no-cache' } })
  }

  async downloadFile(objectKey, destPath) {
    fs.mkdirSync(path.dirname(destPath), { recursive: true })
    const tmpPath = `${destPath}.part`
    const target = this.buildTarget(objectKey, null)
    const signed = signAwsV4({
      method: 'GET',
      url: target.url,
      rawPathname: target.rawPathname,
      headers: { 'cache-control': 'no-cache' },
      payloadHash: sha256Hex(''),
      accessKey: this.accessKey,
      secretKey: this.secretKey,
      region: this.region,
    })
    const parsed = new URL(target.url)
    const isHttps = parsed.protocol === 'https:'
    const transport = isHttps ? https : http
    return new Promise((resolve, reject) => {
      let settled = false
      const done = (err, val) => {
        if (settled) return
        settled = true
        if (err) {
          try { fs.rmSync(tmpPath, { force: true }) } catch {}
          reject(err)
        } else {
          resolve(val)
        }
      }
      const req = transport.request(
        {
          protocol: parsed.protocol,
          hostname: parsed.hostname,
          port: parsed.port || (isHttps ? 443 : 80),
          method: 'GET',
          path: signed.pathWithQuery,
          headers: signed.headers,
          agent: isHttps ? this.httpsAgent : this.httpAgent,
        },
        (res) => {
          const status = res.statusCode || 0
          if (status !== 200) {
            res.resume()
            done(null, { status })
            return
          }
          const ws = fs.createWriteStream(tmpPath)
          const hash = crypto.createHash('sha256')
          let bytes = 0
          res.on('data', (chunk) => {
            bytes += chunk.length
            hash.update(chunk)
          })
          res.on('error', (err) => {
            ws.destroy(err)
            done(err)
          })
          ws.on('error', (err) => done(err))
          ws.on('finish', () => {
            try {
              fs.renameSync(tmpPath, destPath)
              done(null, { status: 200, sha256: hash.digest('hex'), sizeBytes: bytes })
            } catch (err) {
              done(err)
            }
          })
          res.pipe(ws)
        }
      )
      req.setTimeout(this.requestTimeoutMs, () => {
        const err = new Error(`S3 下载超时: ${objectKey}`)
        req.destroy(err)
        done(err)
      })
      req.on('error', (err) => done(err))
      req.end()
    })
  }

  async putBucketPolicy(policyJson) {
    const buf = Buffer.from(policyJson, 'utf8')
    return this.requestWithRetry({
      method: 'PUT',
      query: { policy: true },
      headers: {
        'content-type': 'application/json',
        'content-md5': md5Base64(buf),
      },
      body: buf,
    })
  }

  async putBucketCors(corsXml) {
    const buf = Buffer.from(corsXml, 'utf8')
    return this.requestWithRetry({
      method: 'PUT',
      query: { cors: true },
      headers: {
        'content-type': 'application/xml',
        'content-md5': md5Base64(buf),
      },
      body: buf,
    })
  }

  async putFile(
    objectKey,
    filePath,
    { contentType, cacheControl, extraHeaders = {}, expectedSha256 = '', expectedSizeBytes = null, quietProgress = false }
  ) {
    const fileName = path.basename(filePath)
    let lastTotal = expectedSizeBytes || 0
    const startedAt = Date.now()
    let res
    try {
      res = await this.requestWithRetry({
        method: 'PUT',
        objectKey,
        headers: {
          'content-type': contentType,
          'cache-control': cacheControl,
          ...extraHeaders,
        },
        bodyFilePath: filePath,
        expectedSha256,
        expectedSizeBytes,
        attachSha256Meta: true,
        onProgress: quietProgress
          ? (sent, total) => {
              lastTotal = total || sent
            }
          : (sent, total, elapsedSec) => {
              lastTotal = total || sent
              const pct = total > 0 ? Math.min(100, (sent / total) * 100).toFixed(1) : '100.0'
              const speed = elapsedSec > 0.05 ? `${(sent / (1024 * 1024) / elapsedSec).toFixed(1)} MB/s` : '-- MB/s'
              process.stdout.write(`\r  ↑ ${fileName}  ${pct}% (${formatMB(sent)} / ${formatMB(total)})  ${speed}   `)
            },
      })
    } finally {
      if (!quietProgress) {
        process.stdout.write('\n')
      }
    }
    if (res.status < 200 || res.status >= 300) {
      throw new Error(`上传 ${objectKey} 失败: HTTP ${res.status} ${res.body.slice(0, 300)}`)
    }
    if (quietProgress) {
      const elapsedSec = (Date.now() - startedAt) / 1000
      const speed = elapsedSec > 0.05 ? `${(lastTotal / (1024 * 1024) / elapsedSec).toFixed(1)} MB/s` : '-- MB/s'
      console.log(`  ↑ ${fileName}  完成 (${formatMB(lastTotal)}, ${speed})`)
    }
  }

  async putText(objectKey, text, { contentType, cacheControl, extraHeaders = {} }) {
    const res = await this.requestWithRetry({
      method: 'PUT',
      objectKey,
      headers: {
        'content-type': contentType,
        'cache-control': cacheControl,
        ...extraHeaders,
      },
      body: Buffer.from(text, 'utf8'),
      attachSha256Meta: true,
    })
    if (res.status < 200 || res.status >= 300) {
      throw new Error(`上传 ${objectKey} 失败: HTTP ${res.status} ${res.body.slice(0, 300)}`)
    }
  }

  async listAllObjects(prefix) {
    const all = []
    let continuationToken = ''
    for (;;) {
      const query = { 'list-type': '2', prefix }
      if (continuationToken) {
        query['continuation-token'] = continuationToken
      }
      const res = await this.requestWithRetry({ method: 'GET', query })
      if (res.status < 200 || res.status >= 300) {
        throw new Error(`列举对象失败 (prefix=${prefix}): HTTP ${res.status} ${res.body.slice(0, 300)}`)
      }
      const page = parseListObjectsV2Xml(res.body)
      all.push(...page.objects)
      if (!page.isTruncated || !page.nextContinuationToken) {
        break
      }
      continuationToken = page.nextContinuationToken
    }
    return all
  }

  async deleteObject(objectKey) {
    const res = await this.requestWithRetry({ method: 'DELETE', objectKey })
    if (res.status < 200 || res.status >= 300) {
      throw new Error(`删除旧对象 ${objectKey} 失败: HTTP ${res.status} ${res.body.slice(0, 200)}`)
    }
  }
}

// 有界超时执行外部命令：Windows 强制走原生 Job Object (run_in_job.ps1) 回收整棵子进程树；非 Windows 回收整个进程组
export async function runCommandBounded(cmd, args, label, { cwd = ROOT_DIR, timeoutSec = DEFAULTS.buildTimeoutSec, env = null } = {}) {
  console.log(`[执行] ${label}（总超时 ${timeoutSec}s）`)
  const boundedSec = Math.max(1, Number.parseInt(String(timeoutSec), 10) || DEFAULTS.buildTimeoutSec)

  let spawnExe = cmd
  let spawnArgs = args
  const spawnEnv = env ? { ...process.env, ...env } : { ...process.env }
  if (process.platform === 'win32') {
    const jobScript = path.join(__dirname, 'run_in_job.ps1')
    const specB64 = Buffer.from(
      JSON.stringify({
        filePath: cmd,
        args,
        workingDirectory: cwd,
        timeoutSec: boundedSec,
      }),
      'utf8'
    ).toString('base64')
    spawnEnv.AGENTDECK_JOB_SPEC_B64 = specB64
    spawnExe = 'powershell.exe'
    spawnArgs = ['-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass', '-File', jobScript]
  }

  return new Promise((resolve, reject) => {
    const child = spawn(spawnExe, spawnArgs, {
      cwd,
      env: spawnEnv,
      stdio: 'inherit',
      shell: false,
      detached: process.platform !== 'win32',
    })

    let settled = false
    let timedOut = false
    let interruptedSignal = null

    const killTree = () => {
      if (!child.pid) return
      try {
        if (process.platform === 'win32') {
          spawnSync('taskkill.exe', ['/PID', String(child.pid), '/T', '/F'], { stdio: 'ignore' })
        } else {
          process.kill(-child.pid, 'SIGKILL')
        }
      } catch {
        // 进程可能已退出
      }
    }

    const onSignal = (sig) => {
      interruptedSignal = sig
      killTree()
    }
    process.once('SIGINT', onSignal)
    process.once('SIGTERM', onSignal)

    // 外部额外保底总超时（比 Job Object 多留 5s 缓冲以便 Job Object 先优雅终止并汇报 124）
    const guardTimer = setTimeout(() => {
      timedOut = true
      killTree()
    }, (boundedSec + (process.platform === 'win32' ? 5 : 0)) * 1000)
    guardTimer.unref?.()

    const cleanupListeners = () => {
      clearTimeout(guardTimer)
      process.removeListener('SIGINT', onSignal)
      process.removeListener('SIGTERM', onSignal)
    }

    child.on('error', (err) => {
      if (settled) return
      settled = true
      cleanupListeners()
      reject(err)
    })

    child.on('close', (code, signal) => {
      if (settled) return
      settled = true
      cleanupListeners()
      if (interruptedSignal) {
        reject(new Error(`${label} 已被 ${interruptedSignal} 中断，子进程树已回收`))
        return
      }
      if (timedOut || code === 124) {
        reject(new Error(`${label} 超过总超时上限 (${boundedSec}s)，已回收全部子进程树`))
        return
      }
      if (code !== 0) {
        reject(new Error(`${label} 失败（退出码 ${code ?? signal}）`))
        return
      }
      resolve()
    })
  })
}

function parseCliArgs(argv) {
  const opts = {
    bump: false,
    skipBuild: false,
    withTest: false,
    fast: false,
    dryRun: false,
    initBucketOnly: false,
    pruneOnly: false,
    skipBucketConfig: false,
    overwriteIncomplete: false,
    noDelta: false,
    deltas: null,
    allowUnsigned: false,
    keep: null,
    timeoutSec: null,
    notes: '',
    unlock: '',
    rollback: null,
  }
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i]
    switch (arg) {
      case '--bump':
        opts.bump = true
        break
      case '--skip-build':
        opts.skipBuild = true
        break
      case '--with-test':
        opts.withTest = true
        break
      case '--fast':
        opts.fast = true
        break
      case '--dry-run':
        opts.dryRun = true
        break
      case '--init-bucket-only':
        opts.initBucketOnly = true
        break
      case '--prune-only':
        opts.pruneOnly = true
        break
      case '--skip-bucket-config':
        opts.skipBucketConfig = true
        break
      case '--overwrite-incomplete':
        opts.overwriteIncomplete = true
        break
      case '--no-delta':
        opts.noDelta = true
        break
      case '--allow-unsigned':
        opts.allowUnsigned = true
        break
      case '--deltas':
        opts.deltas = Number.parseInt(argv[++i] || '', 10)
        break
      case '--unlock':
        opts.unlock = argv[++i] || ''
        if (!opts.unlock) throw new Error('--unlock 必须提供远端锁的标识')
        break
      case '--rollback': {
        const rawVer = argv[++i] || ''
        const ver = parseStrictPositiveVersion(rawVer)
        if (ver === null) throw new Error('--rollback 必须提供正整数版本号')
        opts.rollback = ver
        break
      }
      case '--keep':
        opts.keep = Number.parseInt(argv[++i] || '', 10)
        break
      case '--timeout-sec':
        opts.timeoutSec = Number.parseInt(argv[++i] || '', 10)
        break
      case '--notes':
        opts.notes = argv[++i] || ''
        break
      case '-h':
      case '--help':
        printUsage()
        process.exit(0)
        break
      default:
        throw new Error(`未知参数: ${arg}（使用 --help 查看帮助）`)
    }
  }
  return opts
}

function printUsage() {
  console.log(`
AgentDeck S3 / RustFS 一键发布脚本

用法:
  node app/scripts/release_s3.mjs [选项]

选项:
  --bump                   发版前自动递增 package.json 整数版本号（v1 -> v2）
  --skip-build             跳过打包，直接上传当前 dist/ 产物并清理旧版
  --with-test              打包前运行 go vet 与全量 go test 门禁
  --fast                   跳过 LZMA 极限压缩（默认正式发布启用极限压缩）
  --notes "<文本>"         指定本次版本更新说明
  --keep <N>               远程保留最近 N 个完整版本（默认 3）
  --timeout-sec <秒>       本地打包子进程总超时（默认 1200 秒，Windows Job Object 托管）
  --skip-bucket-config     跳过自动设置 Bucket Policy/CORS（仅当管理员已在外部配好时显式使用）
  --overwrite-incomplete   兼容旧命令，仅同内容续传，不再清空目录或覆盖文件
  --unlock <标识>         仅在原任务已确认停止后，解除异常中断留下的执行权（不发布、不删除产物）
  --rollback <版本号>      校验完整保留的远端 v<版本号> 产物后回滚根清单（禁止回滚已退役或残缺版本）
  --init-bucket-only       仅初始化 releases 桶（建桶 + 公开只读策略 + CORS）
  --prune-only             仅清理超出保留数的老版本目录（自动保护根清单当前生效版本）
  --dry-run                演练模式：打印完整计划，不执行任何远端写入/删除

配置文件:
  复制 .env.release.example 为 .env.release.local 并填入 S3 上传端点与 Access Key / Secret Key。
`)
}

function loadConfig(cliOpts) {
  const localEnvPath = path.join(ROOT_DIR, '.env.release.local')
  const fileEnv = fs.existsSync(localEnvPath) ? parseEnvFile(fs.readFileSync(localEnvPath, 'utf8')) : {}
  const getVal = (key, fallback = '') => {
    if (process.env[key] !== undefined && String(process.env[key]).trim() !== '') {
      return String(process.env[key]).trim()
    }
    if (fileEnv[key] !== undefined && String(fileEnv[key]).trim() !== '') {
      return String(fileEnv[key]).trim()
    }
    return fallback
  }

  const rawEndpoint = getVal('RELEASE_S3_ENDPOINT', DEFAULTS.endpoint)
  const endpoint = normalizeS3Endpoint(rawEndpoint)
  if (/\/rustfs\/console/i.test(rawEndpoint)) {
    console.warn(`[提示] 已自动从 RELEASE_S3_ENDPOINT 移除 /rustfs/console 后缀 -> ${endpoint}`)
  }

  const keepFromEnv = Number.parseInt(getVal('RELEASE_KEEP_VERSIONS', String(DEFAULTS.keepVersions)), 10)
  const keepVersions =
    Number.isInteger(cliOpts.keep) && cliOpts.keep > 0
      ? cliOpts.keep
      : Number.isInteger(keepFromEnv) && keepFromEnv > 0
        ? keepFromEnv
        : DEFAULTS.keepVersions

  const deltasFromEnv = Number.parseInt(getVal('RELEASE_DELTAS', String(DEFAULTS.deltasCount)), 10)
  const deltasCount = cliOpts.noDelta
    ? 0
    : Number.isInteger(cliOpts.deltas) && cliOpts.deltas >= 0
      ? cliOpts.deltas
      : Number.isInteger(deltasFromEnv) && deltasFromEnv >= 0
        ? deltasFromEnv
        : DEFAULTS.deltasCount

  const { signingPrivateKey, embeddedPublicKey, publicKeySource } = resolveSigningConfig({
    signingKeyFile: getVal('RELEASE_SIGNING_KEY_FILE', ''),
    signingPrivateKey: getVal('RELEASE_SIGNING_PRIVATE_KEY', ''),
    envPublicKey: getVal('AGENT_DECK_UPDATE_PUBLIC_KEY', ''),
    rootDir: ROOT_DIR,
    allowUnsigned: cliOpts.allowUnsigned || cliOpts.dryRun || cliOpts.initBucketOnly || cliOpts.pruneOnly || cliOpts.rollback !== null,
  })

  const timeoutFromEnv = Number.parseInt(getVal('RELEASE_BUILD_TIMEOUT_SEC', String(DEFAULTS.buildTimeoutSec)), 10)
  const buildTimeoutSec =
    Number.isInteger(cliOpts.timeoutSec) && cliOpts.timeoutSec > 0
      ? cliOpts.timeoutSec
      : Number.isInteger(timeoutFromEnv) && timeoutFromEnv > 0
        ? timeoutFromEnv
        : DEFAULTS.buildTimeoutSec

  const skipBucketConfig =
    cliOpts.skipBucketConfig || getVal('RELEASE_SKIP_BUCKET_CONFIG', 'false').toLowerCase() === 'true'

  return {
    localEnvPath,
    endpoint,
    publicBaseUrl: getVal('RELEASE_PUBLIC_BASE_URL', DEFAULTS.publicBaseUrl).replace(/\/+$/, ''),
    bucket: getVal('RELEASE_S3_BUCKET', DEFAULTS.bucket).replace(/^\/+|\/+$/g, ''),
    prefix: getVal('RELEASE_S3_PREFIX', DEFAULTS.prefix).replace(/^\/+|\/+$/g, ''),
    region: getVal('RELEASE_S3_REGION', DEFAULTS.region),
    forcePathStyle: getVal('RELEASE_S3_FORCE_PATH_STYLE', 'true').toLowerCase() !== 'false',
    accessKey: getVal('RELEASE_S3_ACCESS_KEY', ''),
    secretKey: getVal('RELEASE_S3_SECRET_KEY', ''),
    keepVersions,
    deltasCount,
    signingPrivateKey,
    embeddedPublicKey,
    publicKeySource,
    buildTimeoutSec,
    skipBucketConfig,
    corsOrigins: getVal('RELEASE_CORS_ORIGINS', DEFAULTS.corsOrigins),
  }
}

const RELEASE_SIGNATURE_DOMAIN = 'agent_deck_release_v1'

function parseEd25519PrivateKeyObj(privateKeyBase64) {
  const raw = Buffer.from(String(privateKeyBase64 || '').trim(), 'base64')
  const seed = raw.length === 64 ? raw.subarray(0, 32) : raw.length === 32 ? raw : null
  if (!seed) {
    throw new Error('Ed25519 私钥格式无效（应为 Base64 编码的 64 字节密钥或 32 字节种子）')
  }
  // PKCS#8 DER prefix for raw 32-byte Ed25519 private seed (RFC 8410)
  const pkcs8Prefix = Buffer.from('302e020100300506032b657004220420', 'hex')
  return crypto.createPrivateKey({
    key: Buffer.concat([pkcs8Prefix, seed]),
    format: 'der',
    type: 'pkcs8',
  })
}

export function deriveEd25519PublicKeyBase64(privateKeyBase64) {
  const privObj = parseEd25519PrivateKeyObj(privateKeyBase64)
  const pubSpki = crypto.createPublicKey(privObj).export({ format: 'der', type: 'spki' })
  return pubSpki.subarray(pubSpki.length - 32).toString('base64')
}

export function resolveSigningConfig({
  signingKeyFile = '',
  signingPrivateKey = '',
  envPublicKey = '',
  rootDir = ROOT_DIR,
  allowUnsigned = false,
} = {}) {
  const keyFile = String(signingKeyFile || '').trim()
  let priv = String(signingPrivateKey || '').trim()
  if (!priv && keyFile) {
    if (!fs.existsSync(keyFile)) {
      throw new Error(`配置的签名私钥文件不存在: ${keyFile}（已中止发布，避免静默发布无签名版本）`)
    }
    priv = fs.readFileSync(keyFile, 'utf8').trim()
    if (!priv) {
      throw new Error(`配置的签名私钥文件为空: ${keyFile}（已中止发布）`)
    }
  }
  // 与 app/scripts/build.ps1 严格保持相同优先级：先 AGENT_DECK_UPDATE_PUBLIC_KEY 环境变量，其次 app/update_public.key
  const envPub = String(envPublicKey || '').trim()
  const embeddedPubPath = path.join(rootDir, 'app', 'update_public.key')
  const filePub = fs.existsSync(embeddedPubPath) ? fs.readFileSync(embeddedPubPath, 'utf8').trim() : ''
  const embeddedPub = envPub || filePub
  const pubSource = envPub ? 'AGENT_DECK_UPDATE_PUBLIC_KEY' : embeddedPubPath

  if (embeddedPub && !priv && !allowUnsigned) {
    throw new Error(
      `检测到 ${pubSource}（客户端已开启强制 Ed25519 验签），但未提供 RELEASE_SIGNING_KEY_FILE 或 RELEASE_SIGNING_PRIVATE_KEY；已中止发布以防客户端拒收（若确需无签名测试请显式传 --allow-unsigned）`
    )
  }
  if (priv) {
    const derivedPub = deriveEd25519PublicKeyBase64(priv)
    if (embeddedPub && derivedPub !== embeddedPub) {
      throw new Error(`签名私钥对应的公钥 (${derivedPub.slice(0, 12)}...) 与 ${pubSource} 不一致，已中止发布`)
    }
  }
  return { signingPrivateKey: priv, embeddedPublicKey: embeddedPub, publicKeySource: embeddedPub ? pubSource : '' }
}

// buildPackageSubprocessEnv 构造传递给 package.ps1 / build.ps1 的环境变量，
// 确保写在 .env.release.local 中的 AGENT_DECK_UPDATE_PUBLIC_KEY 与预检所验公钥 100% 一致透传给构建子进程。
export function buildPackageSubprocessEnv(cfg, baseEnv = process.env) {
  const next = { ...baseEnv }
  const pub = String(cfg?.embeddedPublicKey || '').trim()
  if (pub) {
    next.AGENT_DECK_UPDATE_PUBLIC_KEY = pub
  }
  return next
}

export function buildReleaseSignaturePayload({ version, kind, fromVersion = '', sha256 }) {
  const normVer = String(version || '').trim().replace(/^v/i, '')
  if (!normVer) {
    throw new Error('签名缺少发布版本号')
  }
  const rawKind = String(kind || '').trim().toLowerCase()
  const normKind =
    rawKind === 'portable_zip' || rawKind === 'zip'
      ? 'portable'
      : rawKind === 'setup' || rawKind === 'exe'
        ? 'installer'
        : rawKind === 'patch'
          ? 'delta'
          : rawKind
  if (!['portable', 'installer', 'delta'].includes(normKind)) {
    throw new Error(`不支持的签名资产类型: ${kind}`)
  }
  const normFrom = normKind === 'delta' ? String(fromVersion || '').trim().replace(/^v/i, '') : ''
  if (normKind === 'delta' && !normFrom) {
    throw new Error('差分包签名必须提供 fromVersion')
  }
  const normSha = String(sha256 || '').trim().toLowerCase()
  if (!/^[a-f0-9]{64}$/.test(normSha)) {
    throw new Error('待签名的 SHA256 摘要长度或格式无效')
  }
  return Buffer.from(
    `${RELEASE_SIGNATURE_DOMAIN}\nversion=${normVer}\nkind=${normKind}\nfrom=${normFrom}\nsha256=${normSha}\n`,
    'utf8'
  )
}

export function signReleaseAssetEd25519({ version, kind, fromVersion = '', sha256, privateKeyBase64 }) {
  const keyObj = parseEd25519PrivateKeyObj(privateKeyBase64)
  const payload = buildReleaseSignaturePayload({ version, kind, fromVersion, sha256 })
  return crypto.sign(null, payload, keyObj).toString('base64')
}

async function ensureGendeltaBinary() {
  const appDir = path.join(ROOT_DIR, 'app')
  const mainSrc = path.join(appDir, 'cmd', 'gendelta', 'main.go')
  if (!fs.existsSync(mainSrc)) {
    return ''
  }
  const cacheDir = path.join(ROOT_DIR, '.agent_tmp', 'build_cache')
  fs.mkdirSync(cacheDir, { recursive: true })
  const exePath = path.join(cacheDir, process.platform === 'win32' ? 'gendelta.exe' : 'gendelta')
  const srcs = [
    mainSrc,
    path.join(appDir, 'internal', 'core', 'updater', 'bsdiff.go'),
    path.join(appDir, 'internal', 'core', 'updater', 'delta.go'),
    path.join(appDir, 'internal', 'core', 'updater', 'signature.go'),
  ]
  let needBuild = !fs.existsSync(exePath)
  if (!needBuild) {
    const exeMtime = fs.statSync(exePath).mtimeMs
    for (const s of srcs) {
      if (fs.existsSync(s) && fs.statSync(s).mtimeMs > exeMtime) {
        needBuild = true
        break
      }
    }
  }
  if (needBuild) {
    await runCommandBounded(
      'go',
      ['build', '-buildvcs=false', '-o', exePath, './cmd/gendelta'],
      '编译增量差分工具 gendelta',
      { cwd: appDir, timeoutSec: 120, env: { CGO_ENABLED: '0' } }
    )
  }
  return exePath
}

async function runGendeltaJSON(exePath, args, label, extraEnv = {}) {
  const tmpDir = path.join(ROOT_DIR, '.agent_tmp', 'delta_cache')
  fs.mkdirSync(tmpDir, { recursive: true })
  const resultFile = path.join(tmpDir, `gendelta_result_${process.pid}_${Date.now()}_${Math.random().toString(16).slice(2)}.json`)
  try {
    await runCommandBounded(
      exePath,
      [...args, '-result-json', resultFile],
      label || '生成 bsdiff+zstd 增量补丁',
      { cwd: ROOT_DIR, timeoutSec: 360, env: extraEnv }
    )
    if (!fs.existsSync(resultFile)) {
      throw new Error('gendelta 未输出预期结果文件')
    }
    return JSON.parse(fs.readFileSync(resultFile, 'utf8'))
  } finally {
    fs.rmSync(resultFile, { force: true })
  }
}

export async function resolveExistingVersionDeltas({ client, versionPrefix, version, preLive }) {
  const verNum = parseStrictPositiveVersion(version)
  let existingManifest = null
  const manifestKey = versionPrefix ? `${versionPrefix}/update-windows-amd64.json` : 'update-windows-amd64.json'
  const res = await client.getObjectText(manifestKey)
  if (res.status === 200) {
    try {
      existingManifest = JSON.parse(res.body.replace(/^\uFEFF/, ''))
    } catch {
      existingManifest = null
    }
  } else if (res.status === 404 && preLive?.exists && preLive.versionNum === verNum && preLive.manifest) {
    existingManifest = preLive.manifest
  }
  if (!existingManifest) {
    return null
  }
  const existingDeltas = Array.isArray(existingManifest.deltas) ? existingManifest.deltas : []
  return existingDeltas
    .map((d) => {
      const fromVer = String(d?.fromVersion || '').trim().replace(/^v/i, '')
      let name = DELTA_ARTIFACT_NAME(fromVer, version)
      if (typeof d?.url === 'string' && d.url.trim()) {
        try {
          const segs = decodeURIComponent(new URL(d.url).pathname).split('/').filter(Boolean)
          if (segs.length > 0) name = segs[segs.length - 1]
        } catch {
          // 保留标准命名
        }
      }
      return {
        fromVersion: fromVer,
        name,
        sha256: String(d?.sha256 || '').trim().toLowerCase(),
        sizeBytes: Number(d?.sizeBytes) || 0,
        signature: String(d?.signature || '').trim(),
        remoteLocked: true,
      }
    })
    .filter((d) => d.fromVersion && d.sha256 && d.sizeBytes > 0)
}

async function signArtifactsAndBuildDeltas({ client, cfg, version, versionPrefix, preLive, portableFile, installerFile, dryRun }) {
  const versionNum = parseStrictPositiveVersion(version)
  const deltaFiles = []

  if (cfg.signingPrivateKey) {
    console.log('  [sign] 使用 Ed25519 私钥签署便携版与安装包（版本域绑定）...')
    portableFile.signature = signReleaseAssetEd25519({
      version,
      kind: 'portable',
      sha256: portableFile.sha256,
      privateKeyBase64: cfg.signingPrivateKey,
    })
    installerFile.signature = signReleaseAssetEd25519({
      version,
      kind: 'installer',
      sha256: installerFile.sha256,
      privateKeyBase64: cfg.signingPrivateKey,
    })
  }

  // 若同版本远端已提交不可变清单（幂等重试场景），直接锁定复用既有差分集合，
  // 避免历史旧版本已被留存策略清理导致重新计算的 SHA256SUMS.txt 漂移并阻塞重试。
  if (!dryRun && versionPrefix) {
    const lockedDeltas = await resolveExistingVersionDeltas({ client, versionPrefix, version, preLive })
    if (lockedDeltas !== null) {
      if (lockedDeltas.length > 0) {
        console.log(`  [delta] 检测到 v${version} 已有已提交清单，锁定复用其 ${lockedDeltas.length} 个差分条目以保证重试幂等`)
      }
      const distDir = path.join(ROOT_DIR, 'dist')
      return lockedDeltas.map((d) => {
        const localPath = path.join(distDir, d.name)
        return { ...d, path: fs.existsSync(localPath) ? localPath : '' }
      })
    }
  }

  if (cfg.deltasCount <= 0 || dryRun) {
    return deltaFiles
  }

  const gendeltaExe = await ensureGendeltaBinary()
  if (!gendeltaExe) {
    return deltaFiles
  }
  const signEnv = cfg.signingPrivateKey ? { RELEASE_SIGNING_PRIVATE_KEY: cfg.signingPrivateKey } : {}

  // 查找远端已完整发布的最近 N 个旧版本，生成文件级 bsdiff+zstd 增量补丁
  const listPrefix = cfg.prefix ? `${cfg.prefix}/v` : 'v'
  const objects = await client.listAllObjects(listPrefix)
  const cleanPrefix = String(cfg.prefix || '').replace(/^\/+|\/+$/g, '')
  const versionRe = cleanPrefix
    ? new RegExp(`^${cleanPrefix.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}/v(\\d+)/(.+)$`)
    : /^v(\d+)\/(.+)$/
  const filesByVer = new Map()
  const existingCurrentDeltaNames = new Map()
  for (const obj of objects) {
    const m = versionRe.exec(obj.key)
    if (!m) continue
    const vNum = parseStrictPositiveVersion(m[1])
    if (vNum === null) continue
    if (vNum === versionNum) {
      const dm = new RegExp(`^agent_deck_v(\\d+)_to_v${versionNum}_win64\\.delta$`).exec(m[2])
      if (dm) existingCurrentDeltaNames.set(Number.parseInt(dm[1], 10), obj.key)
      continue
    }
    if (vNum > versionNum) continue
    if (!filesByVer.has(vNum)) filesByVer.set(vNum, new Set())
    filesByVer.get(vNum).add(m[2])
  }

  // 若上次上传中途中断，已在 v<version>/ 上传的部分 .delta 对应源版本可能随后被清理，一并纳入以保持幂等
  const candidateSet = new Set(
    Array.from(filesByVer.keys())
      .filter((v) => isCompleteVersionFiles(v, filesByVer.get(v)))
      .sort((a, b) => b - a)
      .slice(0, cfg.deltasCount)
  )
  for (const prevUploadedFrom of existingCurrentDeltaNames.keys()) {
    if (prevUploadedFrom > 0 && prevUploadedFrom < versionNum) {
      candidateSet.add(prevUploadedFrom)
    }
  }
  const prevVersions = Array.from(candidateSet).sort((a, b) => b - a)

  if (prevVersions.length === 0) {
    return deltaFiles
  }

  const distDir = path.join(ROOT_DIR, 'dist')
  const cacheDir = path.join(ROOT_DIR, '.agent_tmp', 'delta_cache')
  fs.mkdirSync(cacheDir, { recursive: true })
  console.log(`  [delta] 为最近 ${prevVersions.length} 个历史版本生成 bsdiff+zstd 增量补丁 (${prevVersions.map((v) => `v${v}`).join(', ')})...`)

  for (const fromNum of prevVersions) {
    const fromVer = String(fromNum)
    const deltaName = DELTA_ARTIFACT_NAME(fromVer, version)
    const deltaPath = path.join(distDir, deltaName)

    // 若本版本远端已上传该 delta 且旧版源包已被清理，直接校验并复用远端已上传 delta
    const existingRemoteKey = existingCurrentDeltaNames.get(fromNum)
    if (existingRemoteKey && !filesByVer.has(fromNum)) {
      const dig = await client.getObjectDigest(existingRemoteKey)
      if (dig.status === 200 && dig.sha256 && dig.sizeBytes > 0) {
        deltaFiles.push({
          fromVersion: fromVer,
          name: deltaName,
          path: fs.existsSync(deltaPath) ? deltaPath : '',
          sha256: dig.sha256,
          sizeBytes: dig.sizeBytes,
          signature: cfg.signingPrivateKey
            ? signReleaseAssetEd25519({ version, kind: 'delta', fromVersion: fromVer, sha256: dig.sha256, privateKeyBase64: cfg.signingPrivateKey })
            : '',
          remoteLocked: true,
        })
        continue
      }
    }

    const fileSet = filesByVer.get(fromNum)
    if (!fileSet) continue
    const remotePortableName = fileSet.has(PORTABLE_ARTIFACT_NAME(fromVer))
      ? PORTABLE_ARTIFACT_NAME(fromVer)
      : fileSet.has(LEGACY_PORTABLE_ARTIFACT_NAME(fromVer))
        ? LEGACY_PORTABLE_ARTIFACT_NAME(fromVer)
        : ''
    if (!remotePortableName) continue

    const localDistZip = path.join(distDir, remotePortableName)
    let oldZipPath = fs.existsSync(localDistZip) ? localDistZip : path.join(cacheDir, remotePortableName)
    if (!fs.existsSync(oldZipPath)) {
      const objKey = cleanPrefix ? `${cleanPrefix}/v${fromVer}/${remotePortableName}` : `v${fromVer}/${remotePortableName}`
      const dl = await client.downloadFile(objKey, oldZipPath)
      if (dl.status !== 200) {
        console.warn(`    [跳过] 无法下载旧版本 ${objKey} (HTTP ${dl.status})`)
        continue
      }
    }

    try {
      const info = await runGendeltaJSON(
        gendeltaExe,
        ['diff', '-from', fromVer, '-to', version, '-old-zip', oldZipPath, '-new-zip', portableFile.path, '-out', deltaPath],
        `生成 v${fromVer} -> v${version} 增量补丁`,
        signEnv
      )
      const maxUseful = Math.floor(portableFile.sizeBytes * 0.85)
      if (info.sizeBytes > 0 && info.sizeBytes < maxUseful) {
        const savedPct = (((portableFile.sizeBytes - info.sizeBytes) / portableFile.sizeBytes) * 100).toFixed(1)
        console.log(`    ✓ v${fromVer} -> v${version}: ${deltaName} (${formatMB(info.sizeBytes)}, 省流 ${savedPct}%)`)
        deltaFiles.push({
          fromVersion: fromVer,
          name: deltaName,
          path: deltaPath,
          sha256: info.sha256,
          sizeBytes: info.sizeBytes,
          signature:
            info.signature ||
            (cfg.signingPrivateKey
              ? signReleaseAssetEd25519({ version, kind: 'delta', fromVersion: fromVer, sha256: info.sha256, privateKeyBase64: cfg.signingPrivateKey })
              : ''),
        })
      } else {
        fs.rmSync(deltaPath, { force: true })
        console.log(`    [跳过] v${fromVer} -> v${version} 差分体积未显著减小 (${formatMB(info.sizeBytes)})`)
      }
    } catch (err) {
      fs.rmSync(deltaPath, { force: true })
      console.warn(`    [跳过] 生成 v${fromVer} -> v${version} 增量补丁失败: ${err.message}`)
    }
  }
  return deltaFiles
}

function readAppVersion() {
  const pkg = JSON.parse(fs.readFileSync(path.join(ROOT_DIR, 'package.json'), 'utf8'))
  const ver = parseStrictPositiveVersion(pkg.version)
  if (ver === null) {
    throw new Error(`package.json version 必须为正整数，当前值: ${pkg.version}`)
  }
  return String(ver)
}

async function fetchRemoteLiveManifest(client, cfg) {
  const manifestKey = cfg.prefix ? `${cfg.prefix}/update-windows-amd64.json` : 'update-windows-amd64.json'
  const res = await client.getObjectText(manifestKey)
  if (res.status === 404) {
    return { exists: false, manifest: null, versionNum: 0, referencedVersions: [], etag: '' }
  }
  if (res.status < 200 || res.status >= 300) {
    throw new Error(`读取远端最新清单 ${manifestKey} 失败: HTTP ${res.status} ${res.body.slice(0, 300)}`)
  }
  let parsed
  try {
    parsed = JSON.parse(res.body.replace(/^\uFEFF/, ''))
  } catch (err) {
    throw new Error(`远端最新清单 ${manifestKey} 不是合法 JSON，已中止操作以防误覆盖或误删: ${err.message}`)
  }
  const versionNum = parseStrictPositiveVersion(parsed?.version)
  if (versionNum === null) {
    throw new Error(`远端最新清单 ${manifestKey} 缺少合法整数版本号`)
  }
  return {
    exists: true,
    manifest: parsed,
    versionNum,
    referencedVersions: extractReferencedVersionsFromManifest(parsed, cfg.prefix),
    etag: String(res.headers.etag || ''),
  }
}

async function ensureBucketReady(client, cfg, dryRun, configure = true) {
  console.log(`[1/4] 检查存储桶与访问策略: ${cfg.endpoint}/${cfg.bucket}`)
  if (dryRun) {
    console.log(
      `  [dry-run] 将检查桶 ${cfg.bucket}，不存在则创建${cfg.skipBucketConfig ? '（已显式跳过策略与 CORS 配置）' : `并强制配置公共只读 Policy 与 CORS (${cfg.corsOrigins})`}`
    )
    return
  }

  const headRes = await client.headBucket()
  if (headRes.status === 404) {
    console.log(`  桶 ${cfg.bucket} 不存在，正在自动创建...`)
    const createRes = await client.createBucket()
    if (createRes.status < 200 || createRes.status >= 300) {
      throw new Error(`自动创建桶 ${cfg.bucket} 失败: HTTP ${createRes.status} ${createRes.body.slice(0, 300)}`)
    }
    console.log(`  ✓ 已创建桶: ${cfg.bucket}`)
  } else if (headRes.status >= 200 && headRes.status < 300) {
    console.log(`  ✓ 桶已存在: ${cfg.bucket}`)
  } else {
    throw new Error(`检查桶 ${cfg.bucket} 失败: HTTP ${headRes.status}（请确认 Access Key/Secret Key 与网络连通性）`)
  }

  if (!configure) return
  if (cfg.skipBucketConfig) {
    console.log('  已按显式参数跳过 Bucket Policy 与 CORS 写入（请确认已在控制台或 CDN 完成配置）')
    return
  }

  const policyJson = buildPublicReadPolicy(cfg.bucket)
  const policyRes = await client.putBucketPolicy(policyJson)
  if (policyRes.status < 200 || policyRes.status >= 300) {
    throw new Error(
      `应用 Bucket 匿名只读策略失败 (HTTP ${policyRes.status}): ${policyRes.body.slice(0, 300)}。为防止用户下载 403 已中止发布；如已在控制台手动配好公开读与 CORS，可显式传 --skip-bucket-config`
    )
  }
  console.log(`  ✓ 已应用匿名只读对象策略 (s3:GetObject on ${cfg.bucket}/*)`)

  const corsXml = buildCorsXml(cfg.corsOrigins)
  const corsRes = await client.putBucketCors(corsXml)
  if (corsRes.status < 200 || corsRes.status >= 300) {
    throw new Error(
      `配置 Bucket CORS 失败 (HTTP ${corsRes.status}): ${corsRes.body.slice(0, 300)}。为防止官网跨域无法读取清单已中止发布；如已在 CDN 手动配置 CORS，可显式传 --skip-bucket-config`
    )
  }
  console.log(`  ✓ 已配置 CORS 允许来源: ${cfg.corsOrigins}`)
}

function assertVersionReleaseAllowed(versionNum, liveState, store) {
  if (liveState.exists && versionNum < liveState.versionNum) {
    throw new Error(`禁止倒退发布：远端最新版本为 v${liveState.versionNum}，本次为 v${versionNum}`)
  }
  if (versionNum <= store.state.retiredThrough && versionNum !== liveState.versionNum) {
    throw new Error(`版本 v${versionNum} 已被历史清理退役，禁止复用其不可变下载地址，请递增版本号`)
  }
}

function assertManifestMatches(manifest, expected, explicitNotes = '') {
  const fields = ['version', 'portableUrl', 'portableSha256', 'installerUrl', 'installerSha256']
  if (!manifest || fields.some((key) => manifest[key] !== expected[key]) ||
      (explicitNotes && manifest.notes !== explicitNotes.trim())) {
    throw new Error('同版本发布内容或下载地址不同，禁止覆盖，请递增版本号')
  }
  for (const key of ['portableSizeBytes', 'installerSizeBytes']) {
    if (manifest[key] !== undefined && manifest[key] !== expected[key]) {
      throw new Error('同版本发布文件体积不同，禁止覆盖，请递增版本号')
    }
  }
}

async function selectImmutableManifest(client, key, expected, liveState, explicitNotes) {
  const res = await client.getObjectText(key)
  if (res.status === 404) {
    if (liveState.exists && liveState.versionNum === Number(expected.version)) {
      assertManifestMatches(liveState.manifest, expected, explicitNotes)
      return `${JSON.stringify(liveState.manifest, null, 2)}\n`
    }
    return `${JSON.stringify(expected, null, 2)}\n`
  }
  if (res.status !== 200) throw new Error(`读取版本清单失败: HTTP ${res.status}`)
  let manifest
  try { manifest = JSON.parse(res.body.replace(/^\uFEFF/, '')) } catch { throw new Error('已上传的版本清单损坏，禁止覆盖，请递增版本号') }
  assertManifestMatches(manifest, expected, explicitNotes)
  return res.body
}

async function publishLatest(client, cfg, manifestText, liveState) {
  const key = cfg.prefix ? `${cfg.prefix}/update-windows-amd64.json` : 'update-windows-amd64.json'
  if (liveState.exists && !liveState.etag) throw new Error('最新清单缺少 ETag，无法安全发布')
  try {
    await client.putText(key, manifestText, {
      contentType: 'application/json; charset=utf-8', cacheControl: 'no-cache, no-store, must-revalidate',
      extraHeaders: liveState.exists ? { 'if-match': liveState.etag } : { 'if-none-match': '*' },
    })
  } catch (err) {
    const current = await client.getObjectText(key)
    if (current.status !== 200 || current.body !== manifestText) throw err
  }
}

async function pruneOldVersions(client, cfg, protectVersion, dryRun, store) {
  const listPrefix = cfg.prefix ? `${cfg.prefix}/v` : 'v'
  console.log(`[4/4] 检查历史版本留存（仅保留最近 ${cfg.keepVersions} 个完整版本）...`)
  if (dryRun) {
    console.log(`  [dry-run] 将读取根清单生效版本，列举 ${cfg.bucket}/${listPrefix}* 并仅保留最新 ${cfg.keepVersions} 个完整版本目录`)
    return
  }

  const liveState = await fetchRemoteLiveManifest(client, cfg)
  if (!liveState.exists) {
    if (store.state.pendingPrune) throw new Error('最新清单缺失，无法确认生效版本，已暂停恢复历史清理')
    return
  }
  await store.resumePrune(liveState.referencedVersions)
  const objects = await client.listAllObjects(listPrefix)
  // 尚未切换根清单的更高版本属于待恢复发布，不挤占历史发布的留存名额。
  const publishedObjects = objects.filter((obj) => {
    const match = /^v(\d+)\//.exec(obj.key.slice(cfg.prefix ? cfg.prefix.length + 1 : 0))
    return match && Number(match[1]) <= liveState.versionNum
  })
  const plan = planVersionPrune(publishedObjects, {
    prefix: cfg.prefix,
    keepVersions: cfg.keepVersions,
    protectVersion,
    liveVersions: liveState.referencedVersions,
  })

  if (plan.incompleteVersions.length > 0) {
    console.warn(
      `  [提示] 检测到未完成的残缺版本目录（不计入留存名额、不自动删除）: ${plan.incompleteVersions.map((v) => `v${v}`).join(', ')}`
    )
  }

  if (plan.keptVersions.length === 0) {
    console.log('  当前尚无完整历史版本目录')
    return
  }

  console.log(`  保留版本: ${plan.keptVersions.map((v) => `v${v}`).join(', ')}`)
  if (plan.prunedVersions.length === 0) {
    console.log('  无需清理（完整版本总数未超过保留上限）')
    return
  }

  console.log(
    `  待清理旧版本: ${plan.prunedVersions.map((v) => `v${v}`).join(', ')}（共 ${plan.deleteObjects.length} 个对象，约 ${formatMB(plan.deleteBytes)}）`
  )
  await store.beginPrune(plan)
  await store.resumePrune(liveState.referencedVersions)
  console.log(`  ✓ 旧版本清理完成，释放约 ${formatMB(plan.deleteBytes)}`)
}

async function rollbackRetainedVersion(client, cfg, targetVersion, dryRun, store) {
  const versionStr = String(targetVersion)
  const versionPrefix = cfg.prefix ? `${cfg.prefix}/v${versionStr}` : `v${versionStr}`
  const rootPrefix = cfg.prefix ? `${cfg.prefix}` : ''
  const keyOf = (base, name) => (base ? `${base}/${name}` : name)
  console.log(`[回滚] 目标版本 v${versionStr} (${versionPrefix})`)
  if (dryRun) {
    console.log(`  [dry-run] 将校验远端 ${versionPrefix}/ 全部 4 件套完整性后切换根清单，未执行远端修改`)
    return
  }
  const liveState = await fetchRemoteLiveManifest(client, cfg)
  if (store.state.pendingPrune && !liveState.exists) {
    throw new Error('最新清单缺失，无法安全恢复历史清理')
  }
  if (liveState.exists) {
    await store.resumePrune(liveState.referencedVersions)
  }
  if (targetVersion <= store.state.retiredThrough && targetVersion !== liveState.versionNum) {
    throw new Error(`版本 v${versionStr} 已被历史清理退役，禁止回滚复用`)
  }
  const manifestKey = keyOf(versionPrefix, 'update-windows-amd64.json')
  const manifestRes = await client.getObjectText(manifestKey)
  if (manifestRes.status !== 200) {
    throw new Error(`回滚版本 v${versionStr} 清单不存在或不可读 (HTTP ${manifestRes.status})`)
  }
  let manifest
  try {
    manifest = JSON.parse(manifestRes.body.replace(/^\uFEFF/, ''))
  } catch {
    throw new Error(`回滚版本 v${versionStr} 清单 JSON 损坏`)
  }
  if (parseStrictPositiveVersion(manifest?.version) !== targetVersion) {
    throw new Error(`回滚版本 v${versionStr} 清单版本号不匹配`)
  }
  const resolveRollbackArtifactName = (rawUrl, candidates) => {
    if (typeof rawUrl === 'string' && rawUrl.trim()) {
      try {
        const pathname = decodeURIComponent(
          /^https?:\/\//i.test(rawUrl.trim()) ? new URL(rawUrl.trim()).pathname : rawUrl.trim()
        )
        const baseName = pathname.split('/').filter(Boolean).pop() || ''
        if (candidates.includes(baseName)) return baseName
      } catch {
        // 回退默认候选
      }
    }
    return candidates[0]
  }
  const portableName = resolveRollbackArtifactName(manifest.portableUrl, [
    PORTABLE_ARTIFACT_NAME(versionStr),
    LEGACY_PORTABLE_ARTIFACT_NAME(versionStr),
  ])
  const installerName = resolveRollbackArtifactName(manifest.installerUrl, [
    INSTALLER_ARTIFACT_NAME(versionStr),
    LEGACY_INSTALLER_ARTIFACT_NAME(versionStr),
  ])
  for (const [name, sha, size] of [
    [portableName, String(manifest.portableSha256 || '').toLowerCase(), Number(manifest.portableSizeBytes)],
    [installerName, String(manifest.installerSha256 || '').toLowerCase(), Number(manifest.installerSizeBytes)],
  ]) {
    if (!SHA256_HEX_RE.test(sha) || !Number.isSafeInteger(size) || size <= 0) {
      throw new Error(`回滚版本 v${versionStr} 清单缺少有效的 ${name} 摘要或大小`)
    }
    const objKey = keyOf(versionPrefix, name)
    const digestRes = await client.getObjectDigest(objKey)
    if (digestRes.status !== 200 || digestRes.sha256 !== sha || digestRes.sizeBytes !== size) {
      throw new Error(`回滚版本 v${versionStr} 产物 ${name} 缺失或校验不一致，拒绝回滚`)
    }
  }
  const sumsText = `${String(manifest.portableSha256).toLowerCase()}  ${portableName}\n${String(manifest.installerSha256).toLowerCase()}  ${installerName}\n`
  const sumsRes = await client.getObjectText(keyOf(versionPrefix, 'SHA256SUMS.txt'))
  if (sumsRes.status !== 200 || sumsRes.body.replace(/\r\n/g, '\n').trim() !== sumsText.trim()) {
    throw new Error(`回滚版本 v${versionStr} 缺少有效 SHA256SUMS.txt，拒绝回滚`)
  }
  await store.assertOwned()
  await publishLatest(client, cfg, manifestRes.body, liveState)
  await client.putText(keyOf(rootPrefix, 'SHA256SUMS.txt'), sumsText, {
    contentType: 'text/plain; charset=utf-8',
    cacheControl: 'no-cache, no-store, must-revalidate',
  })
  await pruneOldVersions(client, cfg, versionStr, false, store)
  console.log(`  ✓ 已验证并回滚根更新清单至 v${versionStr}`)
}

async function main() {
  const cliOpts = parseCliArgs(process.argv.slice(2))
  const cfg = loadConfig(cliOpts)

  const publicPrefixBase = joinEncodedUrl(cfg.publicBaseUrl, cfg.bucket, cfg.prefix)

  console.log('============================================================')
  console.log(' AgentDeck S3 / RustFS 一键发布流水线')
  console.log(`  上传端点 : ${cfg.endpoint || '(未配置)'} (bucket=${cfg.bucket}, prefix=${cfg.prefix || '/'})`)
  console.log(`  公网入口 : ${publicPrefixBase}/update-windows-amd64.json`)
  console.log(`  留存策略 : 保留最近 ${cfg.keepVersions} 个完整版本`)
  if (cliOpts.dryRun) console.log('  运行模式 : DRY-RUN（演练，不执行远端修改）')
  console.log('============================================================')

  if (!cliOpts.dryRun && (!cfg.endpoint || !cfg.accessKey || !cfg.secretKey)) {
    throw new Error(
      `缺少 S3 上传配置！请先复制 .env.release.example 为 ${path.basename(cfg.localEnvPath)}，并填入 RELEASE_S3_ENDPOINT、RELEASE_S3_ACCESS_KEY 与 RELEASE_S3_SECRET_KEY。`
    )
  }

  const client = new S3Client(cfg)

  const store = new ReleaseStore(client, cfg.prefix)
  try {
    if (cliOpts.unlock) {
      if (cliOpts.bump || cliOpts.pruneOnly || cliOpts.initBucketOnly || cliOpts.rollback !== null) throw new Error('--unlock 不能与发布、清理或回滚操作组合')
      if (!cliOpts.dryRun) await store.unlock(cliOpts.unlock)
      console.log(cliOpts.dryRun ? '[dry-run] 将解除指定的异常执行权；未修改远端' : '异常执行权恢复完成；未发布或删除任何版本文件')
      return
    }
    if (cliOpts.rollback !== null) {
      if (cliOpts.bump || cliOpts.skipBuild || cliOpts.withTest || cliOpts.pruneOnly || cliOpts.initBucketOnly) {
        throw new Error('--rollback 必须单独执行，不能与构建、递增或清理参数组合')
      }
      if (!cliOpts.dryRun) {
        await store.acquire()
        try {
          await rollbackRetainedVersion(client, cfg, cliOpts.rollback, false, store)
        } finally {
          await store.release()
        }
      } else {
        await rollbackRetainedVersion(client, cfg, cliOpts.rollback, true, store)
      }
      return
    }
    if (!cliOpts.pruneOnly && !cliOpts.dryRun) await ensureBucketReady(client, cfg, false, false)
    if (!cliOpts.dryRun) await store.acquire()
    try {
      if (cliOpts.pruneOnly) {
        await pruneOldVersions(client, cfg, null, cliOpts.dryRun, store)
        return
      }
      await ensureBucketReady(client, cfg, cliOpts.dryRun)
      if (cliOpts.initBucketOnly) return
      if (cliOpts.overwriteIncomplete) console.log('同版本自动校验续传已启用；不会清空目录或覆盖不同内容的对象')

      if (cliOpts.bump) {
        if (cliOpts.dryRun) {
          console.log('[dry-run] 将递增 package.json 版本号')
        } else {
          await runCommandBounded(
            process.execPath,
            [path.join(ROOT_DIR, 'app', 'scripts', 'version.mjs')],
            '递增应用版本号',
            { timeoutSec: 30 }
          )
        }
      }

      const version = readAppVersion()
      const versionNum = parseStrictPositiveVersion(version)
      const publicVersionBase = joinEncodedUrl(publicPrefixBase, `v${version}`)

      const preLive = cliOpts.dryRun ? null : await fetchRemoteLiveManifest(client, cfg)
      if (!cliOpts.dryRun) {
        assertVersionReleaseAllowed(versionNum, preLive, store)
        if (store.state.pendingPrune && !preLive.exists) throw new Error('最新清单缺失，无法安全恢复历史清理')
        await store.resumePrune(preLive.referencedVersions)
        assertVersionReleaseAllowed(versionNum, preLive, store)
      }

      // Step 2: 本地打包（受 Windows Job Object 与总超时托管）
      const buildStartedAtMs = Date.now()
      if (!cliOpts.skipBuild) {
        console.log(`[2/4] 打包 AgentDeck v${version} 双产物...`)
        if (cliOpts.dryRun) {
          console.log(
            `  [dry-run] 将调用 app/scripts/package.ps1 -BaseDownloadURL "${publicVersionBase}"${cliOpts.fast ? '' : ' -Ultra'}${cliOpts.withTest ? ' -WithTest' : ''} (总超时 ${cfg.buildTimeoutSec}s)`
          )
        } else {
          const psArgs = [
            '-NoProfile',
            '-NonInteractive',
            '-ExecutionPolicy',
            'Bypass',
            '-File',
            path.join(ROOT_DIR, 'app', 'scripts', 'package.ps1'),
            '-BaseDownloadURL',
            publicVersionBase,
          ]
          if (!cliOpts.fast) psArgs.push('-Ultra')
          if (cliOpts.withTest) psArgs.push('-WithTest')
          if (cliOpts.notes) psArgs.push('-Notes', cliOpts.notes)
          await runCommandBounded('powershell.exe', psArgs, `Windows 双产物打包 v${version}`, {
            timeoutSec: cfg.buildTimeoutSec,
            env: buildPackageSubprocessEnv(cfg),
          })
        }
      } else {
        console.log(`[2/4] 跳过构建（--skip-build），直接检查本地 dist/ v${version} 产物...`)
      }

      // Step 3: 核验 dist/ 文件并生成规范化清单（单次哈希复用，避免重复读盘 3 次）
      const distDir = path.join(ROOT_DIR, 'dist')
      const manifestPath = path.join(distDir, 'update-windows-amd64.json')
      const rawManifest = fs.existsSync(manifestPath)
        ? JSON.parse(fs.readFileSync(manifestPath, 'utf8').replace(/^\uFEFF/, ''))
        : {}
      if (cliOpts.notes) {
        rawManifest.notes = cliOpts.notes.trim()
      }

      const { portableFile, installerFile } = await resolveDistArtifacts({
        distDir,
        version,
        rawManifest,
        skipBuild: cliOpts.skipBuild,
        buildStartedAtMs,
      })
      const portableName = portableFile.name
      const installerName = installerFile.name

      const versionPrefix = cfg.prefix ? `${cfg.prefix}/v${version}` : `v${version}`
      const rootPrefix = cfg.prefix ? `${cfg.prefix}` : ''
      const keyOf = (base, name) => (base ? `${base}/${name}` : name)

      const deltaFiles = await signArtifactsAndBuildDeltas({
        client,
        cfg,
        version,
        versionPrefix,
        preLive,
        portableFile,
        installerFile,
        dryRun: cliOpts.dryRun,
      })

      const normalizedManifest = buildNormalizedManifest(rawManifest, {
        version,
        publicVersionBaseUrl: publicVersionBase,
        portableFile,
        installerFile,
        deltaFiles,
      })
      let manifestText = `${JSON.stringify(normalizedManifest, null, 2)}\n`
      const sumsLines = [
        `${portableFile.sha256}  ${portableFile.name}`,
        `${installerFile.sha256}  ${installerFile.name}`,
        ...deltaFiles.map((d) => `${d.sha256}  ${d.name}`),
      ]
      const sumsText = `${sumsLines.join('\n')}\n`

      const noCache = 'no-cache, no-store, must-revalidate'

      console.log(`[3/4] 上传 v${version} 产物到对象存储（并发不可变条件写 + 复核后切换根清单）...`)
      if (cliOpts.dryRun) {
        console.log(`  [dry-run] 1) ${keyOf(versionPrefix, portableName)} (${formatMB(portableFile.sizeBytes)}) [If-None-Match: *]`)
        console.log(`  [dry-run] 2) ${keyOf(versionPrefix, installerName)} (${formatMB(installerFile.sizeBytes)}) [If-None-Match: *]`)
        console.log(`  [dry-run] 3) ${keyOf(versionPrefix, 'SHA256SUMS.txt')} [If-None-Match: *]`)
        console.log(`  [dry-run] 4) ${keyOf(versionPrefix, 'update-windows-amd64.json')} [If-None-Match: *]`)
        console.log(`  [dry-run] 5) ${keyOf(rootPrefix, 'update-windows-amd64.json')} [ETag 条件提交, no-cache]`)
        console.log(`  [dry-run] 6) ${keyOf(rootPrefix, 'SHA256SUMS.txt')} [no-cache]`)
        console.log('  [dry-run] 将发布的清单内容:')
        console.log(manifestText.trim().split('\n').map((l) => `    ${l}`).join('\n'))
      } else {
        await store.assertOwned()
        manifestText = await selectImmutableManifest(client, keyOf(versionPrefix, 'update-windows-amd64.json'), normalizedManifest, preLive, cliOpts.notes)
        if (preLive.exists && preLive.versionNum === versionNum) assertManifestMatches(preLive.manifest, normalizedManifest, cliOpts.notes)
        await uploadVersionArtifactsOrdered({
          client,
          cfg,
          version,
          versionPrefix,
          portableFile,
          installerFile,
          deltaFiles,
          sumsText,
          manifestText,
        })

        await store.assertOwned()
        // 根清单是发布提交点，严格在全部版本产物提交完成后再以 ETag 条件写切换；响应丢失时校验读回内容。
        await publishLatest(client, cfg, manifestText, preLive)
        await client.putText(keyOf(rootPrefix, 'SHA256SUMS.txt'), sumsText, {
          contentType: 'text/plain; charset=utf-8', cacheControl: noCache,
        })
        console.log('  ✓ 全部产物与根更新清单上传完成')
      }

      // Step 4: 清理旧版本，只保留最近 N 个完整版本（自动保护根清单生效版本）
      await pruneOldVersions(client, cfg, version, cliOpts.dryRun, store)

      console.log('\n[完成] 发布摘要:')
      console.log(`  版本     : v${version}`)
      console.log(`  更新清单 : ${publicPrefixBase}/update-windows-amd64.json`)
      console.log(`  便携版   : ${normalizedManifest.portableUrl} (${formatMB(portableFile.sizeBytes)})`)
      console.log(`  安装包   : ${normalizedManifest.installerUrl} (${formatMB(installerFile.sizeBytes)})`)
      console.log('  官网验证 : https://agentdeck.itssx.com（无需重发官网，刷新即自动更新版本与体积）')
    } finally {
      if (!cliOpts.dryRun) await store.release()
    }
  } finally {
    client.close()
  }
}

export async function ensureLockedDeltaAvailable({
  client,
  cfg,
  version,
  versionPrefix,
  portableFile,
  df,
  rebuildDeltaFn = null,
  distDir = path.join(ROOT_DIR, 'dist'),
  deltaCacheDir = path.join(ROOT_DIR, '.agent_tmp', 'delta_cache'),
}) {
  const keyOf = (base, name) => (base ? `${base}/${name}` : name)
  const k = keyOf(versionPrefix, df.name)
  if (df.path && fs.existsSync(df.path)) {
    await reuseImmutableFile(client, k, df, 'application/octet-stream', { quietProgress: true })
    return
  }
  const dig = await client.getObjectDigest(k)
  if (dig.status === 200) {
    if (dig.sha256 !== df.sha256 || dig.sizeBytes !== df.sizeBytes) {
      throw new Error(`已锁定差分产物远端校验不一致: ${k}`)
    }
    return
  }
  if (dig.status !== 404) {
    throw new Error(`校验已锁定差分产物失败 ${k}: HTTP ${dig.status}`)
  }

  // 若远端缺失该锁定差分且新工作区无本地文件，尝试按源版本便携包重建并补传（恢复异常中断上传）
  const fromVer = String(df.fromVersion || '').trim()
  const cacheDir = deltaCacheDir
  fs.mkdirSync(cacheDir, { recursive: true })
  const cleanPrefix = String(cfg?.prefix || '').replace(/^\/+|\/+$/g, '')

  let oldZipPath = ''
  for (const candName of [PORTABLE_ARTIFACT_NAME(fromVer), LEGACY_PORTABLE_ARTIFACT_NAME(fromVer)]) {
    const localDist = path.join(distDir, candName)
    if (fs.existsSync(localDist)) {
      oldZipPath = localDist
      break
    }
    const cached = path.join(cacheDir, candName)
    if (fs.existsSync(cached)) {
      oldZipPath = cached
      break
    }
    const objKey = cleanPrefix ? `${cleanPrefix}/v${fromVer}/${candName}` : `v${fromVer}/${candName}`
    const dl = await client.downloadFile(objKey, cached)
    if (dl.status === 200) {
      oldZipPath = cached
      break
    }
  }
  if (!oldZipPath) {
    throw new Error(`已锁定差分产物在远端与本地均缺失且无法获取 v${fromVer} 源便携包重建: ${k}`)
  }

  const outPath = path.join(cacheDir, df.name)
  let built
  if (typeof rebuildDeltaFn === 'function') {
    built = await rebuildDeltaFn({ fromVer, version, oldZipPath, newZipPath: portableFile.path, outPath })
  } else {
    const gendeltaExe = await ensureGendeltaBinary()
    if (!gendeltaExe) {
      throw new Error(`无法重建缺失差分产物（gendelta 源码不可用）: ${k}`)
    }
    const signEnv = cfg?.signingPrivateKey ? { RELEASE_SIGNING_PRIVATE_KEY: cfg.signingPrivateKey } : {}
    built = await runGendeltaJSON(
      gendeltaExe,
      ['diff', '-from', fromVer, '-to', version, '-old-zip', oldZipPath, '-new-zip', portableFile.path, '-out', outPath],
      `重建缺失的 v${fromVer} -> v${version} 增量补丁`,
      signEnv
    )
  }
  if (!built || String(built.sha256 || '').toLowerCase() !== df.sha256 || Number(built.sizeBytes) !== df.sizeBytes) {
    fs.rmSync(outPath, { force: true })
    throw new Error(`重建差分产物与已锁定清单摘要不一致: ${k}`)
  }
  await reuseImmutableFile(
    client,
    k,
    { path: outPath, sha256: df.sha256, sizeBytes: df.sizeBytes, name: df.name },
    'application/octet-stream',
    { quietProgress: true }
  )
}

export async function uploadVersionArtifactsOrdered({
  client,
  cfg,
  version,
  versionPrefix,
  portableFile,
  installerFile,
  deltaFiles,
  sumsText,
  manifestText,
  rebuildDeltaFn = null,
  distDir = path.join(ROOT_DIR, 'dist'),
  deltaCacheDir = path.join(ROOT_DIR, '.agent_tmp', 'delta_cache'),
}) {
  const keyOf = (base, name) => (base ? `${base}/${name}` : name)
  // 阶段 A：先并发提交全部二进制与差分文件，全部确认落盘后再提交清单与校验和，
  // 杜绝清单先成功而某个差分上传中断导致新工作区锁定缺失差分的半截状态！
  const binaryTasks = [
    () => reuseImmutableFile(client, keyOf(versionPrefix, portableFile.name), portableFile, 'application/zip', { quietProgress: true }),
    () => reuseImmutableFile(client, keyOf(versionPrefix, installerFile.name), installerFile, 'application/vnd.microsoft.portable-executable', { quietProgress: true }),
    ...deltaFiles.map((df) => () =>
      ensureLockedDeltaAvailable({ client, cfg, version, versionPrefix, portableFile, df, rebuildDeltaFn, distDir, deltaCacheDir })
    ),
  ]
  await runWithConcurrency(binaryTasks, UPLOAD_CONCURRENCY, (task) => task())

  // 阶段 B：全部二进制与差分就绪后，再提交版本目录的 SHA256SUMS.txt 与不可变版本清单
  const metadataTasks = [
    () => reuseImmutableText(client, keyOf(versionPrefix, 'SHA256SUMS.txt'), sumsText, 'text/plain; charset=utf-8'),
    () => reuseImmutableText(client, keyOf(versionPrefix, 'update-windows-amd64.json'), manifestText, 'application/json; charset=utf-8'),
  ]
  await runWithConcurrency(metadataTasks, UPLOAD_CONCURRENCY, (task) => task())
}

const isDirectEntry =
  process.argv[1] && path.resolve(process.argv[1]) === path.resolve(__filename)

if (isDirectEntry) {
  let completedOk = false
  process.on('beforeExit', () => {
    if (!completedOk && !process.exitCode) {
      console.error('\n[发布失败] 异步发布流程意外挂起未完成，已强制返回失败退出码。')
      process.exit(1)
    }
  })
  main()
    .then(() => {
      completedOk = true
    })
    .catch((err) => {
      completedOk = true
      console.error(`\n[发布失败] ${err.message}`)
      process.exit(1)
    })
}
