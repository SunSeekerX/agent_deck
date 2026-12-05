import assert from 'node:assert/strict'
import { spawn, spawnSync } from 'node:child_process'
import crypto from 'node:crypto'
import fs from 'node:fs'
import http from 'node:http'
import os from 'node:os'
import path from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import {
  buildCanonicalQueryString,
  buildCorsXml,
  buildNormalizedManifest,
  buildPublicReadPolicy,
  canonicalizeUrlPathname,
  extractReferencedVersionsFromManifest,
  joinEncodedUrl,
  normalizeS3Endpoint,
  parseEnvFile,
  parseListObjectsV2Xml,
  planVersionPrune,
  runCommandBounded,
  S3Client,
  signAwsV4,
} from './release_s3.mjs'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const ROOT_DIR = path.resolve(__dirname, '..', '..')

function makeCompleteVersionObjects(prefix, ver) {
  const base = prefix ? `${prefix}/v${ver}` : `v${ver}`
  return [
    { key: `${base}/agent_deck_v${ver}_windows_amd64_portable.zip`, size: 70_000_000 },
    { key: `${base}/agent_deck_v${ver}_windows_amd64_setup.exe`, size: 60_000_000 },
    { key: `${base}/SHA256SUMS.txt`, size: 200 },
    { key: `${base}/update-windows-amd64.json`, size: 600 },
  ]
}

function sha256(buf) {
  return crypto.createHash('sha256').update(buf).digest('hex')
}

function createMockS3(options = {}) {
  const buckets = new Set(options.initialBuckets || ['releases'])
  const objects = new Map(options.initialObjects || [])
  const requests = []
  let failOnceOrAlways = options.hook || null

  const server = http.createServer((req, res) => {
    const parsed = new URL(req.url, 'http://127.0.0.1')
    const rawPath = parsed.pathname
    const segs = rawPath.split('/').filter(Boolean).map((s) => decodeURIComponent(s))
    const bucket = segs[0] || ''
    const key = segs.slice(1).join('/')

    const chunks = []
    req.on('data', (c) => chunks.push(c))
    req.on('end', () => {
      const body = Buffer.concat(chunks)
      const record = {
        method: req.method,
        rawPath,
        search: parsed.search,
        bucket,
        key,
        headers: { ...req.headers },
        size: body.length,
        body,
      }
      requests.push(record)

      const continueRequest = () => {
        if (!bucket) {
          res.writeHead(400)
          res.end('missing bucket')
          return
        }

        // Bucket-level operations
        if (!key) {
          if (req.method === 'HEAD') {
            res.writeHead(buckets.has(bucket) ? 200 : 404)
            res.end()
            return
          }
          if (req.method === 'PUT' && parsed.searchParams.has('policy')) {
            res.writeHead(options.policyStatus ?? 204)
            res.end(options.policyStatus >= 400 ? 'AccessDenied' : '')
            return
          }
          if (req.method === 'PUT' && parsed.searchParams.has('cors')) {
            res.writeHead(options.corsStatus ?? 200)
            res.end(options.corsStatus >= 400 ? 'AccessDenied' : '')
            return
          }
          if (req.method === 'PUT') {
            buckets.add(bucket)
            res.writeHead(200)
            res.end()
            return
          }
          if (req.method === 'GET' && parsed.searchParams.get('list-type') === '2') {
            const prefix = parsed.searchParams.get('prefix') || ''
            const matched = []
            for (const [k, val] of objects.entries()) {
              if (k.startsWith(prefix)) {
                matched.push({ key: k, size: val.body.length })
              }
            }
            matched.sort((a, b) => (a.key < b.key ? -1 : a.key > b.key ? 1 : 0))
            const xml = [
              '<?xml version="1.0" encoding="UTF-8"?>',
              '<ListBucketResult>',
              '<IsTruncated>false</IsTruncated>',
              ...matched.map((m) => `<Contents><Key>${m.key}</Key><Size>${m.size}</Size></Contents>`),
              '</ListBucketResult>',
            ].join('')
            res.writeHead(200, { 'content-type': 'application/xml' })
            res.end(xml)
            return
          }
        }

        // Object-level operations
        if (req.method === 'GET') {
          const entry = objects.get(key)
          if (!entry) {
            res.writeHead(404)
            res.end('NoSuchKey')
            return
          }
          res.writeHead(200, { 'content-type': entry.contentType || 'application/octet-stream', etag: entry.etag })
          res.end(entry.body)
          return
        }
        if (req.method === 'PUT') {
          if (req.headers['if-none-match'] === '*' && objects.has(key)) {
            res.writeHead(412)
            res.end('PreconditionFailed')
            return
          }
          if (req.headers['if-match'] && req.headers['if-match'] !== objects.get(key)?.etag) {
            res.writeHead(412)
            res.end('PreconditionFailed')
            return
          }
          objects.set(key, {
            body,
            contentType: req.headers['content-type'] || 'application/octet-stream',
            cacheControl: req.headers['cache-control'] || '',
            etag: `"${sha256(body).slice(0, 16)}"`,
          })
          res.writeHead(200, { etag: objects.get(key).etag })
          res.end()
          return
        }
        if (req.method === 'DELETE') {
          objects.delete(key)
          res.writeHead(204)
          res.end()
          return
        }

        res.writeHead(405)
        res.end()
      }
      if (failOnceOrAlways && failOnceOrAlways(record, req, res, { buckets, objects, continueRequest })) return
      continueRequest()
    })
  })

  return new Promise((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address()
      resolve({
        endpoint: `http://127.0.0.1:${addr.port}`,
        buckets,
        objects,
        requests,
        close: () => { server.closeAllConnections(); return new Promise((r) => server.close(r)) },
      })
    })
  })
}

function runNodeScript(scriptPath, args, env, timeoutMs = 30000) {
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, [scriptPath, ...args], {
      env,
      stdio: ['ignore', 'pipe', 'pipe'],
      shell: false,
    })
    let stdout = ''
    let stderr = ''
    let settled = false
    const timer = setTimeout(() => {
      if (settled) return
      settled = true
      try {
        if (process.platform === 'win32' && child.pid) {
          spawnSync('taskkill.exe', ['/PID', String(child.pid), '/T', '/F'], { stdio: 'ignore' })
        } else {
          child.kill('SIGKILL')
        }
      } catch {}
      reject(new Error(`runNodeScript timed out after ${timeoutMs}ms: ${scriptPath} ${args.join(' ')}`))
    }, timeoutMs)
    child.stdout.on('data', (d) => {
      stdout += d.toString('utf8')
    })
    child.stderr.on('data', (d) => {
      stderr += d.toString('utf8')
    })
    child.on('error', (err) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      reject(err)
    })
    child.on('close', (status, signal) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      resolve({ status, signal, stdout, stderr })
    })
  })
}

