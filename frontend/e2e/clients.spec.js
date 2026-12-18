// @ts-check
import { test, expect } from '@playwright/test'
import { loginAsAdmin, getAdminToken, deleteClientApi, importTenant, deleteTenant } from './helpers.js'

const BASE_URL = process.env.E2E_BASE_URL || 'http://localhost:3000'

// The list, or the empty state of a tenant without clients (#488).
const listOrEmpty = (page) =>
  page.locator('tbody tr').first().or(page.getByRole('heading', { name: 'No clients registered yet' }))

test.describe('Clients page', () => {
  test.beforeEach(async ({ page }) => {
    await loginAsAdmin(page)
    await page.goto('/clients')
    await page.waitForFunction(() => !document.querySelector('tbody .animate-pulse'), { timeout: 15000 })
  })

  test('shows empty client list or lists existing clients', async ({ page }) => {
    await expect(listOrEmpty(page)).toBeVisible()
  })

  test('content persists after loading', async ({ page }) => {
    await expect(page.getByRole('button', { name: 'New Client', exact: true })).toBeVisible()
    await page.waitForTimeout(1000)
    await expect(page.getByRole('button', { name: 'New Client', exact: true })).toBeVisible()
    await expect(listOrEmpty(page)).toBeVisible()
  })

  test('can create new client via the side panel', async ({ page }) => {
    const clientName = `Test Client ${Date.now()}`
    let createdClientId

    await page.getByRole('button', { name: 'New Client', exact: true }).click()

    // The side panel is visible
    await expect(page.getByRole('heading', { name: 'New OAuth2 Client' })).toBeVisible()

    await page.getByPlaceholder('My App').fill(clientName)
    await page.getByPlaceholder(/https:\/\/app\.example\.com\/callback/).fill('http://localhost:9999/callback')

    await page.getByRole('button', { name: 'Create Client' }).click()

    // Secret banner appears
    const banner = page.getByTestId('secret-banner')
    await expect(banner).toBeVisible()
    await expect(banner).toContainText('Client secret — copy now, never shown again')

    // New client row appears in the table (the banner names the client too)
    await expect(page.getByRole('cell', { name: clientName, exact: true })).toBeVisible()

    // Capture client_id for cleanup (first code element in the new row)
    const row = page.locator('tr', { hasText: clientName })
    const clientIdText = await row.locator('code').innerText()
    // clientIdText may be truncated — we'll delete via admin API using a search
    // Fetch full list to find the id
    const token = await getAdminToken(BASE_URL)
    const res = await fetch(`${BASE_URL}/t/default/auth/admin/clients`, {
      headers: { Authorization: `Bearer ${token}` },
    })
    const clients = await res.json()
    const created = clients.find((c) => c.name === clientName)
    if (created) {
      await deleteClientApi(BASE_URL, token, created.client_id)
    }
  })

  test('shows client secret after creation (only once)', async ({ page }) => {
    const clientName = `Secret Test ${Date.now()}`

    await page.getByRole('button', { name: 'New Client', exact: true }).click()
    await page.getByPlaceholder('My App').fill(clientName)
    await page.getByPlaceholder(/https:\/\/app\.example\.com\/callback/).fill('http://localhost:9999/callback')
    await page.getByRole('button', { name: 'Create Client' }).click()

    // The panel closes; the banner with the secret sits above the table
    const banner = page.getByTestId('secret-banner')
    await expect(page.getByRole('dialog')).toBeHidden()
    await expect(banner).toBeVisible()
    await expect(banner.locator('code')).toBeVisible()
    const bannerBox = await banner.boundingBox()
    const tableBox = await page.locator('table').boundingBox()
    expect(bannerBox.y + bannerBox.height).toBeLessThanOrEqual(tableBox.y)

    // It stays until the admin dismisses it
    await page.waitForTimeout(1000)
    await expect(banner).toBeVisible()

    // Dismiss the banner
    await banner.getByTitle('Dismiss').click()
    await expect(banner).not.toBeVisible()

    // Reload — secret is gone (not stored server-side)
    await page.reload()
    await expect(page.getByTestId('secret-banner')).not.toBeVisible()

    // Cleanup
    const token = await getAdminToken(BASE_URL)
    const res = await fetch(`${BASE_URL}/t/default/auth/admin/clients`, {
      headers: { Authorization: `Bearer ${token}` },
    })
    const clients = await res.json()
    const created = clients.find((c) => c.name === clientName)
    if (created) {
      await deleteClientApi(BASE_URL, token, created.client_id)
    }
  })

  test('can copy client secret', async ({ page, context }) => {
    // Grant clipboard permissions
    await context.grantPermissions(['clipboard-read', 'clipboard-write'])

    const clientName = `Copy Secret ${Date.now()}`

    await page.getByRole('button', { name: 'New Client', exact: true }).click()
    await page.getByPlaceholder('My App').fill(clientName)
    await page.getByPlaceholder(/https:\/\/app\.example\.com\/callback/).fill('http://localhost:9999/callback')
    await page.getByRole('button', { name: 'Create Client' }).click()

    const banner = page.getByTestId('secret-banner')
    await expect(banner).toBeVisible()

    // Read the displayed secret text before copying
    const displayedSecret = await banner.locator('code').innerText()

    // Click the copy button
    await banner.getByTitle('Copy to clipboard').click()
    await expect(page.getByText('Secret copied to clipboard')).toBeVisible()

    // Verify clipboard content matches
    const clipboardText = await page.evaluate(() => navigator.clipboard.readText())
    expect(clipboardText).toBe(displayedSecret)

    // Cleanup
    const token = await getAdminToken(BASE_URL)
    const res = await fetch(`${BASE_URL}/t/default/auth/admin/clients`, {
      headers: { Authorization: `Bearer ${token}` },
    })
    const clients = await res.json()
    const created = clients.find((c) => c.name === clientName)
    if (created) {
      await deleteClientApi(BASE_URL, token, created.client_id)
    }
  })

  test('can delete client with confirmation', async ({ page }) => {
    // Create a client first via the UI so we can delete it
    const clientName = `Del Client ${Date.now()}`

    await page.getByRole('button', { name: 'New Client', exact: true }).click()
    await page.getByPlaceholder('My App').fill(clientName)
    await page.getByPlaceholder(/https:\/\/app\.example\.com\/callback/).fill('http://localhost:9999/callback')
    await page.getByRole('button', { name: 'Create Client' }).click()

    // Dismiss the secret banner so it doesn't interfere
    const banner = page.getByTestId('secret-banner')
    await expect(banner).toBeVisible()
    await banner.getByTitle('Dismiss').click()

    // Delete the client
    const row = page.locator('tr', { hasText: clientName })
    await row.getByRole('button', { name: `Delete ${clientName}` }).click()

    // Confirm dialog
    const dialog = page.getByRole('alertdialog')
    await expect(dialog.getByRole('heading', { name: new RegExp(clientName) })).toBeVisible()
    await dialog.getByRole('button', { name: 'Delete' }).click()

    // Client is removed from the table
    await expect(page.locator('tbody').getByText(clientName)).toBeHidden({ timeout: 10000 })
    await expect(page.getByText('Client deleted')).toBeVisible()
  })

  test('cancel on the side panel closes without creating', async ({ page }) => {
    const clientName = `Never Created ${Date.now()}`

    await page.getByRole('button', { name: 'New Client', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'New OAuth2 Client' })).toBeVisible()

    await page.getByPlaceholder('My App').fill(clientName)

    await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click()

    // The panel is closed
    await expect(page.getByRole('heading', { name: 'New OAuth2 Client' })).not.toBeVisible()

    // Client was not created
    await expect(page.getByText(clientName)).not.toBeVisible()
  })
})

