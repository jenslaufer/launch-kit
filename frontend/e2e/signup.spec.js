// @ts-check
import { test, expect } from '@playwright/test'
import {
  getAdminToken,
  getCapturedSends,
  getUserToken,
  createClient,
  deleteClientApi,
  deleteUserApi,
} from './helpers.js'

// Hosted sign-up: login page → "Konto erstellen" → mail link → password →
// back at the app with a code. The default tenant has registration enabled.
const BASE_URL = process.env.E2E_BASE_URL || 'http://localhost:3000'
const APP = 'http://localhost:9999/cb'

test('signs up from the hosted login and lands at the app with a code', async ({ page }) => {
  const stamp = Date.now()
  const token = await getAdminToken(BASE_URL)
  const client = await createClient(BASE_URL, token, `Signup ${stamp}`, [APP])
  const email = `signup-${stamp}@example.com`
  const q = new URLSearchParams({
    client_id: client.client_id,
    redirect_uri: APP,
    response_type: 'code',
    scope: 'openid email',
    state: 'st-signup',
  })

  try {
    await page.goto(`/t/default/auth/authorize?${q}`)
    await page.getByRole('link', { name: 'Konto erstellen' }).click()
    await expect(page.getByRole('heading', { level: 1, name: 'Konto erstellen' })).toBeVisible()
    await page.getByLabel('Name').fill('Signup User')
    await page.getByLabel('E-Mail').fill(email)
    await page.getByRole('button', { name: 'Weiter' }).click()
    await expect(page.getByRole('heading', { name: 'Postfach prüfen' })).toBeVisible()

    let mail
    await expect
      .poll(async () => {
        mail = (await getCapturedSends(BASE_URL, token)).find((m) => m.to === email)
        return Boolean(mail)
      })
      .toBe(true)
    const link = mail.body.match(/href="([^"]+)"/)[1].replaceAll('&amp;', '&')
    expect(link).toContain('/verify-email/')

    await page.goto(link)
    await expect(page.getByRole('heading', { name: 'Passwort festlegen' })).toBeVisible()
    await page.getByLabel('Passwort', { exact: true }).fill('signup123')
    await page.getByLabel('Passwort bestätigen').fill('signup123')
    // The app does not run: read the 302 and let the navigation fail.
    const [created] = await Promise.all([
      page.waitForResponse((r) => r.url().includes('/verify-email/') && r.request().method() === 'POST'),
      page.getByRole('button', { name: 'Konto erstellen' }).click(),
    ])
    expect(created.status()).toBe(302)
    const loc = new URL(created.headers()['location'])
    expect(`${loc.origin}${loc.pathname}`).toBe(APP)
    expect(loc.searchParams.get('code')).toBeTruthy()
    expect(loc.searchParams.get('state')).toBe('st-signup')

    expect(await getUserToken(BASE_URL, email, 'signup123')).toBeTruthy()
  } finally {
    await deleteClientApi(BASE_URL, token, client.client_id)
    const res = await fetch(`${BASE_URL}/t/default/auth/admin/users`, {
      headers: { Authorization: `Bearer ${token}` },
    })
    const user = (await res.json()).find((u) => u.email === email)
    if (user) await deleteUserApi(BASE_URL, token, user.id)
  }
})
