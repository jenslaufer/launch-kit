// @ts-check
import { test, expect } from '@playwright/test'
import { loginAsAdmin, registerUser, getAdminToken, deleteUserApi } from './helpers.js'

const BASE_URL = process.env.E2E_BASE_URL || 'http://localhost:3000'

test.describe('Users page', () => {
  test.beforeEach(async ({ page }) => {
    await loginAsAdmin(page)
    await page.goto('/users')
    await page.waitForFunction(() => !document.querySelector('tbody .animate-pulse'), { timeout: 15000 })
  })

  test('lists users including admin', async ({ page }) => {
    await expect(page.locator('tbody').getByText('admin@launch-kit.local')).toBeVisible()
  })

  test('content persists after loading', async ({ page }) => {
    await expect(page.locator('tbody').getByText('admin@launch-kit.local')).toBeVisible()
    await page.waitForTimeout(1000)
    await expect(page.locator('tbody').getByText('admin@launch-kit.local')).toBeVisible()
    await expect(page.getByPlaceholder('Search users...')).toBeVisible()
  })

  test('search filters users', async ({ page }) => {
    // Register a distinct user for this test
    const email = `searchable-${Date.now()}@example.org`
    const { id } = await registerUser(BASE_URL, email, 'testpass123', 'Searchable User')

    await page.reload()
    await expect(page.locator('tbody tr td .animate-pulse').first()).toHaveCount(0, { timeout: 10000 })

    // Search matches the new user
    await page.getByPlaceholder('Search users...').fill('searchable')
    await expect(page.locator('tbody').getByText(email)).toBeVisible()
    await expect(page.locator('tbody').getByText('admin@launch-kit.local')).not.toBeVisible()

    // Clear search shows all users again
    await page.getByPlaceholder('Search users...').fill('')
    await expect(page.locator('tbody').getByText('admin@launch-kit.local')).toBeVisible()

    // Cleanup
    const token = await getAdminToken(BASE_URL)
    await deleteUserApi(BASE_URL, token, id)
  })

  test('can change user role via dropdown', async ({ page }) => {
    const email = `role-test-${Date.now()}@example.org`
    const { id } = await registerUser(BASE_URL, email, 'testpass123', 'Role Test User')

    await page.reload()
    await expect(page.locator('tbody tr td .animate-pulse').first()).toHaveCount(0, { timeout: 10000 })

    // Find the row for our test user and open the Role dropdown
    const row = page.locator('tr', { hasText: email })
    await row.getByRole('button', { name: `Change role of ${email}` }).click()

    // Click 'admin' in the dropdown
    await row.getByRole('menuitemradio', { name: 'admin' }).click()

    // Toast confirms the change
    await expect(page.getByText('Role updated to admin')).toBeVisible()

    // Cleanup
    const token = await getAdminToken(BASE_URL)
    await deleteUserApi(BASE_URL, token, id)
  })

  test('can delete user with confirmation', async ({ page }) => {
    const email = `delete-me-${Date.now()}@example.org`
    await registerUser(BASE_URL, email, 'testpass123', 'Delete Me')

    await page.reload()
    await expect(page.locator('tbody tr td .animate-pulse').first()).toHaveCount(0, { timeout: 10000 })

    // Click Delete on the specific user row
    const row = page.locator('tr', { hasText: email })
    await row.getByRole('button', { name: `Delete ${email}` }).click()

    // Confirm dialog appears
    const dialog = page.getByRole('alertdialog')
    await expect(dialog.getByRole('heading', { name: new RegExp(email) })).toBeVisible()
    await expect(dialog.getByText('This action cannot be undone.')).toBeVisible()

    // Confirm deletion
    await dialog.getByRole('button', { name: 'Delete' }).click()

    // User is gone from the table
    await expect(page.locator('tbody').getByText(email)).toBeHidden({ timeout: 10000 })
    await expect(page.getByText('User deleted')).toBeVisible()
  })

  test('cancel delete dialog does not delete', async ({ page }) => {
    const email = `keep-me-${Date.now()}@example.org`
    const { id } = await registerUser(BASE_URL, email, 'testpass123', 'Keep Me')

    await page.reload()
    await expect(page.locator('tbody tr td .animate-pulse').first()).toHaveCount(0, { timeout: 10000 })

    const row = page.locator('tr', { hasText: email })
    await row.getByRole('button', { name: `Delete ${email}` }).click()

    // Cancel the dialog
    await page.getByRole('alertdialog').getByRole('button', { name: 'Cancel' }).click()

    // User is still in the table
    await expect(page.locator('tbody').getByText(email)).toBeVisible()

    // Cleanup
    const token = await getAdminToken(BASE_URL)
    await deleteUserApi(BASE_URL, token, id)
  })

  test('shows empty state when search has no results', async ({ page }) => {
    await page.getByPlaceholder('Search users...').fill('zzz-no-match-zzz')
    await expect(page.getByText('No users found')).toBeVisible()
  })

  test('@mobile changes the role and deletes through the row menu', async ({ page }) => {
    const email = `phone-role-${Date.now()}@example.org`
    const { id } = await registerUser(BASE_URL, email, 'testpass123', 'Phone Role')
    await page.reload()
    await expect(page.locator('tbody tr td .animate-pulse').first()).toHaveCount(0, { timeout: 10000 })

    const row = page.locator('tbody tr', { hasText: email })
    // The inline Role button gives way to the row menu on a phone.
    await expect(row.getByRole('button', { name: `Change role of ${email}` })).toBeHidden()
    const more = row.getByRole('button', { name: `Actions for ${email}` })

    // Two taps for a role, as on desktop.
    await more.click()
    await page.getByRole('menuitem', { name: 'Change role to admin' }).click()
    await expect(page.getByText('Role updated to admin')).toBeVisible()
    await expect(row).toContainText('admin')
    expect(await page.evaluate(() => document.scrollingElement.scrollWidth)).toBe(390)

    await more.click()
    await page.getByRole('menuitem', { name: 'Delete' }).click()
    await page.getByRole('alertdialog').getByRole('button', { name: 'Delete' }).click()
    await expect(page.locator('tbody').getByText(email)).toBeHidden({ timeout: 10000 })

    const token = await getAdminToken(BASE_URL)
    await deleteUserApi(BASE_URL, token, id).catch(() => {})
  })
})
