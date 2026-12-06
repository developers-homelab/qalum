#!/usr/bin/env node
/**
 * Unified multi-locale local dev server for Qalum docs.
 *
 * Docusaurus's `docusaurus start` only serves one locale per process and writes
 * to a shared `.docusaurus/` directory, so running raw `docusaurus start` causes
 * 404s when clicking another language in the navbar.
 *
 * This script exposes all 3 locales (`zh-Hant`, `en`, `ja`) on one single URL:
 *   http://localhost:3000/qalum/
 *
 * - Only one `docusaurus start` child runs at a time (no `.docusaurus/` race).
 * - If `build/` exists for another locale, switching to it serves instantly.
 * - Otherwise, the active dev server seamlessly switches to the requested locale.
 * - Automatically opens your default browser once ready (pass `--no-open` to skip).
 */
import http from 'node:http';
import fs from 'node:fs';
import net from 'node:net';
import path from 'node:path';
import {spawn} from 'node:child_process';
import {fileURLToPath} from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const rootDir = path.resolve(__dirname, '..');
const buildDir = path.join(rootDir, 'build');
const staticDir = path.join(rootDir, 'static');

function parseArgs(argv) {
  let port = Number(process.env.PORT || 3000);
  let open = process.env.BROWSER !== 'none';
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--no-open') {
      open = false;
    } else if ((arg === '--port' || arg === '-p') && argv[i + 1]) {
      port = Number(argv[++i]);
    } else if (arg.startsWith('--port=')) {
      port = Number(arg.slice('--port='.length));
    }
  }
  return {port, open};
}

const {port: PUBLIC_PORT, open: SHOULD_OPEN} = parseArgs(process.argv.slice(2));
const UPSTREAM_PORT = PUBLIC_PORT + 101;
const BASE_URL = (process.env.DOCUSAURUS_BASE_URL || '/qalum/').replace(/\/?$/, '/');
const PUBLIC_URL = `http://localhost:${PUBLIC_PORT}${BASE_URL}`;

const MIME = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'application/javascript; charset=utf-8',
  '.mjs': 'application/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.json': 'application/json; charset=utf-8',
  '.map': 'application/json; charset=utf-8',
  '.txt': 'text/plain; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.webp': 'image/webp',
  '.png': 'image/png',
  '.jpg': 'image/jpeg',
  '.gif': 'image/gif',
  '.ico': 'image/x-icon',
  '.yaml': 'text/yaml; charset=utf-8',
  '.xml': 'application/xml; charset=utf-8',
  '.woff': 'font/woff',
  '.woff2': 'font/woff2',
  '.ttf': 'font/ttf',
};

let activeLocale = null;
let activeChild = null;
let switchingPromise = null;

function openBrowser(url) {
  try {
    if (process.platform === 'win32') {
      spawn('cmd', ['/c', 'start', '', url], {detached: true, stdio: 'ignore'}).unref();
    } else if (process.platform === 'darwin') {
      spawn('open', [url], {detached: true, stdio: 'ignore'}).unref();
    } else {
      spawn('xdg-open', [url], {detached: true, stdio: 'ignore'}).unref();
    }
  } catch {
    // Non-fatal: user can still open PUBLIC_URL manually.
  }
}

function resolveLocale(urlPath = '/') {
  if (urlPath === `${BASE_URL}en` || urlPath.startsWith(`${BASE_URL}en/`)) {
    return 'en';
  }
  if (urlPath === `${BASE_URL}ja` || urlPath.startsWith(`${BASE_URL}ja/`)) {
    return 'ja';
  }
  return 'zh-Hant';
}

function localeBasePath(locale) {
  return locale === 'zh-Hant' ? BASE_URL : `${BASE_URL}${locale}/`;
}

function trySourceStaticAsset(urlPath) {
  let rel = null;
  if (urlPath.startsWith(`${BASE_URL}en/`)) {
    rel = urlPath.slice(`${BASE_URL}en/`.length);
  } else if (urlPath.startsWith(`${BASE_URL}ja/`)) {
    rel = urlPath.slice(`${BASE_URL}ja/`.length);
  } else if (urlPath.startsWith(BASE_URL)) {
    rel = urlPath.slice(BASE_URL.length);
  }
  if (!rel) return null;
  rel = decodeURIComponent(rel.split('?')[0]);
  if (!rel || rel.endsWith('/')) return null;
  const full = path.resolve(staticDir, rel);
  if (!full.startsWith(staticDir)) return null;
  try {
    if (fs.statSync(full).isFile()) return full;
  } catch {
    return null;
  }
  return null;
}

