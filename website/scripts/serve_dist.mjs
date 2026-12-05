import http from 'node:http'
import fs from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const distDir = path.resolve(__dirname, '..', 'dist')
const port = Number(process.env.PORT || 4173)
const host = process.env.HOST || '127.0.0.1'

const MIME = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'application/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.json': 'application/json; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.webp': 'image/webp',
  '.ttf': 'font/ttf',
  '.woff2': 'font/woff2',
  '.txt': 'text/plain; charset=utf-8',
  '.zip': 'application/zip',
  '.exe': 'application/octet-stream',
}

const server = http.createServer(async (req, res) => {
  try {
    const reqPath = decodeURIComponent((req.url || '/').split('?')[0])
    const safeRel = path.normalize(reqPath).replace(/^(\.\.[/\\])+/, '')
    let filePath = path.join(distDir, safeRel === '/' || safeRel === '\\' ? 'index.html' : safeRel)
    try {
      const st = await fs.stat(filePath)
      if (st.isDirectory()) filePath = path.join(filePath, 'index.html')
    } catch {
      filePath = path.join(distDir, 'index.html')
    }
    const data = await fs.readFile(filePath)
    const ext = path.extname(filePath).toLowerCase()
    res.writeHead(200, {
      'Content-Type': MIME[ext] || 'application/octet-stream',
      'Cache-Control': ext === '.json' ? 'no-cache' : 'public, max-age=3600',
    })
    res.end(data)
  } catch (err) {
    res.writeHead(404, { 'Content-Type': 'text/plain; charset=utf-8' })
    res.end(`Not Found: ${err instanceof Error ? err.message : String(err)}`)
  }
})

server.listen(port, host, () => {
  console.log(`AgentDeck 3D Website preview ready at http://${host}:${port}/`)
  console.log(`Serving static bundle: ${distDir}`)
})