function makeTempReleaseWorkspace(version, { portableBody = 'PORTABLE-V' + version, setupBody = 'SETUP-V' + version } = {}) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'agent_deck_rel_test_'))
  const scriptsDir = path.join(dir, 'app', 'scripts')
  const distDir = path.join(dir, 'dist')
  fs.mkdirSync(scriptsDir, { recursive: true })
  fs.mkdirSync(distDir, { recursive: true })
  fs.copyFileSync(path.join(ROOT_DIR, 'app', 'scripts', 'release_s3.mjs'), path.join(scriptsDir, 'release_s3.mjs'))
  fs.copyFileSync(path.join(ROOT_DIR, 'app', 'scripts', 'release_store.mjs'), path.join(scriptsDir, 'release_store.mjs'))
  if (fs.existsSync(path.join(ROOT_DIR, 'app', 'scripts', 'run_in_job.ps1'))) {
    fs.copyFileSync(path.join(ROOT_DIR, 'app', 'scripts', 'run_in_job.ps1'), path.join(scriptsDir, 'run_in_job.ps1'))
  }
  fs.writeFileSync(path.join(dir, 'package.json'), JSON.stringify({ name: 'agent_deck', version: String(version) }))
  fs.writeFileSync(path.join(distDir, `agent_deck_v${version}_windows_amd64_portable.zip`), portableBody)
  fs.writeFileSync(path.join(distDir, `agent_deck_v${version}_windows_amd64_setup.exe`), setupBody)
  return {
    dir,
    scriptPath: path.join(scriptsDir, 'release_s3.mjs'),
    cleanup: () => fs.rmSync(dir, { recursive: true, force: true }),
  }
}

function seedRemoteVersion(objects, prefix, ver, publicBase = 'http://127.0.0.1/releases') {
  const cleanPrefix = prefix ? `${prefix}` : ''
  const vPrefix = cleanPrefix ? `${cleanPrefix}/v${ver}` : `v${ver}`
  const pBuf = Buffer.from(`PORTABLE-CONTENT-V${ver}`)
  const sBuf = Buffer.from(`SETUP-CONTENT-V${ver}`)
  const pName = `agent_deck_v${ver}_windows_amd64_portable.zip`
  const sName = `agent_deck_v${ver}_windows_amd64_setup.exe`
  const manifest = {
    version: String(ver),
    channel: 'stable',
    publishedAt: '2026-12-05T00:00:00Z',
    notes: `v${ver}`,
    portableUrl: joinEncodedUrl(publicBase, cleanPrefix, `v${ver}`, pName),
    portableSha256: sha256(pBuf),
    portableSizeBytes: pBuf.length,
    installerUrl: joinEncodedUrl(publicBase, cleanPrefix, `v${ver}`, sName),
    installerSha256: sha256(sBuf),
    installerSizeBytes: sBuf.length,
  }
  const mBuf = Buffer.from(JSON.stringify(manifest, null, 2))
  const sumsBuf = Buffer.from(`${manifest.portableSha256}  ${pName}\n${manifest.installerSha256}  ${sName}\n`)
  objects.set(`${vPrefix}/${pName}`, { body: pBuf, contentType: 'application/zip', etag: `"p${ver}"` })
  objects.set(`${vPrefix}/${sName}`, { body: sBuf, contentType: 'application/octet-stream', etag: `"s${ver}"` })
  objects.set(`${vPrefix}/SHA256SUMS.txt`, { body: sumsBuf, contentType: 'text/plain', etag: `"c${ver}"` })
  objects.set(`${vPrefix}/update-windows-amd64.json`, { body: mBuf, contentType: 'application/json', etag: `"m${ver}"` })
  return { manifest, mBuf, sumsBuf }
}

// --- 纯逻辑单元测试 ---

test('planVersionPrune keeps latest 3 complete versions, ignores incomplete dirs, and preserves live version within cap', () => {
  const objects = [
    { key: 'agent_deck/update-windows-amd64.json', size: 600 },
    { key: 'agent_deck/SHA256SUMS.txt', size: 220 },
    { key: 'agent_deck/feeds/disk_rules/manifest.json', size: 1200 },
    ...makeCompleteVersionObjects('agent_deck', 1),
    ...makeCompleteVersionObjects('agent_deck', 2),
    ...makeCompleteVersionObjects('agent_deck', 3),
    ...makeCompleteVersionObjects('agent_deck', 4),
    ...makeCompleteVersionObjects('agent_deck', 10),
    // 残缺上传 v11（只有便携包，没有安装包和清单）不得挤掉正式版本
    { key: 'agent_deck/v11/agent_deck_v11_windows_amd64_portable.zip', size: 75_000_000 },
  ]

  const plan = planVersionPrune(objects, {
    prefix: 'agent_deck',
    keepVersions: 3,
    liveVersions: [10],
  })

  assert.deepEqual(plan.keptVersions, [10, 4, 3])
  assert.deepEqual(plan.prunedVersions, [2, 1])
  assert.deepEqual(plan.incompleteVersions, [11])
  assert.equal(plan.deleteObjects.some((o) => o.key.includes('/v11/')), false)
  assert.equal(plan.deleteObjects.some((o) => o.key.includes('feeds/')), false)

  // 当根清单仍指向较老的 v1，同时存在完整 v2/v3/v4 时：必须保住 v1 且总数严格 <= 3（保留 v4, v3, v1，清理 v2）
  const liveOldPlan = planVersionPrune(
    [
      ...makeCompleteVersionObjects('agent_deck', 1),
      ...makeCompleteVersionObjects('agent_deck', 2),
      ...makeCompleteVersionObjects('agent_deck', 3),
      ...makeCompleteVersionObjects('agent_deck', 4),
    ],
    { prefix: 'agent_deck', keepVersions: 3, liveVersions: [1] }
  )
  assert.deepEqual(liveOldPlan.keptVersions, [4, 3, 1])
  assert.deepEqual(liveOldPlan.prunedVersions, [2])
})

test('planVersionPrune does NOT delete live v1 when v2-v4 are incomplete uploads', () => {
  const objects = [
    ...makeCompleteVersionObjects('agent_deck', 1),
    { key: 'agent_deck/v2/agent_deck_v2_windows_amd64_portable.zip', size: 100 },
    { key: 'agent_deck/v3/agent_deck_v3_windows_amd64_portable.zip', size: 100 },
    { key: 'agent_deck/v4/agent_deck_v4_windows_amd64_portable.zip', size: 100 },
  ]
  const plan = planVersionPrune(objects, { prefix: 'agent_deck', keepVersions: 3, liveVersions: [1] })
  assert.deepEqual(plan.keptVersions, [1])
  assert.deepEqual(plan.prunedVersions, [])
  assert.equal(plan.deleteObjects.length, 0)
})

