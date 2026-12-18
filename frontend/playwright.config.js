// @ts-check
import { defineConfig, devices } from '@playwright/test'

// NOTE: Docker Compose must be running before executing tests:
//   docker compose -f ../docker-compose.yml up --build -d
// The frontend will be available at http://localhost:3000 (override: E2E_BASE_URL).

export default defineConfig({
  testDir: './e2e',
  timeout: 30000,
  retries: 0,
  fullyParallel: false,
  workers: 1,
  reporter: 'list',

  use: {
    baseURL: process.env.E2E_BASE_URL || 'http://localhost:3000',
    headless: true,
    trace: 'on-first-retry',
    // Sets navigator.language, so detectLocale() picks English and today's
    // text selectors keep working. Specs that test the language switch call
    // pinLocale() from helpers.js.
    locale: 'en-US',
  },

  // Phone tests carry the tag @mobile in their title and run only in the
  // mobile project; every other spec runs only in chromium.
  projects: [
    {
      name: 'chromium',
      use: { ...devices['Desktop Chrome'] },
      grepInvert: /@mobile/,
    },
    {
      name: 'mobile',
      use: { ...devices['Desktop Chrome'], viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true },
      grep: /@mobile/,
    },
  ],
})
