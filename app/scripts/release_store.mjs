import crypto from 'node:crypto'

const NO_CACHE = 'no-cache, no-store, must-revalidate'
const IMMUTABLE_CACHE = 'public, max-age=31536000, immutable'
const SHA256_HEX_RE = /^[0-9a-f]{64}$/
const DEFAULT_PRUNE_CONCURRENCY = 6
const digest = (text) => crypto.createHash('sha256').update(text).digest('hex')

export async function runWithConcurrency(items, concurrency, worker) {
  if (!items.length) return
  const limit = Math.max(1, Math.min(Number(concurrency) || 1, items.length))
  let nextIndex = 0
  let firstError = null
  const runWorker = async () => {
    for (;;) {
      if (firstError) return
      const idx = nextIndex++
      if (idx >= items.length) return
      try {
        await worker(items[idx], idx)
      } catch (err) {
        if (!firstError) firstError = err
        return
      }
    }
  }
  await Promise.all(Array.from({ length: limit }, () => runWorker()))
  if (firstError) throw firstError
}

function checkedStatus(res, action) {
  if (res.status < 200 || res.status >= 300) throw new Error(`${action}: HTTP ${res.status}`)
  return res
}

function requireETag(res) {
  const etag = res.headers.etag
  if (typeof etag !== 'string' || !etag.trim()) throw new Error('对象存储未返回 ETag，无法安全执行条件写入')
  return etag
}

function parseState(res) {
  if (res.status === 404) return { state: { schema: 1, owner: null, retiredThrough: 0, pendingPrune: null }, etag: null }
  checkedStatus(res, '读取发布事务状态失败')
  let state
  try { state = JSON.parse(res.body) } catch { throw new Error('发布事务状态损坏，已中止操作') }
  if (state?.schema !== 1 || !Number.isSafeInteger(state.retiredThrough) || state.retiredThrough < 0 ||
      !(state.owner === null || (typeof state.owner?.token === 'string' && state.owner.token.length > 0)) ||
      !(state.pendingPrune === null || (Array.isArray(state.pendingPrune?.versions) && Array.isArray(state.pendingPrune?.keys)))) {
    throw new Error('发布事务状态格式无效，已中止操作')
  }
  return { state, etag: requireETag(res) }
}

// 所有发布、续传、清理共享同一把远端锁。锁不按时间抢占，避免旧请求在锁过期后继续删除新版本。
export class ReleaseStore {
  constructor(client, prefix, options = {}) {
    this.client = client
    this.prefix = prefix ? `${prefix}/` : ''
    this.key = `${this.prefix}.release/state.json`
    this.token = crypto.randomUUID()
    this.state = null
    this.etag = null
    this.owned = false
    this.pruneConcurrency = Math.max(1, Number(options.pruneConcurrency) || DEFAULT_PRUNE_CONCURRENCY)
  }

  async load() {
    return parseState(await this.client.getObjectText(this.key))
  }

  async replace(next, etag) {
    const body = `${JSON.stringify({ ...next, revision: crypto.randomUUID() })}\n`
    let res
    let failure
    try {
      res = await this.client.requestWithRetry({
        method: 'PUT', objectKey: this.key, body,
        headers: { 'content-type': 'application/json', 'cache-control': NO_CACHE, ...(etag ? { 'if-match': etag } : { 'if-none-match': '*' }) },
      })
    } catch (err) { failure = err }
    // PUT 可能已提交但响应丢失；只能在读回内容完全一致时承认成功。
    if (failure || !res || res.status < 200 || res.status >= 300) {
      const current = await this.client.getObjectText(this.key)
      if (current.status !== 200 || current.body !== body) {
        if (failure) throw failure
        throw new Error(`发布事务发生冲突，已中止操作 (HTTP ${res?.status ?? 'unknown'})`)
      }
      res = current
    }
    this.state = JSON.parse(body)
    this.etag = requireETag(res)
  }

  async acquire() {
    const current = await this.load()
    if (current.state.owner) {
      throw new Error(`另一个发布或清理任务持有执行权，已立即退出。若原任务已异常终止，确认它已停止后执行 --unlock ${current.state.owner.token}`)
    }
    await this.verifyConditionalWrites()
    await this.replace({ ...current.state, owner: { token: this.token, startedAt: new Date().toISOString() } }, current.etag)
    this.owned = true
  }

  async verifyConditionalWrites() {
    const key = `${this.prefix}.release/check_${this.token}`
    try {
      const first = await this.client.requestWithRetry({ method: 'PUT', objectKey: key, body: this.token, headers: { 'if-none-match': '*', 'cache-control': NO_CACHE } })
      checkedStatus(first, '验证对象存储条件写能力失败')
      requireETag(first)
      for (const headers of [{ 'if-none-match': '*' }, { 'if-match': '"not_the_current_etag"' }]) {
        const res = await this.client.requestWithRetry({ method: 'PUT', objectKey: key, body: 'conflict', headers })
        if (res.status !== 412) throw new Error('对象存储未正确执行 If-Match / If-None-Match 条件写，已停止发布')
      }
    } finally {
      await this.client.deleteObject(key)
    }
  }

  async assertOwned() {
    const current = await this.load()
    if (!this.owned || current.state.owner?.token !== this.token || current.etag !== this.etag) {
      throw new Error('发布执行权已变化，已停止写入和清理')
    }
  }

  async release() {
    if (!this.owned) return
    await this.assertOwned()
    await this.replace({ ...this.state, owner: null }, this.etag)
    this.owned = false
  }

