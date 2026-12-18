// @ts-check
import { test, expect } from '@playwright/test'
import { loginAsAdmin, getAdminToken, createContact, deleteContact } from './helpers.js'

const BASE_URL = process.env.E2E_BASE_URL || 'http://localhost:3000'

// The list, or the empty state of a tenant without contacts (#487).
const listOrEmpty = (page) =>
  page.locator('tbody tr').first().or(page.getByRole('heading', { name: 'Your recipients appear here' }))

test.describe('Contacts page', () => {
  test.beforeEach(async ({ page }) => {
    await loginAsAdmin(page)
    await page.goto('/contacts')
    // Wait for data to fully load (skeleton gone AND content stable)
    await page.waitForFunction(() => !document.querySelector('tbody .animate-pulse'), { timeout: 15000 })
  })

  test('shows contacts list or empty state', async ({ page }) => {
    await expect(listOrEmpty(page)).toBeVisible()
  })

  test('content persists after loading', async ({ page }) => {
    await expect(page.getByRole('button', { name: 'Add Contact', exact: true })).toBeVisible()
    await page.waitForTimeout(1000)
    await expect(page.getByRole('button', { name: 'Add Contact', exact: true })).toBeVisible()
    await expect(listOrEmpty(page)).toBeVisible()
  })

  test('can create contact via the side panel', async ({ page }) => {
    const email = `contact-${Date.now()}@example.org`
    const name = `Test Contact ${Date.now()}`

    await page.getByRole('button', { name: 'Add Contact', exact: true }).click()
    const panel = page.getByRole('dialog', { name: 'Add Contact' })
    await expect(panel).toBeVisible()

    await panel.getByLabel('Email').fill(email)
    await panel.getByLabel('Name').fill(name)
    await panel.getByRole('button', { name: 'Add Contact', exact: true }).click()

    await expect(page.getByText('Contact added')).toBeVisible()
    await expect(page.locator('tbody').getByText(email)).toBeVisible()

    // Cleanup
    const token = await getAdminToken(BASE_URL)
    const res = await fetch(`${BASE_URL}/t/default/marketing/admin/contacts`, {
      headers: { Authorization: `Bearer ${token}` },
    })
    const contacts = await res.json()
    const created = contacts.find((c) => c.email === email)
    if (created) await deleteContact(BASE_URL, token, created.id)
  })

  test('created contact appears in list', async ({ page }) => {
    const email = `listed-${Date.now()}@example.org`
    const token = await getAdminToken(BASE_URL)
    const contact = await createContact(BASE_URL, token, email, 'Listed Contact')

    await page.reload()
    await expect(page.locator('tbody tr td .animate-pulse').first()).toHaveCount(0, { timeout: 10000 })

    await expect(page.getByText(email)).toBeVisible()

    // Cleanup
    await deleteContact(BASE_URL, token, contact.id)
  })

  test('can delete contact with confirmation', async ({ page }) => {
    const email = `del-contact-${Date.now()}@example.org`
    const token = await getAdminToken(BASE_URL)
    await createContact(BASE_URL, token, email, 'Delete Me')

    await page.reload()
    await expect(page.locator('tbody tr td .animate-pulse').first()).toHaveCount(0, { timeout: 10000 })

    const row = page.locator('tr', { hasText: email })
    await row.getByRole('button', { name: /^Delete / }).click()

    const confirm = page.getByRole('alertdialog')
    await expect(confirm.getByRole('heading', { name: new RegExp(email) })).toBeVisible()
    await expect(confirm.getByText('This action cannot be undone.')).toBeVisible()
    await confirm.getByRole('button', { name: 'Delete' }).click()

    await expect(page.locator('tbody').getByText(email)).not.toBeVisible()
    await expect(page.getByText('Contact deleted')).toBeVisible()
  })

  test('cancel delete keeps contact', async ({ page }) => {
    const email = `keep-contact-${Date.now()}@example.org`
    const token = await getAdminToken(BASE_URL)
    const contact = await createContact(BASE_URL, token, email, 'Keep Me')

    await page.reload()
    await expect(page.locator('tbody tr td .animate-pulse').first()).toHaveCount(0, { timeout: 10000 })

    const row = page.locator('tr', { hasText: email })
    await row.getByRole('button', { name: /^Delete / }).click()

    await page.getByRole('alertdialog').getByRole('button', { name: 'Cancel' }).click()

    await expect(page.locator('tbody').getByText(email)).toBeVisible()

    // Cleanup
    await deleteContact(BASE_URL, token, contact.id)
  })

  test('duplicate email shows error', async ({ page }) => {
    const email = `dup-${Date.now()}@example.org`
    const token = await getAdminToken(BASE_URL)
    const contact = await createContact(BASE_URL, token, email, 'Original')

    await page.getByRole('button', { name: 'Add Contact', exact: true }).click()
    const panel = page.getByRole('dialog', { name: 'Add Contact' })
    await panel.getByLabel('Email').fill(email)
    await panel.getByRole('button', { name: 'Add Contact', exact: true }).click()

    // An error toast (duplicate rejected by the API); the panel stays open.
    await expect(page.getByRole('alert')).toBeVisible()
    await expect(panel).toBeVisible()

    await panel.getByRole('button', { name: 'Cancel' }).click()
    await expect(panel).toBeHidden()

    // Cleanup
    await deleteContact(BASE_URL, token, contact.id)
  })
})
