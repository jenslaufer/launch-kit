// @ts-check
import { test, expect } from '@playwright/test'
import { loginAsAdmin, getAdminToken, pinLocale } from './helpers.js'

// One tiny valid PNG (1×1, transparent).
const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==',
  'base64',
)

function field(page, label) {
  return page.getByLabel(label, { exact: true })
}

test.describe('Branding page', () => {
  test.afterAll(async ({ baseURL }) => {
    // Reset so other specs see the default design.
    const token = await getAdminToken(baseURL)
    const headers = { Authorization: `Bearer ${token}` }
    await fetch(`${baseURL}/t/default/auth/admin/branding/logo`, { method: 'DELETE', headers })
    await fetch(`${baseURL}/t/default/auth/admin/branding`, {
      method: 'PUT',
      headers: { ...headers, 'Content-Type': 'application/json' },
      body: JSON.stringify({ app_name: '', theme: {}, imprint_url: '', privacy_url: '' }),
    })
  })

  test('edits, previews and saves the branding', async ({ page, baseURL }) => {
    await loginAsAdmin(page)
    await page.goto('/branding')
    await expect(page.getByRole('heading', { name: 'Preview' })).toBeVisible()

    await field(page, 'Primary').fill('#0f6b5c')
    await field(page, 'App name').fill('E2E Brand')
    const preview = page.locator('iframe[title="Preview of the sign-in page"]')
    await expect(preview).toHaveAttribute('srcdoc', /--color-primary:#0f6b5c/)
    await expect(preview).toHaveAttribute('srcdoc', /E2E Brand/)

    await page.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByText('Branding saved')).toBeVisible()

    const hosted = await page.context().newPage()
    await hosted.goto(`${baseURL}/t/default/auth/forgot-password`)
    await expect(hosted).toHaveTitle('Passwort vergessen – E2E Brand')
    await hosted.close()
  })

  test('fills roles from a pasted @theme without saving', async ({ page, baseURL }) => {
    await loginAsAdmin(page)
    await page.goto('/branding')
    await page.getByRole('button', { name: 'Paste @theme' }).click()
    const dialog = page.getByRole('dialog', { name: 'Paste @theme' })
    await dialog.getByLabel('@theme block').fill('@theme { --color-accent: #123456; --color-ai: #6b3fa0; }')
    await dialog.getByRole('button', { name: 'Apply' }).click()
    await expect(dialog.getByText('Ignored: --color-ai')).toBeVisible()
    await dialog.getByRole('button', { name: 'Done' }).click()
    await expect(dialog).toBeHidden()
    await expect(field(page, 'Primary')).toHaveValue('#123456')

    const token = await getAdminToken(baseURL)
    const stored = await (await fetch(`${baseURL}/t/default/auth/admin/branding`, { headers: { Authorization: `Bearer ${token}` } })).json()
    expect(stored.theme?.primary).not.toBe('#123456')
  })

  test('uploads and removes the logo', async ({ page }) => {
    await loginAsAdmin(page)
    await page.goto('/branding')
    await page.locator('input[type="file"]').setInputFiles({ name: 'logo.png', mimeType: 'image/png', buffer: PNG })
    await expect(page.getByRole('img', { name: 'Logo' })).toBeVisible()
    await page.getByRole('button', { name: 'Remove logo' }).click()
    await expect(page.getByText('No logo')).toBeVisible()
  })

  test('speaks German when the admin chose German', async ({ page }) => {
    // Log in in English (loginAsAdmin clicks "Sign in"); the pin applies from the next page load.
    await loginAsAdmin(page)
    await pinLocale(page, 'de')
    await page.goto('/branding')
    await expect(page.getByRole('heading', { name: 'Vorschau' })).toBeVisible()
    await expect(field(page, 'Primär')).toBeVisible()
    await expect(page.getByRole('button', { name: '@theme einfügen' })).toBeVisible()
  })

  test('follows the dark admin theme, while the preview keeps the hosted page', async ({ page }) => {
    await page.emulateMedia({ colorScheme: 'dark' })
    await loginAsAdmin(page)
    await page.goto('/branding')
    // No light scope any more: the page itself follows the theme.
    await expect(page.locator('[data-theme="light"]')).toHaveCount(0)
    const preview = page.locator('iframe[title="Preview of the sign-in page"]')
    await expect(preview).toHaveAttribute('srcdoc', /<html/i)
    await expect(preview).toHaveAttribute('sandbox', '')
  })
})
