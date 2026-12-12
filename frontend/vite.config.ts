import path from 'node:path'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vitest/config'
import { mockApi } from './mock/api.ts'

// The API lives at the root paths the brief fixes, so the dev server forwards them
// to the backend and the page stays same-origin (no CORS code anywhere).
const backend = process.env.BACKEND_URL ?? 'http://localhost:8080'
const apiPaths = ['/users', '/eval', '/stats', '/candles', '/openapi.json', '/healthz']

export default defineConfig(({ mode }) => {
  // `pnpm dev:mock` answers the API from memory instead, for working on the page without a backend.
  const mock = mode === 'mock'
  return {
    devtools: {
      apply: 'serve',
    },
    plugins: [react(), tailwindcss(), ...(mock ? [mockApi()] : [])],
    define: { __MOCK__: mock },
    resolve: {
      alias: { '@': path.resolve(import.meta.dirname, 'src') },
    },
    server: {
      proxy: mock ? undefined : Object.fromEntries(apiPaths.map((p) => [p, backend])),
    },
  }
})
