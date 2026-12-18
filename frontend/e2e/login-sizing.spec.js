// @ts-check
import { test, expect, devices } from '@playwright/test'
import { getAdminToken, createClient, deleteClientApi } from './helpers.js'

// Login pages scale with the device: they fill tall phones, never scroll on
// small ones, and stay readable without iOS focus zoom (inputs >= 16px).
const DEVICES = ['iPhone SE', 'iPhone 13', 'Pixel 7', 'Desktop Chrome']
const PAGES = {
  'admin login': '/login',
  'hosted login': '/t/default/auth/authorize', // query added in beforeAll
  'hosted forgot password': '/t/default/auth/forgot-password',
}

// The hosted login renders only for a valid authorize request (#352).
let client
test.beforeAll(async ({ baseURL }) => {
  const token = await getAdminToken(baseURL)
  client = await createClient(baseURL, token, 'Sizing', ['http://localhost:9999/cb'])
  const q = new URLSearchParams({ client_id: client.client_id, redirect_uri: 'http://localhost:9999/cb', response_type: 'code' })
  PAGES['hosted login'] += `?${q}`
})
test.afterAll(async ({ baseURL }) => {
  await deleteClientApi(baseURL, await getAdminToken(baseURL), client.client_id)
})

function measure() {
  const input = document.querySelector('input:not([type=hidden])')
  const card = (document.querySelector('main') || input.closest('form').parentElement).getBoundingClientRect()
  const button = document.querySelector('button[type=submit]').getBoundingClientRect()
  return {
    vw: innerWidth,
    vh: innerHeight,
    scrollW: document.documentElement.scrollWidth,
    scrollH: document.documentElement.scrollHeight,
    cardW: card.width,
    cardH: card.height,
    inputH: input.getBoundingClientRect().height,
    inputFont: parseFloat(getComputedStyle(input).fontSize),
    buttonH: button.height,
  }
}

for (const name of DEVICES) {
  // Device descriptors carry defaultBrowserType (webkit for iPhones); keep
  // the configured chromium and take only the viewport/touch emulation.
  const { defaultBrowserType, ...device } = devices[name]
  for (const label of Object.keys(PAGES)) {
    test(`${label} fits ${name}`, async ({ browser, baseURL }) => {
      const context = await browser.newContext({ ...device, baseURL })
      const page = await context.newPage()
      await page.goto(PAGES[label])
      await page.waitForSelector('button[type=submit]')
      const m = await page.evaluate(measure)

      expect(m.scrollW, 'no horizontal scroll').toBe(m.vw)
      expect(m.scrollH, 'no vertical scroll').toBeLessThanOrEqual(m.vh)
      expect(m.inputFont, 'input font avoids iOS focus zoom').toBeGreaterThanOrEqual(16)
      expect(m.inputH, 'input touch target').toBeGreaterThanOrEqual(48)
      expect(m.buttonH, 'button touch target').toBeGreaterThanOrEqual(48)
      if (device.isMobile && m.vh >= 650) {
        expect(m.cardH / m.vh, 'card fills a tall phone').toBeGreaterThanOrEqual(0.6)
      }
      if (!device.isMobile) {
        expect(m.cardW, 'card stays compact on desktop').toBeLessThanOrEqual(560)
      }
      await context.close()
    })
  }
}