test('extractReferencedVersionsFromManifest extracts both declared version and URL-embedded version', () => {
  const versions = extractReferencedVersionsFromManifest(
    {
      version: '1',
      portableUrl: 'https://ossacc.itssx.com/releases/agent_deck/v1/agent_deck_v1_windows_amd64_portable.zip',
      installerUrl: 'https://ossacc.itssx.com/releases/agent_deck/v2/agent_deck_v2_windows_amd64_setup.exe',
    },
    'agent_deck'
  )
  assert.deepEqual(versions, [2, 1])
})

test('normalizeS3Endpoint, parseEnvFile, parseListObjectsV2Xml, policy and CORS helpers work', () => {
  assert.equal(normalizeS3Endpoint('https://s3.example.com/rustfs/console/'), 'https://s3.example.com')
  assert.equal(normalizeS3Endpoint('s3.example.com/'), 'https://s3.example.com')
  assert.equal(normalizeS3Endpoint(''), '')

  const parsed = parseEnvFile(`
    # comment
    RELEASE_S3_BUCKET=releases
    RELEASE_S3_ACCESS_KEY="ak_test"
    RELEASE_S3_SECRET_KEY='sk_test=123'
  `)
  assert.equal(parsed.RELEASE_S3_BUCKET, 'releases')
  assert.equal(parsed.RELEASE_S3_ACCESS_KEY, 'ak_test')
  assert.equal(parsed.RELEASE_S3_SECRET_KEY, 'sk_test=123')

  const xml = `<?xml version="1.0" encoding="UTF-8"?>
    <ListBucketResult>
      <IsTruncated>true</IsTruncated>
      <NextContinuationToken>tok&amp;1</NextContinuationToken>
      <Contents><Key>agent_deck/v1/a.zip</Key><Size>1234</Size></Contents>
    </ListBucketResult>`
  const page = parseListObjectsV2Xml(xml)
  assert.equal(page.isTruncated, true)
  assert.equal(page.nextContinuationToken, 'tok&1')
  assert.deepEqual(page.objects, [{ key: 'agent_deck/v1/a.zip', size: 1234 }])

  const policy = JSON.parse(buildPublicReadPolicy('releases'))
  assert.equal(policy.Statement[0].Resource[0], 'arn:aws:s3:::releases/*')
  const cors = buildCorsXml('https://agentdeck.itssx.com,*')
  assert.match(cors, /<AllowedOrigin>https:\/\/agentdeck\.itssx\.com<\/AllowedOrigin>/)
})

test('[#10] signAwsV4 and joinEncodedUrl never double-encode Chinese or space prefixes', () => {
  assert.equal(buildCanonicalQueryString({ prefix: '中文 路径/v', 'list-type': '2' }), 'list-type=2&prefix=%E4%B8%AD%E6%96%87%20%E8%B7%AF%E5%BE%84%2Fv')
  assert.equal(
    canonicalizeUrlPathname('/releases/%E4%B8%AD%E6%96%87%20%E5%89%8D%E7%BC%80/v1/test%20name.zip'),
    '/releases/%E4%B8%AD%E6%96%87%20%E5%89%8D%E7%BC%80/v1/test%20name.zip'
  )

  const signed = signAwsV4({
    method: 'PUT',
    url: 'https://s3.example.com/releases/%E4%B8%AD%E6%96%87%20%E5%89%8D%E7%BC%80/v1/file%20name.zip',
    query: {},
    headers: { 'content-type': 'application/zip' },
    payloadHash: 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
    accessKey: 'AKIAEXAMPLE',
    secretKey: 'SECRETEXAMPLE',
    region: 'us-east-1',
    now: new Date('2026-12-05T10:00:00Z'),
  })
  assert.equal(signed.canonicalUri, '/releases/%E4%B8%AD%E6%96%87%20%E5%89%8D%E7%BC%80/v1/file%20name.zip')
  assert.equal(signed.canonicalUri.includes('%25'), false)

  const m = buildNormalizedManifest(
    {},
    {
      version: '1',
      publicVersionBaseUrl: joinEncodedUrl('https://cdn.example.com', 'releases', '中文 前缀', 'v1'),
      portableFile: { name: 'agent_deck_v1_windows_amd64_portable.zip', sha256: 'a'.repeat(64), sizeBytes: 123 },
      installerFile: { name: 'agent_deck_v1_windows_amd64_setup.exe', sha256: 'b'.repeat(64), sizeBytes: 456 },
    }
  )
  assert.equal(
    m.portableUrl,
    'https://cdn.example.com/releases/%E4%B8%AD%E6%96%87%20%E5%89%8D%E7%BC%80/v1/agent_deck_v1_windows_amd64_portable.zip'
  )
})

// --- 端到端 Mock S3 回归测试（直接覆盖复核报告 #1, #2, #3, #6, #8, #10） ---

test('[#1 & #6] blocks republishing same version (immutable cache) and blocks downgrading older version over newer live manifest', async () => {
  const mock = await createMockS3()
  const ws1 = makeTempReleaseWorkspace(1, { portableBody: 'NEW-V1-SHOULD-NOT-OVERWRITE' })
  const ws2 = makeTempReleaseWorkspace(2)
  try {
    const baseEnv = {
      ...process.env,
      RELEASE_S3_ENDPOINT: mock.endpoint,
      RELEASE_PUBLIC_BASE_URL: mock.endpoint,
      RELEASE_S3_BUCKET: 'releases',
      RELEASE_S3_PREFIX: 'agent_deck',
      RELEASE_S3_ACCESS_KEY: 'testak',
      RELEASE_S3_SECRET_KEY: 'testsk',
    }

    // 首次发布 v1 成功，且所有不可变文件均携带 If-None-Match: *
    const first = await runNodeScript(ws1.scriptPath, ['--skip-build'], baseEnv)
    assert.equal(first.status, 0, first.stderr || first.stdout)
    const v1Put = mock.requests.find((r) => r.method === 'PUT' && r.key === 'agent_deck/v1/agent_deck_v1_windows_amd64_portable.zip')
    assert.equal(v1Put.headers['if-none-match'], '*')
    assert.equal(mock.requests.find((r) => r.method === 'PUT' && r.key === 'agent_deck/update-windows-amd64.json').headers['if-none-match'], '*')
    const origPortable = mock.objects.get('agent_deck/v1/agent_deck_v1_windows_amd64_portable.zip').body.toString()

    // 再次重复发布 v1（改了包内容）：必须失败退出非 0 且原包完全不被覆盖！
    fs.writeFileSync(path.join(ws1.dir, 'dist', 'agent_deck_v1_windows_amd64_portable.zip'), 'MUTATED-V1')
    const dup = await runNodeScript(ws1.scriptPath, ['--skip-build'], baseEnv)
    assert.notEqual(dup.status, 0)
    assert.equal(mock.objects.get('agent_deck/v1/agent_deck_v1_windows_amd64_portable.zip').body.toString(), origPortable)

    // 发布 v2 成功
    const pub2 = await runNodeScript(ws2.scriptPath, ['--skip-build'], baseEnv)
    assert.equal(pub2.status, 0, pub2.stderr || pub2.stdout)
    assert.equal(JSON.parse(mock.objects.get('agent_deck/update-windows-amd64.json').body.toString()).version, '2')

    // 尝试用旧版本 v1 覆盖 v2：必须失败退出非 0 且根清单仍保持 v2！
    const downgrade = await runNodeScript(ws1.scriptPath, ['--skip-build'], baseEnv)
    assert.notEqual(downgrade.status, 0)
    assert.equal(JSON.parse(mock.objects.get('agent_deck/update-windows-amd64.json').body.toString()).version, '2')
  } finally {
    ws1.cleanup()
    ws2.cleanup()
    await mock.close()
  }
})