function tryStaticFile(urlPath) {
  if (!urlPath.startsWith(BASE_URL)) return null;
  const rel = decodeURIComponent(urlPath.slice(BASE_URL.length).split('?')[0]);
  const full = path.resolve(buildDir, rel);
  if (!full.startsWith(buildDir)) return null;

  const candidates = [full, path.join(full, 'index.html'), `${full}.html`];
  for (const file of candidates) {
    try {
      const stat = fs.statSync(file);
      if (stat.isFile()) return file;
    } catch {
      // Try next candidate.
    }
  }
  return null;
}

function waitForUpstream(checkPath, timeoutMs = 90000) {
  const start = Date.now();
  return new Promise((resolve, reject) => {
    const probe = () => {
      const req = http.get({host: '127.0.0.1', port: UPSTREAM_PORT, path: checkPath, timeout: 2000}, (res) => {
        res.resume();
        resolve();
      });
      req.on('error', () => {
        if (Date.now() - start > timeoutMs) {
          reject(new Error(`Timed out waiting for Docusaurus on port ${UPSTREAM_PORT}`));
          return;
        }
        setTimeout(probe, 350);
      });
      req.on('timeout', () => req.destroy());
    };
    probe();
  });
}

async function stopActiveChild() {
  if (!activeChild) return;
  const child = activeChild;
  activeChild = null;
  activeLocale = null;
  await new Promise((resolve) => {
    const timer = setTimeout(resolve, 2500);
    child.once('exit', () => {
      clearTimeout(timer);
      resolve();
    });
    child.kill();
  });
}

async function ensureActiveLocale(locale) {
  if (activeLocale === locale && activeChild && !switchingPromise) {
    return;
  }
  if (switchingPromise) {
    await switchingPromise;
    if (activeLocale === locale && activeChild) return;
  }

  switchingPromise = (async () => {
    await stopActiveChild();
    const docusaurusBin = path.join(rootDir, 'node_modules', '@docusaurus', 'core', 'bin', 'docusaurus.mjs');
    console.log(`[qalum-docs] Starting dev server for locale "${locale}"...`);
    const child = spawn(
      process.execPath,
      [docusaurusBin, 'start', '--locale', locale, '--port', String(UPSTREAM_PORT), '--host', '127.0.0.1', '--no-open'],
      {cwd: rootDir, stdio: ['ignore', 'pipe', 'pipe'], env: {...process.env}},
    );
    child.stdout.on('data', (chunk) => {
      const s = chunk.toString();
      if (s.includes('Compiled successfully') || s.includes('ERROR')) {
        process.stdout.write(`[${locale}] ${s}`);
      }
    });
    child.stderr.on('data', (chunk) => process.stderr.write(`[${locale}] ${chunk.toString()}`));
    activeChild = child;
    activeLocale = locale;
    await waitForUpstream(localeBasePath(locale));
  })();

  try {
    await switchingPromise;
  } finally {
    switchingPromise = null;
  }
}

