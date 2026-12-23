// @ts-check
import { createHmac } from 'node:crypto'
import { test, expect } from '@playwright/test'
import { getAdminToken, createClient, createUserViaInvite, deleteClientApi, deleteUserApi, promoteToAdmin } from './helpers.js'

// Two-factor sign-in (#33, TWO_FACTOR_ENABLED=1 in .env.test): enroll with the
// shown secret, sign out, sign in with password and code. The test computes
// the codes itself (RFC 6238: SHA1, 6 digits, 30 s).
const BASE_URL = process.env.E2E_BASE_URL || 'http://localhost:3000'
const APP = 'http://localhost:9999'

function base32Decode(s) {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'
  let bits = ''
  for (const c of s) bits += alphabet.indexOf(c).toString(2).padStart(5, '0')
  const bytes = []
  for (let i = 0; i + 8 <= bits.length; i += 8) bytes.push(parseInt(bits.slice(i, i + 8), 2))
  return Buffer.from(bytes)
}

function totp(secret, step) {
  const counter = Buffer.alloc(8)
  counter.writeBigUInt64BE(BigInt(step))
  const mac = createHmac('sha1', base32Decode(secret)).update(counter).digest()
  const offset = mac[mac.length - 1] & 0x0f
  return String((mac.readUInt32BE(offset) & 0x7fffffff) % 1_000_000).padStart(6, '0')
}

const currentStep = () => Math.floor(Date.now() / 30_000)

function authorizeURL(clientId) {
  const q = new URLSearchParams({
    client_id: clientId,
    redirect_uri: `${APP}/cb`,
    response_type: 'code',
    scope: 'openid',
    state: 'state-2fa',
  })
  return `/t/default/auth/authorize?${q}`
}

// Turns TOTP on from the sign-out page of a signed-in browser. Returns the
// secret, the step of the spent code and the recovery codes.
async function enroll(page) {
  await page.goto('/t/default/auth/logout')
  await page.getByRole('link', { name: 'Zwei-Faktor-Anmeldung verwalten' }).click()
  await expect(page.locator('svg[role="img"]')).toBeVisible()
  const secret = (await page.locator('#two-factor-secret').textContent())?.trim() ?? ''
  expect(secret).toMatch(/^[A-Z2-7]{32}$/)

  const step = currentStep()
  await page.getByLabel('Code', { exact: true }).fill(totp(secret, step))
  await page.getByRole('button', { name: 'Einschalten' }).click()
  const codes = page.getByRole('list', { name: 'Wiederherstellungscodes' }).getByRole('listitem')
  await expect(codes).toHaveCount(10)
  return { secret, step, codes: await codes.allTextContents() }
}