test('[#6] concurrent publish race: aborts switching root manifest if another release published a newer version mid-upload', async () => {
  let injectedNewer = false
  const mock = await createMockS3({
    hook(record, _req, _res, { objects }) {
      // 当 v3 的版本清单写入瞬间，模拟并发任务已抢先发布了 v4 并切换了根清单
      if (!injectedNewer && record.method === 'PUT' && record.key === 'agent_deck/v3/update-windows-amd64.json') {
        injectedNewer = true
        const { mBuf, sumsBuf } = seedRemoteVersion(objects, 'agent_deck', 4, 'http://127.0.0.1/releases')
        objects.set('agent_deck/update-windows-amd64.json', { body: mBuf, contentType: 'application/json', etag: '"v4"' })
        objects.set('agent_deck/SHA256SUMS.txt', { body: sumsBuf, contentType: 'text/plain', etag: '"s4"' })
      }
      return false
    },
  })
  const ws3 = makeTempReleaseWorkspace(3)
  try {
    seedLive(mock, 1)
    const res = await runNodeScript(ws3.scriptPath, ['--skip-build'], {
      ...process.env,
      RELEASE_S3_ENDPOINT: mock.endpoint,
      RELEASE_PUBLIC_BASE_URL: mock.endpoint,
      RELEASE_S3_BUCKET: 'releases',
      RELEASE_S3_PREFIX: 'agent_deck',
      RELEASE_S3_ACCESS_KEY: 'testak',
      RELEASE_S3_SECRET_KEY: 'testsk',
    })
    assert.notEqual(res.status, 0, 'concurrent newer release must abort switching root manifest')
    assert.equal(JSON.parse(mock.objects.get('agent_deck/update-windows-amd64.json').body.toString()).version, '4')
    assert.equal(mock.requests.find((r) => r.method === 'PUT' && r.key === 'agent_deck/update-windows-amd64.json').headers['if-match'], '"live1"')
  } finally {
    ws3.cleanup()
    await mock.close()
  }
})

test('[#2] truncated/aborted S3 upload response rejects, retries, and exits non-zero instead of silent exit 0', async () => {
  let putAttempts = 0
  const mock = await createMockS3({
    hook(record, req, res) {
      if (record.method === 'PUT' && record.key.endsWith('_portable.zip')) {
        putAttempts++
        // 发送不完整响应头后直接销毁连接，复现“响应中途断开”场景
        res.writeHead(200, { 'content-length': '9999' })
        res.write('partial')
        req.socket.destroy()
        return true
      }
      return false
    },
  })
  const ws = makeTempReleaseWorkspace(1)
  try {
    const res = await runNodeScript(ws.scriptPath, ['--skip-build'], {
      ...process.env,
      RELEASE_S3_ENDPOINT: mock.endpoint,
      RELEASE_PUBLIC_BASE_URL: mock.endpoint,
      RELEASE_S3_BUCKET: 'releases',
      RELEASE_S3_PREFIX: 'agent_deck',
      RELEASE_S3_ACCESS_KEY: 'testak',
      RELEASE_S3_SECRET_KEY: 'testsk',
    })
    assert.notEqual(res.status, 0, 'truncated response must fail with non-zero exit code')
    assert.equal(putAttempts, 3, 'should retry 3 times on aborted response')
    assert.equal(mock.objects.has('agent_deck/update-windows-amd64.json'), false, 'must never publish root manifest after aborted upload')
  } finally {
    ws.cleanup()
    await mock.close()
  }
})

test('[#3] --prune-only protects live manifest version and ignores incomplete v2-v4 directories', async () => {
  const mock = await createMockS3()
  const { mBuf, sumsBuf } = seedRemoteVersion(mock.objects, 'agent_deck', 1, `${mock.endpoint}/releases`)
  mock.objects.set('agent_deck/update-windows-amd64.json', { body: mBuf, contentType: 'application/json', etag: '"live1"' })
  mock.objects.set('agent_deck/SHA256SUMS.txt', { body: sumsBuf, contentType: 'text/plain', etag: '"sums1"' })
  // 注入 3 个残缺上传目录 v2, v3, v4
  for (const v of [2, 3, 4]) {
    mock.objects.set(`agent_deck/v${v}/agent_deck_v${v}_windows_amd64_portable.zip`, {
      body: Buffer.from(`INCOMPLETE-${v}`),
      contentType: 'application/zip',
      etag: `"inc${v}"`,
    })
  }

  const ws = makeTempReleaseWorkspace(1)
  try {
    const res = await runNodeScript(ws.scriptPath, ['--prune-only'], {
      ...process.env,
      RELEASE_S3_ENDPOINT: mock.endpoint,
      RELEASE_PUBLIC_BASE_URL: mock.endpoint,
      RELEASE_S3_BUCKET: 'releases',
      RELEASE_S3_PREFIX: 'agent_deck',
      RELEASE_S3_ACCESS_KEY: 'testak',
      RELEASE_S3_SECRET_KEY: 'testsk',
    })
    assert.equal(res.status, 0, res.stderr || res.stdout)
    assert.equal(mock.objects.has('agent_deck/v1/agent_deck_v1_windows_amd64_portable.zip'), true, 'live v1 must survive prune')
    assert.equal(mock.objects.has('agent_deck/v1/agent_deck_v1_windows_amd64_setup.exe'), true)
  } finally {
    ws.cleanup()
    await mock.close()
  }
})

