// @ts-check
import { test, expect } from '@playwright/test'
import { getAdminToken, createUserViaInvite, deleteClientApi, deleteUserApi } from './helpers.js'

// Personal API keys (#50): a user creates a key on the hosted page, the app's
// backend checks it, the user revokes it.
const BASE_URL = process.env.E2E_BASE_URL || 'http://localhost:3000'
const AUTH = `${BASE_URL}/t/default/auth`
const APP = 'http://localhost:9999'

async function createKeyClient(token, body) {
  const res = await fetch(`${AUTH}/clients`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${token}` },
    body: JSON.stringify({ redirect_uris: [`${APP}/cb`], ...body }),
  })
  expect(res.status).toBe(201)
  return res.json()
}

async function introspect(client, key) {
  const res = await fetch(`${AUTH}/introspect`, {
    method: 'POST',
    body: new URLSearchParams({ token: key, client_id: client.client_id, client_secret: client.client_secret }),
  })
  expect(res.status).toBe(200)
  return res.json()
}

test('user creates an API key, the app accepts it, revoking ends it', async ({ context }) => {
  const stamp = Date.now()
  const token = await getAdminToken(BASE_URL)
  const client = await createKeyClient(token, { name: `Shop ${stamp}`, api_key_scopes: ['orders:read', 'orders:write'] })
  const other = await createKeyClient(token, { name: `Other ${stamp}` })
  const email = `keys-${stamp}@example.com`
  const user = await createUserViaInvite(BASE_URL, token, email, 'keyspass123', 'Key User')
  const pagePath = `/t/default/auth/api-keys?client_id=${client.client_id}`

  try {
    const page = await context.newPage()
    expect((await page.goto(pagePath))?.status()).toBe(401)

    // The app does not run, so the sign-in gets its own tab for the failing redirect.
    const login = await context.newPage()
    const q = new URLSearchParams({ client_id: client.client_id, redirect_uri: `${APP}/cb`, response_type: 'code', scope: 'openid', state: 's' })
    await login.goto(`/t/default/auth/authorize?${q}`)
    await login.getByLabel('E-Mail').fill(email)
    await login.getByLabel('Passwort', { exact: true }).fill('keyspass123')
    await Promise.all([
      login.waitForResponse((r) => r.url().includes('/auth/authorize') && r.request().method() === 'POST'),
      login.getByRole('button', { name: 'Anmelden' }).click(),
    ])

    await page.goto(pagePath)
    await page.getByLabel('Name').fill('Bestell-Agent')
    await page.getByLabel('orders:read').check()
    await expect(page.getByLabel('90 Tage')).toBeChecked()
    // A double click must not send the form twice: the second answer hides the
    // key. The first answer waits, so both clicks land on the form.
    let sent = 0
    await page.route('**/api-keys?*', async (route) => {
      if (route.request().method() !== 'POST') return route.continue()
      sent++
      const response = await route.fetch()
      await new Promise((resolve) => setTimeout(resolve, 500))
      await route.fulfill({ response }).catch(() => {}) // replaced by a second submit
    })
    const create = page.getByRole('button', { name: 'Schlüssel erstellen' })
    await create.scrollIntoViewIfNeeded()
    const box = await create.boundingBox()
    if (!box) throw new Error('no create button')
    for (const wait of [150, 0]) { // clicks at the same instant would be one submit
      await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2)
      await page.waitForTimeout(wait)
    }
    await expect(page.locator('#api-key')).toBeVisible()
    expect(sent).toBe(1)
    const key = (await page.locator('#api-key').textContent())?.trim() ?? ''
    await page.unroute('**/api-keys?*')
    expect(key).toMatch(/^lkp_[A-Za-z0-9_-]{43}$/)

    const info = await introspect(client, key)
    expect(info).toMatchObject({ active: true, sub: user.id, client_id: client.client_id, scope: 'orders:read' })
    expect(await introspect(other, key)).toEqual({ active: false })

    // The key opens no endpoint of Launch Kit itself.
    for (const path of ['/t/default/auth/userinfo', '/t/default/auth/admin/users', '/t/default/marketing/admin/contacts', '/platform/admin/tenants']) {
      const res = await fetch(BASE_URL + path, { headers: { Authorization: `Bearer ${key}` } })
      expect(res.status, path).toBe(401)
    }

    // A reload sends the form again: no second key, the first one stays hidden.
    await page.reload()
    await expect(page.getByRole('status')).toContainText('schon erstellt')
    const row = page.getByRole('list', { name: 'API-Schlüssel' }).getByRole('listitem')
    await expect(row).toHaveCount(1)
    await expect(row).toContainText(key.slice(0, 12))
    expect(await page.content()).not.toContain(key)

    await row.getByText('Widerrufen', { exact: true }).click()
    await row.getByRole('button', { name: 'Endgültig widerrufen' }).click()
    await expect(page.getByRole('status')).toHaveText('Der Schlüssel ist widerrufen.')
    await expect(row).toHaveCount(0)
    expect(await introspect(client, key)).toEqual({ active: false })

    // A client without scopes offers no page.
    expect((await page.goto(`/t/default/auth/api-keys?client_id=${other.client_id}`))?.status()).toBe(404)
  } finally {
    await deleteUserApi(BASE_URL, token, user.id)
    await deleteClientApi(BASE_URL, token, client.client_id)
    await deleteClientApi(BASE_URL, token, other.client_id)
  }
})
