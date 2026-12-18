// @ts-check
import { test, expect } from '@playwright/test'
import {
  getAdminToken,
  createClient,
  createUserViaInvite,
  deleteClientApi,
  deleteUserApi,
  updateClientApi,
} from './helpers.js'

// One sign-in covers every app of a tenant (#352): after the password form for
// app A, app B's authorize URL redirects straight back with a code.
const BASE_URL = process.env.E2E_BASE_URL || 'http://localhost:3000'
const APP = 'http://localhost:9999'

function authorizeURL(clientId, redirectUri, state) {
  const q = new URLSearchParams({
    client_id: clientId,
    redirect_uri: redirectUri,
    response_type: 'code',
    scope: 'openid',
    state,
  })
  return `/t/default/auth/authorize?${q}`
}

test('second app of the tenant signs in without a form', async ({ page }) => {
  const stamp = Date.now()
  const token = await getAdminToken(BASE_URL)
  const a = await createClient(BASE_URL, token, `SSO A ${stamp}`, [`${APP}/a`])
  const b = await createClient(BASE_URL, token, `SSO B ${stamp}`, [`${APP}/b`])
  const email = `sso-${stamp}@example.com`
  const user = await createUserViaInvite(BASE_URL, token, email, 'ssopass123', 'SSO User')

  // The apps do not run. Playwright cannot route redirect targets, so the
  // test reads the 302 from /authorize and lets the follow-up navigation fail.
  const authorizeRedirect = (method) =>
    page.waitForResponse((r) => r.url().includes('/auth/authorize') && r.request().method() === method)

  try {
    await page.goto(authorizeURL(a.client_id, `${APP}/a`, 'state-a'))
    await page.getByLabel('E-Mail').fill(email)
    await page.getByLabel('Passwort', { exact: true }).fill('ssopass123')
    const [signIn] = await Promise.all([
      authorizeRedirect('POST'),
      page.getByRole('button', { name: 'Anmelden' }).click(),
    ])
    expect(signIn.status()).toBe(302)
    expect(signIn.headers()['location']).toMatch(/^http:\/\/localhost:9999\/a\?.*code=/)

    const [silent] = await Promise.all([
      authorizeRedirect('GET'),
      page.goto(authorizeURL(b.client_id, `${APP}/b`, 'state-b')).catch(() => {}),
    ])
    expect(silent.status(), 'app B rendered the login form').toBe(302)
    const loc = new URL(silent.headers()['location'])
    expect(`${loc.origin}${loc.pathname}`).toBe(`${APP}/b`)
    expect(loc.searchParams.get('code')).toBeTruthy()
    expect(loc.searchParams.get('state')).toBe('state-b')
  } finally {
    await deleteClientApi(BASE_URL, token, a.client_id)
    await deleteClientApi(BASE_URL, token, b.client_id)
    await deleteUserApi(BASE_URL, token, user.id)
  }
})

// Token endpoint calls of the (absent) apps' backends.
async function tokenRequest(params) {
  return fetch(`${BASE_URL}/t/default/auth/token`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
    body: new URLSearchParams(params),
  })
}

async function exchangeCode(client, redirectUri, location) {
  const res = await tokenRequest({
    grant_type: 'authorization_code',
    code: new URL(location).searchParams.get('code'),
    redirect_uri: redirectUri,
    client_id: client.client_id,
    client_secret: client.client_secret,
  })
  expect(res.status, 'code exchange').toBe(200)
  return res.json()
}

// Sign-out from one app ends the tenant session (#353): app B's refresh token
// dies and its next authorize shows the form again.
test('logout from one app signs the user out of every app', async ({ page }) => {
  const stamp = Date.now()
  const token = await getAdminToken(BASE_URL)
  const a = await createClient(BASE_URL, token, `Logout A ${stamp}`, [`${APP}/a`])
  const b = await createClient(BASE_URL, token, `Logout B ${stamp}`, [`${APP}/b`])
  await updateClientApi(BASE_URL, token, a.client_id, { post_logout_redirect_uris: [`${APP}/a/bye`] })
  const email = `logout-${stamp}@example.com`
  const user = await createUserViaInvite(BASE_URL, token, email, 'logoutpass1', 'Logout User')

  const authResponse = (path, method) =>
    page.waitForResponse((r) => r.url().includes(path) && r.request().method() === method)

  try {
    await page.goto(authorizeURL(a.client_id, `${APP}/a`, 'state-a'))
    await page.getByLabel('E-Mail').fill(email)
    await page.getByLabel('Passwort', { exact: true }).fill('logoutpass1')
    const [signIn] = await Promise.all([
      authResponse('/auth/authorize', 'POST'),
      page.getByRole('button', { name: 'Anmelden' }).click(),
    ])
    expect(signIn.status()).toBe(302)
    const tokensA = await exchangeCode(a, `${APP}/a`, signIn.headers()['location'])

    const [silent] = await Promise.all([
      authResponse('/auth/authorize', 'GET'),
      page.goto(authorizeURL(b.client_id, `${APP}/b`, 'state-b')).catch(() => {}),
    ])
    expect(silent.status(), 'app B rendered the login form').toBe(302)
    const tokensB = await exchangeCode(b, `${APP}/b`, silent.headers()['location'])

    const logoutQuery = new URLSearchParams({
      id_token_hint: tokensA.id_token,
      post_logout_redirect_uri: `${APP}/a/bye`,
      state: 'bye-state',
    })
    const [logout] = await Promise.all([
      authResponse('/auth/logout', 'GET'),
      page.goto(`/t/default/auth/logout?${logoutQuery}`).catch(() => {}),
    ])
    expect(logout.status(), 'logout asked for confirmation').toBe(302)
    expect(logout.headers()['location']).toBe(`${APP}/a/bye?state=bye-state`)

    const refreshB = await tokenRequest({
      grant_type: 'refresh_token',
      refresh_token: tokensB.refresh_token,
      client_id: b.client_id,
      client_secret: b.client_secret,
    })
    expect(refreshB.status, "app B's refresh token survived the logout").toBe(400)

    // A fresh tab in the same browser context (same cookies): the failed
    // redirect to the stub app may still be settling on the old page and
    // would interrupt this navigation. Waiting for chrome-error did not help,
    // the old page was already there from app B's silent sign-in.
    const fresh = await page.context().newPage()
    const [form] = await Promise.all([
      fresh.waitForResponse((r) => r.url().includes('/auth/authorize') && r.request().method() === 'GET'),
      fresh.goto(authorizeURL(b.client_id, `${APP}/b`, 'state-b2')),
    ])
    expect(form.status(), 'app B signed in silently after logout').toBe(200)
    await expect(fresh.getByLabel('Passwort', { exact: true })).toBeVisible()
  } finally {
    await deleteClientApi(BASE_URL, token, a.client_id)
    await deleteClientApi(BASE_URL, token, b.client_id)
    await deleteUserApi(BASE_URL, token, user.id)
  }
})
