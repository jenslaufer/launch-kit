// @ts-check
import { test, expect } from '@playwright/test'
import { loginAsAdmin, getAdminToken, importTenant, exportTenant, deleteTenant } from './helpers.js'

const BASE_URL = process.env.E2E_BASE_URL || 'http://localhost:3000'

test.describe('Tenants page', () => {
  test.beforeEach(async ({ page }) => {
    await loginAsAdmin(page)
    await page.goto('/tenants')
    await expect(page.locator('tbody tr td .animate-pulse').first()).toHaveCount(0, { timeout: 10000 })
  })

  test('shows tenants list with at least the default tenant', async ({ page }) => {
    await expect(page.locator('tbody').getByText('default').first()).toBeVisible()
  })

  test('content persists after loading', async ({ page }) => {
    await expect(page.locator('tbody').getByText('default').first()).toBeVisible()
    await page.waitForTimeout(1000)
    await expect(page.locator('tbody').getByText('default').first()).toBeVisible()
    await expect(page.getByRole('button', { name: 'Import Tenant' })).toBeVisible()
  })

  test('imported tenant appears in list', async ({ page }) => {
    const slug = `e2e-tenant-${Date.now()}`
    const token = await getAdminToken(BASE_URL)
    const config = { slug, name: `E2E Tenant ${Date.now()}`, smtp: {}, clients: [] }
    const result = await importTenant(BASE_URL, token, config)

    await page.reload()
    await expect(page.locator('tbody tr td .animate-pulse').first()).toHaveCount(0, { timeout: 10000 })

    await expect(page.getByText(slug)).toBeVisible()

    // Cleanup
    await deleteTenant(BASE_URL, token, result.tenant_id)
  })

  test('can export tenant and response has required fields', async ({ page }) => {
    const token = await getAdminToken(BASE_URL)

    // Find the default tenant id
    const res = await fetch(`${BASE_URL}/platform/admin/tenants`, {
      headers: { Authorization: `Bearer ${token}` },
    })
    const tenants = await res.json()
    const defaultTenant = tenants.find((t) => t.slug === 'default')
    expect(defaultTenant).toBeDefined()

    const exported = await exportTenant(BASE_URL, token, defaultTenant.id)

    expect(exported).toHaveProperty('slug')
    expect(exported).toHaveProperty('name')
    expect(exported.smtp_password).toBeUndefined()
  })

  test('exported tenant includes registration_enabled field', async ({ page }) => {
    const token = await getAdminToken(BASE_URL)
    const res = await fetch(`${BASE_URL}/platform/admin/tenants`, {
      headers: { Authorization: `Bearer ${token}` },
    })
    const tenants = await res.json()
    const defaultTenant = tenants.find((t) => t.slug === 'default')
    expect(defaultTenant).toBeDefined()
    expect(typeof defaultTenant.registration_enabled).toBe('boolean')

    const exported = await exportTenant(BASE_URL, token, defaultTenant.id)
    expect(exported).toHaveProperty('registration_enabled')
  })

  test('imported tenant with registration_enabled=true allows registration', async ({ page }) => {
    const ts = Date.now()
    const slug = `reg-tenant-${ts}`
    const token = await getAdminToken(BASE_URL)
    const config = { slug, name: `Reg Tenant ${ts}`, smtp: {}, clients: [], registration_enabled: true }
    const result = await importTenant(BASE_URL, token, config)

    // Registration should succeed for this tenant
    const email = `reg-user-${ts}@example.com`
    const registerRes = await fetch(`${BASE_URL}/t/${slug}/auth/register`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ email, password: 'testpass123', name: 'Reg User' }),
    })
    // The account waits for the mailed verify link.
    expect(registerRes.status).toBe(202)
    expect(await registerRes.json()).toEqual({ status: 'verification_sent' })

    // Cleanup
    await deleteTenant(BASE_URL, token, result.tenant_id)
  })

  test('imported tenant with registration_enabled=false blocks registration', async ({ page }) => {
    const ts = Date.now()
    const slug = `noreg-tenant-${ts}`
    const token = await getAdminToken(BASE_URL)
    const config = { slug, name: `No Reg Tenant ${ts}`, smtp: {}, clients: [], registration_enabled: false }
    const result = await importTenant(BASE_URL, token, config)

    const email = `noreg-user-${ts}@example.com`
    const registerRes = await fetch(`${BASE_URL}/t/${slug}/auth/register`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ email, password: 'testpass123', name: 'No Reg User' }),
    })
    expect(registerRes.status).toBe(403)
    const body = await registerRes.json()
    expect(body.error).toBe('registration_disabled')

    // Cleanup
    await deleteTenant(BASE_URL, token, result.tenant_id)
  })

  test('can delete tenant with confirmation', async ({ page }) => {
    const ts = Date.now()
    const slug = `del-tenant-${ts}`
    const name = `Del Tenant ${ts}`
    const token = await getAdminToken(BASE_URL)
    const config = { slug, name, smtp: {}, clients: [] }
    await importTenant(BASE_URL, token, config)

    await page.reload()
    await expect(page.locator('tbody tr td .animate-pulse').first()).toHaveCount(0, { timeout: 10000 })

    const row = page.locator('tr', { hasText: slug })
    await row.getByRole('button', { name: `Delete ${name}` }).click()

    await expect(page.getByRole('heading', { name: new RegExp(name) })).toBeVisible()
    await page.getByRole('button', { name: 'Delete' }).last().click()

    await expect(page.locator('tbody').getByText(slug)).not.toBeVisible()
    await expect(page.getByText('Tenant deleted')).toBeVisible()
  })

  test('exports a tenant as a JSON download named after its slug', async ({ page }) => {
    const row = page.locator('tbody tr', { hasText: 'default' }).first()
    const download = page.waitForEvent('download')
    await row.getByRole('button', { name: /^Export / }).click()
    expect((await download).suggestedFilename()).toBe('default.json')
  })

  test('imports a tenant from a file and shows its client secrets once', async ({ page }) => {
    const ts = Date.now()
    const slug = `ui-import-${ts}`
    const config = {
      slug,
      name: `UI Import ${ts}`,
      smtp: {},
      clients: [{ name: 'E2E App', redirect_uris: ['https://app.example.org/callback'] }],
    }

    await page.getByRole('button', { name: 'Import Tenant' }).click()
    const importDialog = page.getByRole('dialog', { name: 'Import Tenant' })
    await importDialog.getByLabel('Tenant file').setInputFiles({
      name: `${slug}.json`,
      mimeType: 'application/json',
      buffer: Buffer.from(JSON.stringify(config)),
    })
    await importDialog.getByRole('button', { name: 'Import', exact: true }).click()

    const secrets = page.getByRole('dialog', { name: 'Client Secrets' })
    await expect(secrets).toBeVisible()
    await expect(page.getByText(`Tenant "${slug}" imported`)).toBeVisible()
    await expect(secrets.getByText('E2E App')).toBeVisible()
    const secret = (await secrets.locator('code').nth(1).textContent()).trim()
    expect(secret.length).toBeGreaterThan(0)
    await expect(page.locator('tbody').getByText(slug)).toBeVisible()

    // Persistent: neither Esc nor a click on the scrim closes it, and it has no close button.
    await page.keyboard.press('Escape')
    await page.mouse.click(5, 5)
    await expect(secrets).toBeVisible()
    await expect(secrets.getByRole('button', { name: 'Close' })).toHaveCount(0)

    await secrets.getByRole('button', { name: 'Done' }).click()
    await expect(secrets).toBeHidden()
    expect(await page.content()).not.toContain(secret)

    // Cleanup
    const token = await getAdminToken(BASE_URL)
    const res = await fetch(`${BASE_URL}/platform/admin/tenants`, { headers: { Authorization: `Bearer ${token}` } })
    const created = (await res.json()).find((t) => t.slug === slug)
    await deleteTenant(BASE_URL, token, created.id)
  })

  test('@mobile reaches export and delete through the row menu', async ({ page }) => {
    const row = page.locator('tbody tr', { hasText: 'default' }).first()
    await expect(row.getByRole('button', { name: /^Delete / })).toBeHidden()
    await row.getByRole('button', { name: /^Actions for / }).click()
    await expect(page.getByRole('menuitem', { name: 'Export' })).toBeVisible()
    await expect(page.getByRole('menuitem', { name: 'Delete' })).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(page.getByRole('menuitem', { name: 'Export' })).toBeHidden()
    expect(await page.evaluate(() => document.scrollingElement.scrollWidth)).toBe(390)
  })
})
