// @ts-check
import { test, expect } from '@playwright/test'
import { loginAsAdmin, getAdminToken, createSegment, deleteSegment } from './helpers.js'

const BASE_URL = process.env.E2E_BASE_URL || 'http://localhost:3000'

// The list, or the empty state of a tenant without segments (#488).
const listOrEmpty = (page) =>
  page.locator('tbody tr').first().or(page.getByRole('heading', { name: 'No segments yet' }))

test.describe('Segments page', () => {
  test.beforeEach(async ({ page }) => {
    await loginAsAdmin(page)
    await page.goto('/segments')
    await page.waitForFunction(() => !document.querySelector('tbody .animate-pulse'), { timeout: 15000 })
  })

  test('shows segments list or empty state', async ({ page }) => {
    await expect(listOrEmpty(page)).toBeVisible()
  })

  test('content persists after loading', async ({ page }) => {
    await expect(page.getByRole('button', { name: 'New Segment', exact: true })).toBeVisible()
    await page.waitForTimeout(1000)
    await expect(page.getByRole('button', { name: 'New Segment', exact: true })).toBeVisible()
    await expect(listOrEmpty(page)).toBeVisible()
  })

  test('can create segment via the side panel', async ({ page }) => {
    const name = `Segment ${Date.now()}`
    const description = 'Created by E2E test'

    await page.getByRole('button', { name: 'New Segment', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'New Segment' })).toBeVisible()

    await page.getByPlaceholder('Newsletter subscribers').fill(name)
    await page.getByPlaceholder('Optional description').fill(description)
    await page.getByRole('button', { name: 'Create Segment' }).click()

    await expect(page.getByText('Segment created')).toBeVisible()
    await expect(page.getByRole('dialog')).toBeHidden()
    await expect(page.locator('tbody').getByText(name)).toBeVisible()

    // Cleanup
    const token = await getAdminToken(BASE_URL)
    const res = await fetch(`${BASE_URL}/t/default/marketing/admin/segments`, {
      headers: { Authorization: `Bearer ${token}` },
    })
    const segments = await res.json()
    const created = segments.find((s) => s.name === name)
    if (created) await deleteSegment(BASE_URL, token, created.id)
  })

  test('created segment appears in list', async ({ page }) => {
    const name = `Listed Seg ${Date.now()}`
    const token = await getAdminToken(BASE_URL)
    const segment = await createSegment(BASE_URL, token, name, 'E2E test segment')

    await page.reload()
    await expect(page.locator('tbody tr td .animate-pulse').first()).toHaveCount(0, { timeout: 10000 })

    await expect(page.getByText(name)).toBeVisible()

    // Cleanup
    await deleteSegment(BASE_URL, token, segment.id)
  })

  test('can delete segment with confirmation', async ({ page }) => {
    const name = `Del Seg ${Date.now()}`
    const token = await getAdminToken(BASE_URL)
    await createSegment(BASE_URL, token, name, 'To be deleted')

    await page.reload()
    await expect(page.locator('tbody tr td .animate-pulse').first()).toHaveCount(0, { timeout: 10000 })

    const row = page.locator('tr', { hasText: name })
    await row.getByRole('button', { name: `Delete ${name}` }).click()

    const dialog = page.getByRole('alertdialog')
    await expect(dialog.getByRole('heading', { name: new RegExp(name) })).toBeVisible()
    await dialog.getByRole('button', { name: 'Delete' }).click()

    await expect(page.locator('tbody').getByText(name)).not.toBeVisible()
    await expect(page.getByText('Segment deleted')).toBeVisible()
  })

  test('duplicate name shows error', async ({ page }) => {
    const name = `Dup Seg ${Date.now()}`
    const token = await getAdminToken(BASE_URL)
    const segment = await createSegment(BASE_URL, token, name, 'Original')

    await page.getByRole('button', { name: 'New Segment', exact: true }).click()
    await page.getByPlaceholder('Newsletter subscribers').fill(name)
    await page.getByRole('button', { name: 'Create Segment' }).click()

    // An error toast (role="alert") reports the duplicate rejected by the API;
    // the panel stays open with the input.
    await expect(page.getByRole('alert').first()).toBeVisible()
    const panel = page.getByRole('dialog', { name: 'New Segment' })
    await expect(panel).toBeVisible()

    await panel.getByRole('button', { name: 'Cancel' }).click()

    // Cleanup
    await deleteSegment(BASE_URL, token, segment.id)
  })

  test('can edit a segment in the side panel', async ({ page }) => {
    const name = `Edit Seg ${Date.now()}`
    const token = await getAdminToken(BASE_URL)
    const segment = await createSegment(BASE_URL, token, name, 'Before')

    try {
      await page.reload()
      await expect(page.locator('tbody tr td .animate-pulse').first()).toHaveCount(0, { timeout: 10000 })

      const edit = page.locator('tr', { hasText: name }).getByRole('button', { name: `Edit ${name}` })
      await edit.click()
      const panel = page.getByRole('dialog', { name: 'Edit Segment' })
      await expect(panel.getByLabel('Name')).toHaveValue(name)
      await panel.getByLabel('Description').fill('After')
      await panel.getByRole('button', { name: 'Save Changes' }).click()

      await expect(panel).toBeHidden()
      await expect(page.getByText('Segment updated')).toBeVisible()
      await expect(page.locator('tr', { hasText: name })).toContainText('After')
      await expect(edit).toBeFocused()
    } finally {
      await deleteSegment(BASE_URL, token, segment.id).catch(() => {})
    }
  })

  test('@mobile edits and deletes a segment through the row menu', async ({ page }) => {
    const name = `Phone Seg ${Date.now()}`
    const token = await getAdminToken(BASE_URL)
    const segment = await createSegment(BASE_URL, token, name, 'On a phone')

    try {
      await page.reload()
      await expect(page.locator('tbody tr td .animate-pulse').first()).toHaveCount(0, { timeout: 10000 })

      const row = page.locator('tbody tr', { hasText: name })
      await expect(row.getByRole('button', { name: `Edit ${name}` })).toBeHidden()
      const more = row.getByRole('button', { name: `Actions for ${name}` })

      await more.click()
      await page.getByRole('menuitem', { name: 'Edit' }).click()
      const panel = page.getByRole('dialog', { name: 'Edit Segment' })
      await expect.poll(() => panel.boundingBox()).toMatchObject({ x: 0, y: 0, width: 390, height: 844 })
      await panel.getByLabel('Description').fill('Edited on a phone')
      await panel.getByRole('button', { name: 'Save Changes' }).click()
      await expect(panel).toBeHidden()
      await expect(row).toContainText('Edited on a phone')
      expect(await page.evaluate(() => document.scrollingElement.scrollWidth)).toBe(390)

      await more.click()
      await page.getByRole('menuitem', { name: 'Delete' }).click()
      await page.getByRole('alertdialog').getByRole('button', { name: 'Delete' }).click()
      await expect(page.locator('tbody').getByText(name)).toBeHidden()
    } finally {
      await deleteSegment(BASE_URL, token, segment.id).catch(() => {})
    }
  })
})