  async unlock(token) {
    const current = await this.load()
    if (!current.state.owner || current.state.owner.token !== token) throw new Error('解锁标识与远端持有者不一致，未修改执行权')
    await this.replace({ ...current.state, owner: null }, current.etag)
  }

  async beginPrune(plan) {
    await this.assertOwned()
    if (this.state.pendingPrune) throw new Error('尚有未完成的历史清理，必须先恢复该任务')
    await this.replace({ ...this.state, pendingPrune: { versions: plan.prunedVersions, keys: plan.deleteObjects.map((obj) => obj.key) } }, this.etag)
  }

  async resumePrune(liveVersions) {
    const pending = this.state.pendingPrune
    if (!pending) return
    const versions = new Set(pending.versions)
    if (!versions.size || [...versions].some((v) => !Number.isSafeInteger(v) || v <= 0 || liveVersions.includes(v))) {
      throw new Error('待恢复的清理记录涉及当前生效版本或无效版本，已停止删除')
    }
    // 只允许恢复这条记录明确登记的版本内受管对象（含版本内合法 .delta 增量补丁），不根据目录名推测其他残留的归属。
    const allowedExactKeys = new Set([...versions].flatMap((v) => [
      `agent_deck_v${v}_win64_portable.zip`, `agent_deck_v${v}_win64_setup.exe`,
      `agent_deck_v${v}_windows_amd64_portable.zip`, `agent_deck_v${v}_windows_amd64_setup.exe`,
      'SHA256SUMS.txt', 'update-windows-amd64.json',
    ].map((name) => `${this.prefix}v${v}/${name}`)))
    const isAllowedKey = (key) => {
      if (allowedExactKeys.has(key)) return true
      if (!key.startsWith(this.prefix)) return false
      const rel = key.slice(this.prefix.length)
      const m = /^v(\d+)\/agent_deck_v(\d+)_to_v(\d+)_(?:win64|windows_amd64)\.delta$/.exec(rel)
      if (!m) return false
      const dirVer = Number.parseInt(m[1], 10)
      const fromVer = Number.parseInt(m[2], 10)
      const toVer = Number.parseInt(m[3], 10)
      return versions.has(dirVer) && toVer === dirVer && fromVer > 0 && fromVer < dirVer
    }
    if (!pending.keys.length || pending.keys.some((key) => !isAllowedKey(key))) {
      throw new Error('待恢复的清理记录包含越界对象，已停止删除')
    }
    await this.assertOwned()
    await runWithConcurrency(pending.keys, this.pruneConcurrency, (key) => this.client.deleteObject(key))
    await this.replace({
      ...this.state, pendingPrune: null,
      retiredThrough: Math.max(this.state.retiredThrough, ...versions),
    }, this.etag)
  }
}

async function verifyImmutableObject(client, key, { sha256, sizeBytes, readAction, mismatchMessage }) {
  if (typeof client.headObject === 'function') {
    const head = await client.headObject(key)
    if (head.status === 404) return false
    if (head.status !== 405 && head.status !== 501) {
      checkedStatus(head, readAction)
      const rawLen = head.headers?.['content-length']
      const headSize =
        rawLen !== undefined && /^\d+$/.test(String(rawLen).trim())
          ? Number.parseInt(String(rawLen).trim(), 10)
          : null
      const headSha = String(head.headers?.['x-amz-meta-sha256'] || '').trim().toLowerCase()
      if (headSize !== null && headSize !== sizeBytes) {
        throw new Error(mismatchMessage)
      }
      if (SHA256_HEX_RE.test(headSha)) {
        if (headSha !== sha256) {
          throw new Error(mismatchMessage)
        }
        if (headSize === sizeBytes) {
          return true
        }
      }
    }
  }
  const res = await client.getObjectDigest(key)
  if (res.status === 404) return false
  checkedStatus(res, readAction)
  if (res.sha256 !== sha256 || res.sizeBytes !== sizeBytes) {
    throw new Error(mismatchMessage)
  }
  return true
}

export async function reuseImmutableFile(client, key, file, contentType, options = {}) {
  const verify = () =>
    verifyImmutableObject(client, key, {
      sha256: file.sha256,
      sizeBytes: file.sizeBytes,
      readAction: `读取已上传文件失败 ${key}`,
      mismatchMessage: `同版本文件内容不同，禁止覆盖，请递增版本号: ${key}`,
    })
  if (await verify()) return
  try {
    await client.putFile(key, file.path, {
      contentType, cacheControl: IMMUTABLE_CACHE,
      expectedSha256: file.sha256,
      expectedSizeBytes: file.sizeBytes,
      extraHeaders: { 'if-none-match': '*', 'x-amz-meta-sha256': file.sha256 },
      quietProgress: Boolean(options.quietProgress),
    })
  } catch (err) {
    if (!await verify()) throw err
  }
}

export async function reuseImmutableText(client, key, text, contentType) {
  const expected = digest(text)
  const expectedSize = Buffer.byteLength(text)
  const verify = () =>
    verifyImmutableObject(client, key, {
      sha256: expected,
      sizeBytes: expectedSize,
      readAction: `读取已上传清单失败 ${key}`,
      mismatchMessage: `同版本清单内容不同，禁止覆盖，请递增版本号: ${key}`,
    })
  if (await verify()) return
  try {
    await client.putText(key, text, {
      contentType, cacheControl: IMMUTABLE_CACHE,
      extraHeaders: { 'if-none-match': '*', 'x-amz-meta-sha256': expected },
    })
  } catch (err) {
    if (!await verify()) throw err
  }
}