test('user turns on TOTP, signs out and signs in with password and code', async ({ context }) => {
  const stamp = Date.now()
  const token = await getAdminToken(BASE_URL)
  const client = await createClient(BASE_URL, token, `2FA App ${stamp}`, [`${APP}/cb`])
  const email = `totp-${stamp}@example.com`
  const user = await createUserViaInvite(BASE_URL, token, email, 'totppass123', 'TOTP User')

  // The app does not run: read the 302 of POST /authorize, let the follow-up
  // navigation fail. That failing navigation would interrupt the next goto, so
  // every sign-in gets its own tab (same cookies).
  const authorizePost = (page) =>
    page.waitForResponse((r) => r.url().includes('/auth/authorize') && r.request().method() === 'POST')
  const passwordStep = async () => {
    const page = await context.newPage()
    await page.goto(authorizeURL(client.client_id))
    await page.getByLabel('E-Mail').fill(email)
    await page.getByLabel('Passwort', { exact: true }).fill('totppass123')
    const [res] = await Promise.all([authorizePost(page), page.getByRole('button', { name: 'Anmelden' }).click()])
    return { page, res }
  }

  try {
    // Sign in without TOTP: the SSO session opens the enrollment page.
    const first = await passwordStep()
    expect(first.res.status()).toBe(302)

    const page = await context.newPage()
    const { secret, step: enrollStep } = await enroll(page)

    // Sign out.
    await page.goto('/t/default/auth/logout')
    await page.getByRole('button', { name: 'Abmelden' }).click()
    await expect(page.getByRole('heading', { name: 'Abgemeldet' })).toBeVisible()

    // The password alone yields the code page, no code for the app.
    const pwd = await passwordStep()
    expect(pwd.res.status()).toBe(200)
    await expect(pwd.page.getByRole('heading', { name: 'Zwei-Faktor-Anmeldung' })).toBeVisible()

    // The enrollment code is spent: use a later step inside the ±1 window.
    const signInStep = Math.max(currentStep(), enrollStep + 1)
    await pwd.page.getByLabel('Code', { exact: true }).fill(totp(secret, signInStep))
    const [done] = await Promise.all([authorizePost(pwd.page), pwd.page.getByRole('button', { name: 'Bestätigen' }).click()])
    expect(done.status()).toBe(302)
    const loc = new URL(done.headers()['location'])
    expect(`${loc.origin}${loc.pathname}`).toBe(`${APP}/cb`)
    expect(loc.searchParams.get('code')).toBeTruthy()
    expect(loc.searchParams.get('state')).toBe('state-2fa')
  } finally {
    await deleteUserApi(BASE_URL, token, user.id)
    await deleteClientApi(BASE_URL, token, client.client_id)
  }
})

test('admin with TOTP signs in to the admin UI with password and code', async ({ page }) => {
  const stamp = Date.now()
  const token = await getAdminToken(BASE_URL)
  const client = await createClient(BASE_URL, token, `2FA Admin ${stamp}`, [`${APP}/cb`])
  const email = `totp-admin-${stamp}@example.com`
  const user = await createUserViaInvite(BASE_URL, token, email, 'totppass123', 'TOTP Admin')
  await promoteToAdmin(BASE_URL, token, user.id)

  const alert = page.getByRole('alert')
  const code = page.getByLabel('Code')
  const passwordStep = async () => {
    await page.goto('/login')
    await page.getByLabel('Email').fill(email)
    await page.getByLabel('Password').fill('totppass123')
    await page.getByRole('button', { name: 'Sign in', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'Two-factor authentication' })).toBeVisible()
    await expect(code).toBeFocused()
  }
  const submitCode = async (value) => {
    await code.fill(value)
    await page.getByRole('button', { name: 'Verify' }).click()
  }

  try {
    // The hosted login gives the session that enrollment needs. The app does
    // not run, so its own tab takes the failing redirect.
    const login = await page.context().newPage()
    await login.goto(authorizeURL(client.client_id))
    await login.getByLabel('E-Mail').fill(email)
    await login.getByLabel('Passwort', { exact: true }).fill('totppass123')
    await Promise.all([
      login.waitForResponse((r) => r.url().includes('/auth/authorize') && r.request().method() === 'POST'),
      login.getByRole('button', { name: 'Anmelden' }).click(),
    ])
    const { secret, step, codes } = await enroll(page)

    await passwordStep()
    await submitCode(totp(secret, step)) // spent by the enrollment
    await expect(alert).toHaveText('The code is wrong or already used.')
    await expect(code).toHaveValue('')
    await submitCode(totp(secret, Math.max(currentStep(), step + 1)))
    await expect(page).toHaveURL('/dashboard')

    // A recovery code works once.
    await page.evaluate(() => localStorage.clear())
    await passwordStep()
    await submitCode(codes[0])
    await expect(page).toHaveURL('/dashboard')
    await page.evaluate(() => localStorage.clear())
    await passwordStep()
    await submitCode(codes[0])
    await expect(alert).toHaveText('The code is wrong or already used.')

    await page.getByRole('button', { name: 'Back' }).click()
    await expect(page.getByLabel('Password')).toHaveValue('')
    await expect(page.getByLabel('Email')).toHaveValue(email)
  } finally {
    await deleteUserApi(BASE_URL, token, user.id)
    await deleteClientApi(BASE_URL, token, client.client_id)
  }
})
