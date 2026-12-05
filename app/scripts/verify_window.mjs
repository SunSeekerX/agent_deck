import { spawn } from 'node:child_process'
import { mkdir } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

if (process.platform !== 'win32') {
  throw new Error('请通过 Windows Node 与统一 Job Object 托管入口运行。')
}

const scriptDir = path.dirname(fileURLToPath(import.meta.url))
const rootDir = path.resolve(scriptDir, '..', '..')
const outDir = path.join(rootDir, '.agent_tmp', '20261203_agent_deck_ui_review')
await mkdir(outDir, { recursive: true })

const themes = process.argv.slice(2).filter(v => v === 'light' || v === 'dark')
const targets = themes.length > 0 ? themes : ['light', 'dark']

for (const theme of targets) {
  const code = await new Promise((resolve, reject) => {
    const child = spawn(
      'powershell.exe',
      [
        '-NoProfile',
        '-NonInteractive',
        '-ExecutionPolicy',
        'Bypass',
        '-File',
        path.join(scriptDir, 'verify_window.ps1'),
        '-OutputDirectory',
        outDir,
        '-Theme',
        theme,
      ],
      { cwd: rootDir, stdio: 'inherit', windowsHide: true }
    )
    child.once('error', reject)
    child.once('close', resolve)
  })
  if (code !== 0) {
    throw new Error(`真实窗口验证失败 (${theme})，退出码 ${code}`)
  }
}
