import assert from 'node:assert/strict'
import test from 'node:test'
import * as mod from '../src/data/release_info.ts'

test('[#9] network outage or HTTP 500 returns error state without falling back to stale v1 links', async () => {
  const customBase = 'https://download.example.invalid/custom'

  const netRes = await mod.fetchLatestReleaseManifest(undefined, {
    baseUrl: customBase,
    fetchImpl: async () => {
      throw new Error('ECONNREFUSED')
    },
  })
  assert.equal(netRes.status, 'error')
  assert.equal(netRes.reason, 'network')
  assert.equal(netRes.feedUrl, `${customBase}/update-windows-amd64.json`)
  assert.equal('manifest' in netRes, false)

  const httpRes = await mod.fetchLatestReleaseManifest(undefined, {
    baseUrl: customBase,
    fetchImpl: async () => new Response('down', { status: 503 }),
  })
  assert.equal(httpRes.status, 'error')
  assert.equal(httpRes.reason, 'http')
  assert.equal(httpRes.httpStatus, 503)
})

test('[#9] manifest missing or invalid SHA256 is rejected instead of mixing v1 checksums or sizes', async () => {
  const validSha = 'a'.repeat(64)

  // 缺 portableSha256
  const missingShaRes = await mod.fetchLatestReleaseManifest(undefined, {
    baseUrl: 'https://cdn.example.com/releases/agent_deck',
    fetchImpl: async () =>
      new Response(
        JSON.stringify({
          version: '5',
          portableUrl: 'v5/agent_deck_v5_windows_amd64_portable.zip',
          installerUrl: 'v5/agent_deck_v5_windows_amd64_setup.exe',
          installerSha256: validSha,
        }),
        { status: 200, headers: { 'content-type': 'application/json' } }
      ),
  })
  assert.equal(missingShaRes.status, 'error')
  assert.equal(missingShaRes.reason, 'invalid_manifest')

  // 非法短 SHA256
  assert.equal(
    mod.parseReleaseManifest({
      version: '5',
      portableUrl: 'v5/p.zip',
      portableSha256: 'deadbeef',
      installerUrl: 'v5/s.exe',
      installerSha256: validSha,
    }),
    null
  )
})

test('[#9] valid manifest without size omits size cleanly instead of showing stale v1 size', async () => {
  const shaP = '1'.repeat(64)
  const shaI = '2'.repeat(64)
  const customBase = 'https://dl.custom.test/agent_deck'

  const res = await mod.fetchLatestReleaseManifest(undefined, {
    baseUrl: customBase,
    fetchImpl: async () =>
      new Response(
        JSON.stringify({
          version: '5',
          portableUrl: 'v5/agent_deck_v5_windows_amd64_portable.zip',
          portableSha256: shaP.toUpperCase(),
          installerUrl: 'v5/agent_deck_v5_windows_amd64_setup.exe',
          installerSha256: shaI,
        }),
        { status: 200, headers: { 'content-type': 'application/json' } }
      ),
  })

  assert.equal(res.status, 'ready')
  assert.equal(res.manifest.version, '5')
  assert.equal(res.manifest.portableUrl, `${customBase}/v5/agent_deck_v5_windows_amd64_portable.zip`)
  assert.equal(res.manifest.portableSha256, shaP)
  assert.equal(res.manifest.portableSizeBytes, undefined)
  assert.equal(res.manifest.installerSizeBytes, undefined)
  assert.equal(mod.formatFileSizeMB(res.manifest.portableSizeBytes), '')
  assert.equal(mod.formatFileSizeMB(71889854), '68.6 MB')

  // applyVersionText 在 null 版本时不输出 v1 或 vnull
  assert.equal(mod.applyVersionText('Download Windows v1', '5'), 'Download Windows v5')
  assert.equal(mod.applyVersionText('Download Windows v1', null), 'Download Windows')
  assert.equal(mod.applyVersionText('RELEASE V1 · VERIFIED', null), 'LATEST RELEASE · VERIFIED')
})
