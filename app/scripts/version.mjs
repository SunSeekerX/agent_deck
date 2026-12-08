import { readFile, writeFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const scriptDir = path.dirname(fileURLToPath(import.meta.url))
const pkgPath = path.resolve(scriptDir, '..', '..', 'package.json')
const goVerPath = path.resolve(scriptDir, '..', 'internal', 'core', 'updater', 'version.go')
const raw = await readFile(pkgPath, 'utf8')
const pkg = JSON.parse(raw)
const currentRaw = String(pkg.version || '1').trim().replace(/^v/i, '')

// 单整数递增版本号规则：1 -> 2 -> 3 ...（兼容从旧 x.y.z 平滑迁移）
const leading = currentRaw.match(/^(\d+)/)
const currentNum = leading ? Number.parseInt(leading[1], 10) : 1
if (!Number.isInteger(currentNum) || currentNum < 1) {
  throw new Error(`package.json version 格式无效: ${pkg.version}`)
}

const cmd = (process.argv[2] || '').toLowerCase()
let nextNum = currentNum + 1
if (cmd === 'set') {
  const target = Number.parseInt(String(process.argv[3] || '').replace(/^v/i, ''), 10)
  if (!Number.isInteger(target) || target < 1) {
    throw new Error(`目标版本号必须是正整数（如 1、2、3），收到: ${process.argv[3]}`)
  }
  nextNum = target
}

const next = String(nextNum)
pkg.version = next
await writeFile(pkgPath, JSON.stringify(pkg, null, 2) + '\n', 'utf8')

// 同步更新 Go 源码中默认 BuildVersion，确保本地 npm run dev / go run 与 package.json 版本始终一致
const goRaw = await readFile(goVerPath, 'utf8')
const verRe = /^(\s*BuildVersion\s*=\s*)"[^"]*"/m
if (!verRe.test(goRaw)) {
  throw new Error(`未在 ${goVerPath} 中找到 BuildVersion 默认定义`)
}
const goNext = goRaw.replace(verRe, `$1"${next}"`)
if (goNext !== goRaw) {
  await writeFile(goVerPath, goNext, 'utf8')
}

console.log(`[agent_deck] version: v${currentRaw} -> v${next} (${pkgPath}, ${goVerPath})`)
