import { readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs'
import { extname, join } from 'node:path'
import { fileURLToPath, URL } from 'node:url'
import { gzipSync } from 'node:zlib'

import vue from '@vitejs/plugin-vue'
import { defineConfig, type Plugin } from 'vite'

function gzipPrecompressPlugin(): Plugin {
  const compressible = new Set(['.js', '.mjs', '.css', '.html', '.svg', '.json'])
  let outDir = 'dist'
  return {
    name: 'cpa-helper-next-gzip-precompress',
    apply: 'build',
    configResolved(config) {
      outDir = config.build.outDir
    },
    closeBundle() {
      const rootDir = fileURLToPath(new URL(`./${outDir}`, import.meta.url))
      const walk = (dir: string) => {
        for (const entry of readdirSync(dir)) {
          const full = join(dir, entry)
          const st = statSync(full)
          if (st.isDirectory()) {
            walk(full)
            continue
          }
          if (st.size < 512 || !compressible.has(extname(entry).toLowerCase())) {
            continue
          }
          const raw = readFileSync(full)
          const compressed = gzipSync(raw, { level: 9 })
          if (compressed.length < raw.length) {
            writeFileSync(`${full}.gz`, compressed)
          }
        }
      }
      walk(rootDir)
    },
  }
}

function readAppVersion(): string {
  return readFileSync(fileURLToPath(new URL('../VERSION', import.meta.url)), 'utf8').trim()
}

const appVersion = readAppVersion()
const logoUrl = `/logo.svg?v=${encodeURIComponent(appVersion)}`
const apiProxyTarget =
  process.env.CPA_HELPER_NEXT_PROXY_TARGET?.trim() ||
  process.env.CPA_HELPER_PROXY_TARGET?.trim() ||
  'http://127.0.0.1:18317'

export default defineConfig({
  plugins: [
    vue(),
    {
      name: 'cpa-helper-next-html-assets',
      transformIndexHtml: {
        order: 'pre',
        handler(html) {
          return html.replaceAll('__CPA_HELPER_NEXT_LOGO_URL__', logoUrl)
        },
      },
    },
    gzipPrecompressPlugin(),
  ],
  define: {
    'import.meta.env.VITE_APP_VERSION': JSON.stringify(appVersion),
  },
  build: {
    chunkSizeWarningLimit: 700,
    rollupOptions: {
      output: {
        manualChunks: {
          echarts: ['echarts/core', 'echarts/charts', 'echarts/components', 'echarts/renderers'],
        },
      },
    },
  },
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
  server: {
    proxy: {
      '/api': {
        target: apiProxyTarget,
        changeOrigin: true,
      },
    },
  },
})
