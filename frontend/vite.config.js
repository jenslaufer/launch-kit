import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import tailwindcss from '@tailwindcss/vite'

export default defineConfig({
  plugins: [vue(), tailwindcss()],
  // vue-i18n feature flags: Composition API only, so the legacy API stays out
  // of the bundle; <i18n-t> and friends stay registered.
  define: {
    __VUE_I18N_LEGACY_API__: false,
    __VUE_I18N_FULL_INSTALL__: true,
    __INTLIFY_PROD_DEVTOOLS__: false,
  },
  test: {
    environment: 'happy-dom',
    globals: true,
    include: ['src/**/*.test.js'],
    exclude: ['e2e/**'],
    setupFiles: ['src/test/setup.js'],
    coverage: {
      provider: 'v8',
      include: ['src/**/*.{js,vue}'],
      // Entry points and generated glue carry no logic worth covering.
      exclude: ['src/main.js', 'src/**/*.test.js', 'src/**/__tests__/**'],
      reporter: ['text-summary', 'html'],
      // A regression gate, not an aspiration: these sit a few points under the
      // measured coverage (67.71 / 68.49 / 58.44 / 72 as of this commit), so
      // today's suite passes and a real drop fails.
      // Raise them when coverage climbs; never lower them to make a build green.
      thresholds: {
        statements: 64,
        branches: 65,
        functions: 54,
        lines: 68,
      },
    },
  },
  server: {
    port: 3000,
    proxy: {
      '/t/': {
        target: 'http://localhost:8080',
      },
      '/platform/': {
        target: 'http://localhost:8080',
      },
    },
  },
})