test('[#8] policy or CORS 403 aborts release by default and does not write manifest', async () => {
  const mock = await createMockS3({ policyStatus: 403, corsStatus: 403 })
  const ws = makeTempReleaseWorkspace(1)
  try {
    const baseEnv = {
      ...process.env,
      RELEASE_S3_ENDPOINT: mock.endpoint,
      RELEASE_PUBLIC_BASE_URL: mock.endpoint,
      RELEASE_S3_BUCKET: 'releases',
      RELEASE_S3_PREFIX: 'agent_deck',
      RELEASE_S3_ACCESS_KEY: 'testak',
      RELEASE_S3_SECRET_KEY: 'testsk',
    }
    const denied = await runNodeScript(ws.scriptPath, ['--skip-build'], baseEnv)
    assert.notEqual(denied.status, 0, '403 on bucket policy/CORS must fail by default')
    assert.equal(mock.objects.has('agent_deck/update-windows-amd64.json'), false)

    // 显式传 --skip-bucket-config 才允许跳过策略/CORS 写入
    const explicitSkip = await runNodeScript(ws.scriptPath, ['--skip-build', '--skip-bucket-config'], baseEnv)
    assert.equal(explicitSkip.status, 0, explicitSkip.stderr || explicitSkip.stdout)
    assert.equal(mock.objects.has('agent_deck/update-windows-amd64.json'), true)
  } finally {
    ws.cleanup()
    await mock.close()
  }
})

test('[#10] end-to-end upload with Chinese + space prefix keeps single-encoded S3 key and manifest URL aligned', async () => {
  const mock = await createMockS3()
  const ws = makeTempReleaseWorkspace(1)
  const prefix = '中文 发布/子 目录'
  try {
    const res = await runNodeScript(ws.scriptPath, ['--skip-build'], {
      ...process.env,
      RELEASE_S3_ENDPOINT: mock.endpoint,
      RELEASE_PUBLIC_BASE_URL: mock.endpoint,
      RELEASE_S3_BUCKET: 'releases',
      RELEASE_S3_PREFIX: prefix,
      RELEASE_S3_ACCESS_KEY: 'testak',
      RELEASE_S3_SECRET_KEY: 'testsk',
    })
    assert.equal(res.status, 0, res.stderr || res.stdout)
    const putReq = mock.requests.find((r) => r.method === 'PUT' && r.key.endsWith('_portable.zip'))
    assert.ok(putReq, 'expected portable zip PUT request')
    assert.equal(putReq.rawPath.includes('%25'), false, `double-encoded path detected: ${putReq.rawPath}`)
    assert.equal(putReq.key, `${prefix}/v1/agent_deck_v1_windows_amd64_portable.zip`)

    const manifest = JSON.parse(mock.objects.get(`${prefix}/update-windows-amd64.json`).body.toString())
    assert.equal(new URL(manifest.portableUrl).pathname, putReq.rawPath)
  } finally {
    ws.cleanup()
    await mock.close()
  }
})

// --- [#11] Windows Job Object 总超时与孙进程树回收真实演练 ---

test('[#11] runCommandBounded enforces timeout and kills entire Windows child+grandchild tree via Job Object', async () => {
  if (process.platform !== 'win32') return

  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'agent_deck_job_test_'))
  const pidFile = path.join(tmpDir, 'grandchild.pid')
  try {
    // 父 powershell 启动孙 powershell 休眠 30s，并把孙 PID 写入 pidFile，自身随后休眠 30s
    const psCode = `$g = Start-Process -FilePath powershell.exe -ArgumentList '-NoProfile','-NonInteractive','-Command','Start-Sleep -Seconds 30' -PassThru -WindowStyle Hidden; [IO.File]::WriteAllText('${pidFile.replace(/'/g, "''")}', [string]$g.Id); Start-Sleep -Seconds 30`
    let caught = null
    const startedAt = Date.now()
    try {
      await runCommandBounded(
        'powershell.exe',
        ['-NoProfile', '-NonInteractive', '-Command', psCode],
        'Job Object 孙进程超时回收测试',
        { cwd: tmpDir, timeoutSec: 3 }
      )
    } catch (err) {
      caught = err
    }
    const elapsedMs = Date.now() - startedAt
    assert.ok(caught, 'expected bounded command to reject on timeout')
    assert.match(caught.message, /超过总超时上限/)
    assert.ok(elapsedMs < 15000, `timeout cleanup took too long: ${elapsedMs}ms`)

    assert.equal(fs.existsSync(pidFile), true, 'expected grandchild PID file to have been created before timeout')
    const grandchildPid = Number.parseInt(fs.readFileSync(pidFile, 'utf8').trim(), 10)
    assert.ok(Number.isInteger(grandchildPid) && grandchildPid > 0)

    // 验证孙进程已经被 Job Object 彻底回收（在 Windows 进程表彻底不存在）
    const check = spawnSync(
      'powershell.exe',
      ['-NoProfile', '-NonInteractive', '-Command', `if (Get-Process -Id ${grandchildPid} -ErrorAction SilentlyContinue) { exit 1 } else { exit 0 }`],
      { stdio: 'ignore' }
    )
    assert.equal(check.status, 0, `grandchild PID ${grandchildPid} leaked after Job Object timeout!`)
  } finally {
    fs.rmSync(tmpDir, { recursive: true, force: true })
  }
})

// --- [#4, #5, #7] 部署配置静态安全守卫 ---

