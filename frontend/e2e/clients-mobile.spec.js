// @ts-check
import { test, expect } from '@playwright/test'
import { loginAsAdmin, getAdminToken, createClient, updateClientApi, deleteClientApi } from './helpers.js'

// The Clients table on a 390px phone (#392, #488): each client is a two-line
// row (name; client ID and type), the page never scrolls sideways, and edit,
// rotate and delete sit in the row menu. The @mobile tests run in the `mobile`
// project. The URIs column shows on wider screens only (the edit panel shows
// them on a phone); its wrapping test runs in `chromium`.

const LONG_URI = `http://localhost:9999/${'post-logout/landing/'.repeat(5)}done`

test.describe('Clients on a phone', () => {
  let token
  let client

  test.beforeEach(async ({ page, baseURL }) => {
    token = await getAdminToken(baseURL)
    client = await createClient(baseURL, token, `Mobile ${Date.now()}`, ['http://localhost:9999/cb'])
    await updateClientApi(baseURL, token, client.client_id, { post_logout_redirect_uris: [LONG_URI] })
    await loginAsAdmin(page)
    await page.goto('/clients')
    await page.waitForFunction(() => !document.querySelector('tbody .animate-pulse'), { timeout: 15000 })
  })

  test.afterEach(async ({ baseURL }) => {
    if (client) await deleteClientApi(baseURL, token, client.client_id).catch(() => {})
  })

  const rowOf = (page) => page.locator('tbody tr', { hasText: client.name })
  const scrollWidth = (page) => page.evaluate(() => document.scrollingElement.scrollWidth)

  test('@mobile the page does not scroll sideways', async ({ page }) => {
    const m = await page.evaluate(() => ({ vw: innerWidth, scrollW: document.scrollingElement.scrollWidth }))
    expect(m.scrollW).toBe(m.vw)
  })

  test('@mobile the row menu reaches rotate, edit and delete', async ({ page }) => {
    const row = rowOf(page)
    // The inline icon buttons give way to the row menu.
    await expect(row.getByRole('button', { name: `Edit ${client.name}` })).toBeHidden()
    const more = row.getByRole('button', { name: `Actions for ${client.name}` })
    await expect(more).toBeInViewport({ ratio: 1 })

    await more.click()
    for (const name of ['Edit', 'Rotate secret', 'Delete']) {
      await expect(page.getByRole('menuitem', { name })).toBeInViewport({ ratio: 1 })
    }

    // Rotate: the new secret shows in the banner above the table.
    await page.getByRole('menuitem', { name: 'Rotate secret' }).click()
    await page.getByRole('alertdialog').getByRole('button', { name: 'Rotate secret' }).click()
    const banner = page.getByTestId('secret-banner')
    await expect(banner).toContainText(`Client: ${client.name}`)
    expect(await scrollWidth(page)).toBe(390)

    // Delete: the banner goes with its client (#510).
    await more.click()
    await page.getByRole('menuitem', { name: 'Delete' }).click()
    await page.getByRole('alertdialog').getByRole('button', { name: 'Delete' }).click()
    await expect(rowOf(page)).toHaveCount(0)
    await expect(banner).toBeHidden()
  })

  test('@mobile edit through the row menu opens the full-screen panel without sideways scroll', async ({ page }) => {
    const more = rowOf(page).getByRole('button', { name: `Actions for ${client.name}` })
    await more.click()
    await page.getByRole('menuitem', { name: 'Edit' }).click()

    const panel = page.getByRole('dialog', { name: 'Edit Client' })
    await expect.poll(() => panel.boundingBox()).toMatchObject({ x: 0, y: 0, width: 390, height: 844 })
    await expect(panel.getByLabel('Application Name')).toHaveValue(client.name)
    expect(await scrollWidth(page)).toBe(390)

    await panel.getByRole('button', { name: 'Cancel' }).click()
    await expect(panel).toBeHidden()
    await expect(more).toBeFocused()
  })

  test('@mobile shows the client ID and type in the row', async ({ page }) => {
    const row = rowOf(page)
    await expect(row.locator('code')).toBeVisible()
    await expect(row.getByText('Confidential')).toBeVisible()
    await expect(row.getByTestId('post-logout-uris')).toBeHidden()
  })

  test('the Post-logout label stays on one line while the URI wraps', async ({ page }) => {
    const cell = rowOf(page).getByTestId('post-logout-uris')
    await expect(cell).toBeVisible()
    const lineHeight = await cell.evaluate((el) => parseFloat(getComputedStyle(el).lineHeight))
    const label = await cell.getByText('Post-logout:').boundingBox()
    const uri = await cell.getByTestId('post-logout-uri').boundingBox()
    expect(label.height).toBeLessThan(lineHeight * 1.5)
    expect(uri.height).toBeGreaterThan(lineHeight * 1.5)
  })
})
