import { defineConfig } from 'vitest/config'
import path from 'node:path'

export default defineConfig({
  resolve: {
    alias: {
      '@': path.resolve(__dirname, './'),
    },
  },
  test: {
    environment: 'jsdom',
    globals: true,
    setupFiles: [],
    // Everything under the app, not just lib/ — a spec placed next to the
    // component it covers (e.g. app/(protected)/settings/page.spec.tsx) must
    // actually run. A narrow include glob silently skips such files.
    include: ['{app,components,lib,hooks}/**/*.spec.{ts,tsx}'],
  },
})