test('[#4, #5, #7] Jenkinsfiles enforce bash shebang + automatic first-connection host keys, and Nginx blocks hidden dotfiles', () => {
  for (const relPath of ['website/Jenkinsfile', 'website/deploy/jenkins_pipeline.groovy']) {
    const content = fs.readFileSync(path.join(ROOT_DIR, relPath), 'utf8')
    // 禁止取消主机校验
    assert.equal(content.includes('StrictHostKeyChecking=no'), false, `${relPath} must not disable StrictHostKeyChecking`)
    assert.equal(content.includes('UserKnownHostsFile=/dev/null'), false, `${relPath} must not discard UserKnownHostsFile`)
    assert.match(content, /StrictHostKeyChecking=accept-new/, `${relPath} must automatically remember new host keys`)
    assert.equal(content.includes('AGENTDECK_DEPLOY_KNOWN_HOSTS'), false, `${relPath} must not require manual host-key configuration`)

    // 每个使用 set -euo pipefail 的多行 sh 块都必须以紧贴的 #!/usr/bin/env bash 开头（不能在 dash 下报错）
    const shBlocks = [...content.matchAll(/sh\s+'''([\s\S]*?)'''/g)]
    assert.ok(shBlocks.length >= 2, `${relPath} should contain multi-line sh blocks`)
    for (const m of shBlocks) {
      if (m[1].includes('pipefail')) {
        assert.equal(
          m[1].startsWith('#!/usr/bin/env bash\n') || m[1].startsWith('#!/usr/bin/env bash\r\n'),
          true,
          `${relPath} sh block using pipefail must start at index 0 with #!/usr/bin/env bash`
        )
      }
    }
  }

  const nginx = fs.readFileSync(path.join(ROOT_DIR, 'website', 'deploy', 'nginx_site.conf'), 'utf8')
  assert.match(nginx, /autoindex\s+off;/, 'nginx_site.conf must disable autoindex')
  assert.match(nginx, /location\s+~\s+\/\\\.\(\?!well-known/, 'nginx_site.conf must block hidden dotfiles except /.well-known/')
  assert.match(nginx, /deny\s+all;/, 'nginx_site.conf dotfile block must deny all')
})

function releaseEnv(mock, owner = 'testak') {
  return {
    ...process.env,
    RELEASE_S3_ENDPOINT: mock.endpoint,
    RELEASE_PUBLIC_BASE_URL: mock.endpoint,
    RELEASE_S3_BUCKET: 'releases',
    RELEASE_S3_PREFIX: 'agent_deck',
    RELEASE_S3_ACCESS_KEY: owner,
    RELEASE_S3_SECRET_KEY: 'testsk',
    RELEASE_SKIP_BUCKET_CONFIG: 'false',
    RELEASE_KEEP_VERSIONS: '3',
  }
}

function seedLive(mock, version) {
  const { mBuf, sumsBuf } = seedRemoteVersion(mock.objects, 'agent_deck', version, `${mock.endpoint}/releases`)
  mock.objects.set('agent_deck/update-windows-amd64.json', { body: mBuf, etag: `"live${version}"` })
  mock.objects.set('agent_deck/SHA256SUMS.txt', { body: sumsBuf, etag: `"sums${version}"` })
}

function deferred() {
  let resolve
  const promise = new Promise((r) => { resolve = r })
  return { promise, resolve }
}

function recordOwner(record) {
  return /Credential=([^/]+)/.exec(record.headers.authorization || '')?.[1]
}

function storeRecord(objects, record) {
  objects.set(record.key, { body: record.body, contentType: record.headers['content-type'], etag: `"${sha256(record.body).slice(0, 16)}"` })
}

test('publication lock admits only one writer when both initially read the same empty state', { timeout: 20000 }, async () => {
  const reads = []
  let synchronize = true
  const mock = await createMockS3({
    hook(record, _req, res) {
      if (synchronize && record.method === 'GET' && record.key === 'agent_deck/.release/state.json') {
        reads.push(res)
        if (reads.length === 2) {
          synchronize = false
          for (const response of reads) { response.writeHead(404); response.end() }
        }
        return true
      }
      return false
    },
  })
  const a = makeTempReleaseWorkspace(2)
  const b = makeTempReleaseWorkspace(3)
  try {
    seedLive(mock, 1)
    const attempts = await Promise.all([
      runNodeScript(a.scriptPath, ['--skip-build'], releaseEnv(mock, 'writer_a')),
      runNodeScript(b.scriptPath, ['--skip-build'], releaseEnv(mock, 'writer_b')),
    ])
    assert.deepEqual(attempts.map((r) => r.status).sort(), [0, 1])
    const winner = attempts[0].status === 0 ? 2 : 3
    assert.equal(JSON.parse(mock.objects.get('agent_deck/update-windows-amd64.json').body).version, String(winner))
    const loser = winner === 2 ? 3 : 2
    assert.equal(mock.requests.some((r) => r.method === 'PUT' && r.key.startsWith(`agent_deck/v${loser}/`)), false)
    assert.equal(JSON.parse(mock.objects.get('agent_deck/.release/state.json').body).owner, null)
  } finally { a.cleanup(); b.cleanup(); await mock.close() }
})

test('an in-flight publication excludes both pruning and incomplete overwrite without mixing artifact bytes', { timeout: 20000 }, async () => {
  const uploaded = deferred()
  let pausedResponse
  const mock = await createMockS3({
    hook(record, _req, res, { objects }) {
      if (recordOwner(record) === 'writer_a' && record.method === 'PUT' && record.key.endsWith('_portable.zip')) {
        storeRecord(objects, record)
        pausedResponse = res
        res.writeHead(200, { etag: objects.get(record.key).etag, 'content-length': '1' })
        uploaded.resolve()
        return true
      }
      return false
    },
  })
  const a = makeTempReleaseWorkspace(2, { portableBody: 'A', setupBody: 'A-setup' })
  const b = makeTempReleaseWorkspace(2, { portableBody: 'B', setupBody: 'B-setup' })
  let writer
  try {
    seedLive(mock, 1)
    writer = runNodeScript(a.scriptPath, ['--skip-build'], releaseEnv(mock, 'writer_a'))
    await uploaded.promise
    const conflicts = await Promise.all([
      runNodeScript(b.scriptPath, ['--skip-build', '--overwrite-incomplete'], releaseEnv(mock, 'writer_b')),
      runNodeScript(b.scriptPath, ['--prune-only'], releaseEnv(mock, 'pruner')),
    ])
    assert.ok(conflicts.every((r) => r.status !== 0 && /持有执行权/.test(r.stderr)))
    assert.equal(mock.requests.some((r) => r.method === 'DELETE' && r.key.startsWith('agent_deck/v')), false)
    pausedResponse.end('x')
    assert.equal((await writer).status, 0)
    const live = JSON.parse(mock.objects.get('agent_deck/update-windows-amd64.json').body)
    assert.equal(live.portableSha256, sha256(mock.objects.get('agent_deck/v2/agent_deck_v2_windows_amd64_portable.zip').body))
  } finally { if (pausedResponse && !pausedResponse.writableEnded) pausedResponse.end('x'); if (writer) await writer; a.cleanup(); b.cleanup(); await mock.close() }
})

test('a pending deletion excludes a new publisher until its old snapshot has finished deleting', { timeout: 20000 }, async () => {
  const deleting = deferred()
  let continueDelete
  let resumed = false
  const resumeDelete = () => {
    if (!resumed && continueDelete) { resumed = true; continueDelete() }
  }
  const mock = await createMockS3({
    hook(record, _req, _res, { continueRequest }) {
      if (!continueDelete && record.method === 'DELETE' && record.key.startsWith('agent_deck/v1/')) {
        continueDelete = continueRequest
        deleting.resolve()
        return true
      }
      return false
    },
  })
  const ws = makeTempReleaseWorkspace(5)
  let prune
  try {
    for (const version of [1, 2, 3]) seedRemoteVersion(mock.objects, 'agent_deck', version, `${mock.endpoint}/releases`)
    seedLive(mock, 4)
    prune = runNodeScript(ws.scriptPath, ['--prune-only'], releaseEnv(mock, 'pruner'))
    await deleting.promise
    const publish = await runNodeScript(ws.scriptPath, ['--skip-build'], releaseEnv(mock, 'publisher'))
    assert.notEqual(publish.status, 0)
    assert.equal(mock.requests.some((r) => r.method === 'PUT' && r.key.startsWith('agent_deck/v5/')), false)
    resumeDelete()
    assert.equal((await prune).status, 0)
    assert.equal(mock.objects.has('agent_deck/v4/agent_deck_v4_windows_amd64_portable.zip'), true)
  } finally { resumeDelete(); if (prune) await prune; ws.cleanup(); await mock.close() }
})

test('partly deleted historical releases resume from the persisted exact deletion list', { timeout: 20000 }, async () => {
  let fail = true
  const mock = await createMockS3({ hook(record, _req, res) {
    if (fail && record.method === 'DELETE' && record.key === 'agent_deck/v1/agent_deck_v1_windows_amd64_setup.exe') {
      res.writeHead(403); res.end('denied'); return true
    }
    return false
  } })
  const ws = makeTempReleaseWorkspace(4)
  try {
    for (const version of [1, 2, 3]) seedRemoteVersion(mock.objects, 'agent_deck', version, `${mock.endpoint}/releases`)
    seedLive(mock, 4)
    const first = await runNodeScript(ws.scriptPath, ['--prune-only'], releaseEnv(mock))
    assert.notEqual(first.status, 0)
    assert.equal(mock.objects.has('agent_deck/v1/agent_deck_v1_windows_amd64_portable.zip'), false)
    const state = JSON.parse(mock.objects.get('agent_deck/.release/state.json').body)
    assert.equal(state.owner, null)
    assert.deepEqual(state.pendingPrune.versions, [1])
    const unrelatedKey = 'agent_deck/v1/unrelated_note.txt'
    mock.objects.set(unrelatedKey, { body: Buffer.from('preserve'), etag: '"unknown"' })
    fail = false
    const retry = await runNodeScript(ws.scriptPath, ['--prune-only'], releaseEnv(mock))
    assert.equal(retry.status, 0, retry.stderr)
    for (const entry of makeCompleteVersionObjects('agent_deck', 1)) assert.equal(mock.objects.has(entry.key), false)
    assert.equal(mock.objects.has(unrelatedKey), true)
    assert.equal(JSON.parse(mock.objects.get('agent_deck/.release/state.json').body).pendingPrune, null)
    for (const v of [2, 3, 4]) assert.equal(mock.objects.has(`agent_deck/v${v}/agent_deck_v${v}_windows_amd64_portable.zip`), true)
  } finally { ws.cleanup(); await mock.close() }
})

test('a failed root commit resumes the exact immutable artifacts and original manifest without a version bump', { timeout: 20000 }, async () => {
  let fail = true
  const mock = await createMockS3({ hook(record, _req, res) {
    if (fail && record.method === 'PUT' && record.key === 'agent_deck/update-windows-amd64.json') {
      res.writeHead(503); res.end('unavailable'); return true
    }
    return false
  } })
  const ws = makeTempReleaseWorkspace(2)
  try {
    seedLive(mock, 1)
    assert.notEqual((await runNodeScript(ws.scriptPath, ['--skip-build'], releaseEnv(mock))).status, 0)
    assert.equal(JSON.parse(mock.objects.get('agent_deck/update-windows-amd64.json').body).version, '1')
    const original = Buffer.from(mock.objects.get('agent_deck/v2/update-windows-amd64.json').body)
    const beforeRetry = mock.requests.length
    fail = false
    const retry = await runNodeScript(ws.scriptPath, ['--skip-build'], releaseEnv(mock))
    assert.equal(retry.status, 0, retry.stderr)
    assert.deepEqual(mock.objects.get('agent_deck/update-windows-amd64.json').body, original)
    assert.equal(mock.requests.slice(beforeRetry).some((r) => r.method === 'PUT' && r.key.startsWith('agent_deck/v2/')), false)
    const again = await runNodeScript(ws.scriptPath, ['--skip-build'], releaseEnv(mock))
    assert.equal(again.status, 0, again.stderr)
  } finally { ws.cleanup(); await mock.close() }
})

test('committed uploads with lost responses are recovered by checking remote bytes, including root commit', { timeout: 20000 }, async () => {
  const lost = new Set()
  const targets = new Set(['agent_deck/v1/agent_deck_v1_windows_amd64_portable.zip', 'agent_deck/update-windows-amd64.json'])
  const mock = await createMockS3({ hook(record, _req, res, { objects }) {
    if (record.method === 'PUT' && targets.has(record.key) && !lost.has(record.key)) {
      lost.add(record.key); storeRecord(objects, record)
      res.writeHead(503); res.end('response lost after commit'); return true
    }
    return false
  } })
  const ws = makeTempReleaseWorkspace(1)
  try {
    const result = await runNodeScript(ws.scriptPath, ['--skip-build'], releaseEnv(mock))
    assert.equal(result.status, 0, result.stderr)
    assert.equal(lost.size, 2)
    const live = JSON.parse(mock.objects.get('agent_deck/update-windows-amd64.json').body)
    assert.equal(live.portableSha256, sha256(mock.objects.get('agent_deck/v1/agent_deck_v1_windows_amd64_portable.zip').body))
    assert.equal(JSON.parse(mock.objects.get('agent_deck/.release/state.json').body).owner, null)
  } finally { ws.cleanup(); await mock.close() }
})

test('different bytes in an incomplete version are never removed even with the legacy overwrite flag', { timeout: 20000 }, async () => {
  const mock = await createMockS3()
  const ws = makeTempReleaseWorkspace(2, { portableBody: 'NEW-BYTES' })
  try {
    seedLive(mock, 1)
    const key = 'agent_deck/v2/agent_deck_v2_windows_amd64_portable.zip'
    mock.objects.set(key, { body: Buffer.from('OLD-BYTES'), etag: '"old"' })
    const res = await runNodeScript(ws.scriptPath, ['--skip-build', '--overwrite-incomplete'], releaseEnv(mock))
    assert.notEqual(res.status, 0)
    assert.equal(mock.objects.get(key).body.toString(), 'OLD-BYTES')
    assert.equal(mock.requests.some((r) => r.method === 'DELETE' && r.key.startsWith('agent_deck/v')), false)
  } finally { ws.cleanup(); await mock.close() }
})

test('storage without conditional write support is rejected before any artifact can be uploaded', { timeout: 20000 }, async () => {
  const mock = await createMockS3({ hook(record, _req, res, { objects }) {
    if (record.method === 'PUT' && record.key.includes('/.release/check_')) {
      storeRecord(objects, record); res.writeHead(200, { etag: objects.get(record.key).etag }); res.end(); return true
    }
    return false
  } })
  const ws = makeTempReleaseWorkspace(1)
  try {
    const res = await runNodeScript(ws.scriptPath, ['--skip-build'], releaseEnv(mock))
    assert.notEqual(res.status, 0)
    assert.match(res.stderr, /条件写/)
    assert.equal(mock.requests.some((r) => r.method === 'PUT' && r.key.startsWith('agent_deck/v')), false)
    assert.equal([...mock.objects.keys()].some((key) => key.includes('/.release/check_')), false)
  } finally { ws.cleanup(); await mock.close() }
})

test('sequential successful publications keep exactly three historical artifact sets and protect unrelated files', { timeout: 30000 }, async () => {
  const mock = await createMockS3()
  const workspaces = []
  try {
    for (const version of [1, 2, 3, 4, 5]) {
      const ws = makeTempReleaseWorkspace(version)
      workspaces.push(ws)
      if (version === 4) mock.objects.set('agent_deck/v1/user_note.txt', { body: Buffer.from('not a release artifact'), etag: '"note"' })
      const res = await runNodeScript(ws.scriptPath, ['--skip-build'], releaseEnv(mock))
      assert.equal(res.status, 0, res.stderr)
    }
    for (const version of [1, 2, 3, 4, 5]) {
      for (const obj of makeCompleteVersionObjects('agent_deck', version)) assert.equal(mock.objects.has(obj.key), version >= 3)
    }
    assert.equal(mock.objects.has('agent_deck/v1/user_note.txt'), true)
    const state = JSON.parse(mock.objects.get('agent_deck/.release/state.json').body)
    assert.equal(state.owner, null)
    assert.equal(state.pendingPrune, null)
    assert.equal(state.retiredThrough, 2)
    assert.equal(JSON.parse(mock.objects.get('agent_deck/update-windows-amd64.json').body).version, '5')
  } finally { for (const ws of workspaces) ws.cleanup(); await mock.close() }
})

test('an abandoned owner is never stolen by age and only its exact token can unlock without publishing', { timeout: 20000 }, async () => {
  const mock = await createMockS3()
  const ws = makeTempReleaseWorkspace(1)
  const key = 'agent_deck/.release/state.json'
  try {
    mock.objects.set(key, {
      body: Buffer.from(JSON.stringify({ schema: 1, owner: { token: 'test_abandoned_owner', startedAt: '2000-01-01T00:00:00Z' }, retiredThrough: 0, pendingPrune: null })),
      etag: '"abandoned"',
    })
    const blocked = await runNodeScript(ws.scriptPath, ['--skip-build'], releaseEnv(mock))
    assert.notEqual(blocked.status, 0)
    assert.match(blocked.stderr, /持有执行权/)
    const wrong = await runNodeScript(ws.scriptPath, ['--unlock', 'wrong_owner'], releaseEnv(mock))
    assert.notEqual(wrong.status, 0)
    assert.equal(JSON.parse(mock.objects.get(key).body).owner.token, 'test_abandoned_owner')
    const unlock = await runNodeScript(ws.scriptPath, ['--unlock', 'test_abandoned_owner'], releaseEnv(mock))
    assert.equal(unlock.status, 0, unlock.stderr)
    assert.equal(JSON.parse(mock.objects.get(key).body).owner, null)
    assert.equal(mock.requests.some((r) => r.method === 'PUT' && r.key.startsWith('agent_deck/v')), false)
    assert.equal((await runNodeScript(ws.scriptPath, ['--skip-build'], releaseEnv(mock))).status, 0)
  } finally { ws.cleanup(); await mock.close() }
})

test('an incomplete upload resumes matching bytes without any deletion or re-upload of the existing object', { timeout: 20000 }, async () => {
  let failInstaller = true
  const mock = await createMockS3({ hook(record, _req, res) {
    if (failInstaller && record.method === 'PUT' && record.key.endsWith('_setup.exe')) {
      res.writeHead(403); res.end('upload interrupted'); return true
    }
    return false
  } })
  const ws = makeTempReleaseWorkspace(1)
  try {
    assert.notEqual((await runNodeScript(ws.scriptPath, ['--skip-build'], releaseEnv(mock))).status, 0)
    const beforeRetry = mock.requests.length
    failInstaller = false
    const result = await runNodeScript(ws.scriptPath, ['--skip-build'], releaseEnv(mock))
    assert.equal(result.status, 0, result.stderr)
    assert.equal(mock.requests.slice(beforeRetry).some((r) => r.method === 'PUT' && r.key.endsWith('_portable.zip')), false)
    assert.equal(mock.requests.some((r) => r.method === 'DELETE' && r.key.startsWith('agent_deck/v')), false)
  } finally { ws.cleanup(); await mock.close() }
})

test('retry repairs the checksum mirror after the authoritative root manifest has already committed', { timeout: 20000 }, async () => {
  let failMirror = true
  const mock = await createMockS3({ hook(record, _req, res) {
    if (failMirror && record.method === 'PUT' && record.key === 'agent_deck/SHA256SUMS.txt') {
      res.writeHead(403); res.end('mirror unavailable'); return true
    }
    return false
  } })
  const ws = makeTempReleaseWorkspace(1)
  try {
    const first = await runNodeScript(ws.scriptPath, ['--skip-build'], releaseEnv(mock))
    assert.notEqual(first.status, 0)
    const committed = Buffer.from(mock.objects.get('agent_deck/update-windows-amd64.json').body)
    assert.equal(mock.objects.has('agent_deck/SHA256SUMS.txt'), false)
    failMirror = false
    const res = await runNodeScript(ws.scriptPath, ['--skip-build'], releaseEnv(mock))
    assert.equal(res.status, 0, res.stderr)
    assert.deepEqual(mock.objects.get('agent_deck/update-windows-amd64.json').body, committed)
    assert.deepEqual(mock.objects.get('agent_deck/SHA256SUMS.txt').body, mock.objects.get('agent_deck/v1/SHA256SUMS.txt').body)
  } finally { ws.cleanup(); await mock.close() }
})
