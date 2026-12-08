// Serve the production bundle with the exact CSP read from the Go handler.
// API behavior belongs to isolated Playwright fixtures, never this server.
import { createServer } from 'node:http'
import { readFile, stat } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'
import { dirname, extname, resolve, sep } from 'node:path'
import { spawnSync } from 'node:child_process'

const cwd = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const root = resolve(cwd, '../../internal/server/transport/console/assets/dist')
if (process.argv.includes('--build')) {
  for (const file of ['node_modules/vite/bin/vite.js', 'scripts/keep.mjs']) {
    const result = spawnSync(process.execPath, [resolve(cwd, file), ...(file.includes('vite') ? ['build'] : [])], { cwd, stdio: 'inherit' })
    if (result.status !== 0) process.exit(result.status ?? 1)
  }
}
const source = await readFile(resolve(cwd, '../../internal/server/transport/console/spa.go'), 'utf8')
const policySource = source.match(/w\.Header\(\)\.Set\("Content-Security-Policy",([\s\S]*?)\)\s*\n/)
if (!policySource) throw new Error('Cannot read the production Content-Security-Policy')
const csp = [...policySource[1].matchAll(/"([^"]*)"/g)].map((match) => match[1]).join('')
const types = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript', '.mjs': 'text/javascript', '.css': 'text/css', '.webp': 'image/webp', '.png': 'image/png', '.svg': 'image/svg+xml', '.json': 'application/json', '.woff2': 'font/woff2' }

const server = createServer(async (request, response) => {
  response.setHeader('Content-Security-Policy', csp)
  response.setHeader('X-Content-Type-Options', 'nosniff')
  response.setHeader('Referrer-Policy', 'no-referrer')
  const path = new URL(request.url ?? '/', 'http://127.0.0.1').pathname
  if (!['GET', 'HEAD'].includes(request.method ?? '') || !path.startsWith('/console/')) {
    response.writeHead(404).end()
    return
  }
  try {
    const relative = decodeURIComponent(path.slice('/console/'.length))
    let file = resolve(root, relative || 'index.html')
    if (!file.startsWith(root + sep)) throw new Error('Invalid asset path')
    try {
      if ((await stat(file)).isDirectory()) file = resolve(root, 'index.html')
    } catch {
      if (extname(relative) || relative.startsWith('assets/')) {
        response.writeHead(404, { 'Content-Type': 'application/json' }).end('{"error":"not_found"}')
        return
      }
      file = resolve(root, 'index.html')
    }
    response.setHeader('Content-Type', types[extname(file)] ?? 'application/octet-stream')
    response.setHeader('Cache-Control', relative.startsWith('assets/') ? 'public, max-age=31536000, immutable' : 'no-cache')
    const body = await readFile(file)
    response.writeHead(200).end(request.method === 'HEAD' ? undefined : body)
  } catch {
    response.writeHead(404).end()
  }
}).listen(Number(process.env.QALUM_TEST_PORT ?? 4186), '127.0.0.1', () => {
  process.send?.('ready')
})

// IPC closes only this run's server, including on Windows where Playwright's
// shell-based webServer teardown otherwise needs taskkill on a process tree.
function shutdown() {
  server.closeAllConnections()
  server.close(() => process.exit(0))
}
process.on('message', (message) => { if (message === 'shutdown') shutdown() })
process.on('disconnect', shutdown)
