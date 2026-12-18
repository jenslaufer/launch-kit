// @ts-check
import { test, expect } from '@playwright/test'
import { loginAsAdmin, getAdminToken, createContact, deleteContact } from './helpers.js'

test.describe('Contact editing', () => {
  let adminToken
  let testContact

  test.beforeEach(async ({ page, baseURL }) => {
    adminToken = await getAdminToken(baseURL)
    const email = `edit-contact-${Date.now()}@example.org`
    testContact = await createContact(baseURL, adminToken, email, 'Test Contact')
    await loginAsAdmin(page)
    await page.goto('/contacts')
    await page.waitForSelector('table tbody tr')
  })

  test.afterEach(async ({ baseURL }) => {
    if (testContact) {
      await deleteContact(baseURL, adminToken, testContact.id).catch(() => {})
    }
  })

  test('contact has edit button', async ({ page }) => {
    const row = page.locator('tr', { has: page.locator(`text=${testContact.email}`) })
    await expect(row.getByRole('button', { name: /^Edit / })).toBeVisible()
    await expect(row.getByRole('button', { name: /^Delete / })).toBeVisible()
  })

  test('edit contact opens the pre-filled side panel', async ({ page }) => {
    const row = page.locator('tr', { has: page.locator(`text=${testContact.email}`) })
    await row.getByRole('button', { name: /^Edit / }).click()

    const panel = page.getByRole('dialog', { name: 'Edit Contact' })
    await expect(panel).toBeVisible()

    await expect(panel.getByLabel('Email')).toHaveValue(testContact.email)
    await expect(panel.getByLabel('Name')).toHaveValue('Test Contact')
  })

  test('save contact edit updates list', async ({ page }) => {
    const row = page.locator('tr', { has: page.locator(`text=${testContact.email}`) })
    await row.getByRole('button', { name: /^Edit / }).click()

    const panel = page.getByRole('dialog', { name: 'Edit Contact' })
    await panel.getByLabel('Name').fill('Updated Contact')

    await panel.getByRole('button', { name: 'Save' }).click()

    // Panel closes
    await expect(panel).not.toBeVisible({ timeout: 5000 })

    // Toast shows success
    await expect(page.locator('text=Contact updated')).toBeVisible({ timeout: 5000 })

    // Contact name in list updated
    await expect(page.locator('td', { hasText: 'Updated Contact' })).toBeVisible()

    // Restore original name
    const updatedRow = page.locator('tr', { has: page.locator(`text=${testContact.email}`) })
    await updatedRow.getByRole('button', { name: /^Edit / }).click()
    await panel.getByLabel('Name').fill('Test Contact')
    await panel.getByRole('button', { name: 'Save' }).click()
    await expect(panel).not.toBeVisible({ timeout: 5000 })
  })
})