async function handleRequest(req, res) {
  const urlPath = req.url || '/';
  const baseNoSlash = BASE_URL.endsWith('/') && BASE_URL !== '/' ? BASE_URL.slice(0, -1) : null;
  if (urlPath === '/' && BASE_URL !== '/') {
    res.writeHead(302, {Location: BASE_URL});
    res.end();
    return;
  }
  if (
    (baseNoSlash && urlPath === baseNoSlash) ||
    urlPath === `${BASE_URL}en` ||
    urlPath === `${BASE_URL}ja`
  ) {
    res.writeHead(302, {Location: `${urlPath}/`});
    res.end();
    return;
  }

  // Always serve files from `static/` directly so shared assets like
  // `/qalum/js/daylight-init.js` or `/qalum/img/...` never trigger a locale swap.
  const sourceStatic = trySourceStaticAsset(urlPath);
  if (sourceStatic) {
    const ext = path.extname(sourceStatic).toLowerCase();
    res.writeHead(200, {'Content-Type': MIME[ext] || 'application/octet-stream'});
    fs.createReadStream(sourceStatic).pipe(res);
    return;
  }

  const locale = resolveLocale(urlPath);

  // If the requested locale is not the active HMR locale and has a built artifact,
  // serve it instantly without restarting the dev server.
  if (locale !== activeLocale) {
    const staticFile = tryStaticFile(urlPath);
    if (staticFile) {
      const ext = path.extname(staticFile).toLowerCase();
      res.writeHead(200, {'Content-Type': MIME[ext] || 'application/octet-stream'});
      fs.createReadStream(staticFile).pipe(res);
      return;
    }
  }

  try {
    await ensureActiveLocale(locale);
  } catch (err) {
    res.writeHead(502, {'Content-Type': 'text/plain; charset=utf-8'});
    res.end(`Failed to start locale "${locale}": ${err.message}`);
    return;
  }

  const publicHost = req.headers.host || `localhost:${PUBLIC_PORT}`;
  const proxyReq = http.request(
    {
      host: '127.0.0.1',
      port: UPSTREAM_PORT,
      path: urlPath,
      method: req.method,
      headers: {...req.headers, host: `127.0.0.1:${UPSTREAM_PORT}`},
    },
    (proxyRes) => {
      const headers = {...proxyRes.headers};
      if (typeof headers.location === 'string') {
        headers.location = headers.location.replace(`127.0.0.1:${UPSTREAM_PORT}`, publicHost);
      }
      res.writeHead(proxyRes.statusCode || 500, headers);
      proxyRes.pipe(res);
    },
  );
  res.on('close', () => {
    if (!res.writableEnded) proxyReq.destroy();
  });
  proxyReq.on('error', (err) => {
    if (!res.headersSent) res.writeHead(502, {'Content-Type': 'text/plain; charset=utf-8'});
    if (!res.writableEnded) res.end(`Proxy error: ${err.message}`);
  });
  req.pipe(proxyReq);
}

function handleUpgrade(req, socket, head) {
  if (!activeChild) {
    socket.destroy();
    return;
  }
  const upstream = net.connect(UPSTREAM_PORT, '127.0.0.1', () => {
    const lines = [`${req.method} ${req.url} HTTP/${req.httpVersion}`];
    for (let i = 0; i < req.rawHeaders.length; i += 2) {
      const k = req.rawHeaders[i];
      const v = k.toLowerCase() === 'host' ? `127.0.0.1:${UPSTREAM_PORT}` : req.rawHeaders[i + 1];
      lines.push(`${k}: ${v}`);
    }
    upstream.write(`${lines.join('\r\n')}\r\n\r\n`);
    if (head && head.length) upstream.write(head);
    upstream.pipe(socket);
    socket.pipe(upstream);
  });
  upstream.on('error', () => socket.destroy());
  socket.on('error', () => upstream.destroy());
}

const servers = [];

function createBoundServer(host, required) {
  return new Promise((resolve, reject) => {
    const srv = http.createServer(handleRequest);
    srv.on('upgrade', handleUpgrade);
    srv.on('error', (err) => {
      if (required) {
        reject(err);
      } else {
        resolve(null);
      }
    });
    srv.listen(PUBLIC_PORT, host, () => {
      servers.push(srv);
      resolve(srv);
    });
  });
}

async function shutdown() {
  await stopActiveChild();
  for (const srv of servers) {
    srv.close();
  }
  setTimeout(() => process.exit(0), 500).unref();
  process.exit(0);
}

process.on('SIGINT', shutdown);
process.on('SIGTERM', shutdown);

try {
  await createBoundServer('127.0.0.1', true);
  // Also bind IPv6 loopback (`::1`) when available so `http://localhost:...`
  // connects immediately on Windows/macOS without triggering firewall prompts.
  await createBoundServer('::1', false);

  await ensureActiveLocale('zh-Hant');

  console.log('');
  console.log(`  ➜  Local:   ${PUBLIC_URL}`);
  console.log('  ➜  Locales: 正體中文 / English / 日本語（直接從右上角選單切換）');
  console.log('  ➜  Press Ctrl+C to stop.');
  console.log('');

  if (SHOULD_OPEN) {
    openBrowser(PUBLIC_URL);
  }
} catch (err) {
  if (err && err.code === 'EADDRINUSE') {
    console.error(`[qalum-docs] Port ${PUBLIC_PORT} is already in use. Try: npm start -- --port ${PUBLIC_PORT + 1}`);
  } else {
    console.error(`[qalum-docs] Failed to start: ${err.message}`);
  }
  await stopActiveChild();
  process.exit(1);
}
