import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// The build writes straight into the Go package that embeds it, so there is no
// copy step between `npm run build` and `go build` that could be forgotten.
//
// Two settings are requirements rather than preferences (CN-074): the CSP
// allows no inline script, so the module-preload polyfill (which Vite would
// inline) is off, and no asset is inlined as a data: URI in a <script>.
export default defineConfig({
  base: '/console/',
  plugins: [vue()],
  resolve: {
    alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) },
  },
  build: {
    outDir: '../../internal/server/transport/console/assets/dist',
    emptyOutDir: true,
    modulePreload: { polyfill: false },
    // Small assets would otherwise become data: URIs in the CSS, which the
    // policy allows for img-src but not everywhere; keeping them as files
    // keeps the policy simple enough to read.
    assetsInlineLimit: 0,
    sourcemap: false,
  },
  server: {
    // `npm run dev` talks to a server started separately. Same-origin in
    // production (CN-077), proxied here so the code never needs a base URL.
    proxy: {
      '/v1/console': {
        target: 'http://127.0.0.1:18080',
        changeOrigin: false,
      },
    },
  },
})