// The capability toggle depends on real login data: the token's tid must match
// the selected tenant's id, which holds only for the platform tenant (#369).
test.describe('Can create tenants toggle', () => {
  const PLATFORM_SLUG = 'default'

  async function openCreateModalIn(page, slug) {
    await page.locator('aside select').selectOption(slug)
    await page.goto('/clients')
    await page.waitForFunction(() => !document.querySelector('tbody .animate-pulse'), { timeout: 15000 })
    await page.getByRole('button', { name: 'New Client', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'New OAuth2 Client' })).toBeVisible()
  }

  test('platform admin sees it in the platform tenant only', async ({ page }) => {
    const ts = Date.now()
    const slug = `cap-toggle-${ts}`
    const token = await getAdminToken(BASE_URL)
    const other = await importTenant(BASE_URL, token, { slug, name: `Cap Toggle ${ts}`, smtp: {}, clients: [] })

    try {
      await loginAsAdmin(page)

      await openCreateModalIn(page, PLATFORM_SLUG)
      await expect(page.getByRole('checkbox', { name: 'App can keep a secret' })).toBeChecked()
      const cap = page.getByRole('checkbox', { name: 'Can create tenants' })
      await expect(cap).toHaveCount(1)
      await expect(cap).not.toBeChecked()
      await expect(page.getByText('Tenant list failed to load')).toHaveCount(0)
      await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click()

      await openCreateModalIn(page, slug)
      await expect(page.getByRole('checkbox', { name: 'App can keep a secret' })).toBeChecked()
      await expect(page.getByRole('checkbox', { name: 'Can create tenants' })).toHaveCount(0)
    } finally {
      await deleteTenant(BASE_URL, token, other.tenant_id)
    }
  })
})
