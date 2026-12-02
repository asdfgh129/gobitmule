import { resolve } from 'node:path'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import { viteSingleFile } from 'vite-plugin-singlefile'

// The daemon embeds a single HTML file (internal/api/ui/index.html, go:embed).
// Inlining keeps the Go side unchanged: no asset routes, no SPA fallback, no
// cache-busting contract. Hash routing keeps deep links on the same document.
// Node resolves this workspace through a symlink: cwd may be C:\... while
// Vite's HTML id resolves to the real F:\... path. Rollup rejects an emitted
// fileName that differs in drive letter, so align root with the real path.
import { realpathSync } from 'node:fs'
const root = realpathSync(process.cwd())

export default defineConfig({
  root,
  base: './',
  plugins: [vue(), viteSingleFile()],
  resolve: {
    alias: { '@': resolve(root, 'src') },
  },
  build: {
    outDir: '../internal/api/ui',
    emptyOutDir: true,
    cssCodeSplit: false,
    assetsInlineLimit: 100_000_000,
    rollupOptions: { output: { inlineDynamicImports: true } },
  },
  server: {
    port: 5173,
    // The daemon has no CORS headers; proxy the API so dev mode is same-origin.
    // UD_API_TARGET=http://127.0.0.1:<daemon-port> npm run dev
    proxy: {
      '/api': { target: process.env.UD_API_TARGET || 'http://127.0.0.1:20260' },
    },
  },
})
