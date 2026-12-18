// @ts-check
import { test, expect } from '@playwright/test'
import { loginAsAdmin, getAdminToken, createContact, deleteContact } from './helpers.js'

// Contacts are created and edited in a side panel (#487): it slides in over
// the list, Esc, scrim and a route change close it without saving, and focus
// returns to the button that opened it. On a phone it fills the screen and the
// row actions sit in the row menu.

const MARKETING = (baseURL) => `${baseURL}/t/default/marketing`

async function findContact(baseURL, token, email) {
  const res = await fetch(`${MARKETING(baseURL)}/admin/contacts`, { headers: { Authorization: `Bearer ${token}` } })
  return (await res.json()).find((c) => c.email === email)
}

async function openContacts(page) {
  await page.goto('/contacts')
  await page.waitForFunction(() => !document.querySelector('tbody .animate-pulse'), { timeout: 15000 })
}

const rowOf = (page, email) => page.locator('tbody tr', { hasText: email })

test.describe('Contacts side panel', () => {
  let token
  let contact

  test.beforeEach(async ({ page, baseURL }) => {
    token = await getAdminToken(baseURL)
    contact = await createContact(baseURL, token, `panel-${Date.now()}@example.org`, 'Panel Contact')
    await loginAsAdmin(page)
    await openContacts(page)
  })

  test.afterEach(async ({ baseURL }) => {
    if (contact) await deleteContact(baseURL, token, contact.id).catch(() => {})
  })

  test('creates a contact while the list stays visible', async ({ page, baseURL }) => {
    const email = `panel-new-${Date.now()}@example.org`
    await page.getByRole('button', { name: 'Add Contact', exact: true }).click()

    const panel = page.getByRole('dialog', { name: 'Add Contact' })
    await expect(panel).toBeVisible()
    await expect(panel).toHaveAttribute('aria-modal', 'true')
    await expect(panel.getByLabel('Email')).toBeFocused()
    await expect(rowOf(page, contact.email)).toBeVisible()

    // Measured once the slide-in has ended: flush with the right edge, narrower than half the screen.
    const width = page.viewportSize()?.width ?? 0
    await expect.poll(async () => {
      const box = await panel.boundingBox()
      return box && Math.round(box.x + box.width)
    }).toBe(width)
    expect((await panel.boundingBox())?.width).toBeLessThan(width / 2)

    await panel.getByLabel('Email').fill(email)
    await panel.getByLabel('Name').fill('Panel New')
    await panel.getByRole('button', { name: 'Add Contact', exact: true }).click()

    await expect(panel).toBeHidden()
    await expect(rowOf(page, email)).toBeVisible()
    const created = await findContact(baseURL, token, email)
    expect(created?.name).toBe('Panel New')
    await deleteContact(baseURL, token, created.id)
  })

  test('edits a contact and returns focus to its edit button', async ({ page, baseURL }) => {
    const edit = rowOf(page, contact.email).getByRole('button', { name: `Edit ${contact.email}` })
    await edit.click()

    const panel = page.getByRole('dialog', { name: 'Edit Contact' })
    await expect(panel.getByLabel('Email')).toHaveValue(contact.email)
    await panel.getByLabel('Name').fill('Panel Edited')
    await panel.getByRole('button', { name: 'Save' }).click()

    await expect(panel).toBeHidden()
    await expect(rowOf(page, contact.email)).toContainText('Panel Edited')
    await expect(edit).toBeFocused()
    expect((await findContact(baseURL, token, contact.email))?.name).toBe('Panel Edited')
  })

  test('deletes a contact from its row', async ({ page, baseURL }) => {
    await rowOf(page, contact.email).getByRole('button', { name: `Delete ${contact.email}` }).click()
    await page.getByRole('alertdialog').getByRole('button', { name: 'Delete' }).click()

    await expect(rowOf(page, contact.email)).toHaveCount(0)
    expect(await findContact(baseURL, token, contact.email)).toBeUndefined()
  })

  test('Esc and the scrim close without saving; focus returns to the opener', async ({ page, baseURL }) => {
    const edit = rowOf(page, contact.email).getByRole('button', { name: `Edit ${contact.email}` })
    const panel = page.getByRole('dialog', { name: 'Edit Contact' })

    await edit.click()
    await panel.getByLabel('Name').fill('Not Saved')
    await page.keyboard.press('Escape')
    await expect(panel).toBeHidden()
    await expect(edit).toBeFocused()

    await edit.click()
    await expect(panel.getByLabel('Name')).toHaveValue('Panel Contact')
    await panel.getByLabel('Name').fill('Not Saved')
    // The scrim is the strip left of the panel.
    await page.mouse.click(10, 300)
    await expect(panel).toBeHidden()
    await expect(edit).toBeFocused()

    await expect(rowOf(page, contact.email)).toContainText('Panel Contact')
    expect((await findContact(baseURL, token, contact.email))?.name).toBe('Panel Contact')
  })

  test('"Add Contact" after a cancelled edit opens an empty form', async ({ page }) => {
    await rowOf(page, contact.email).getByRole('button', { name: `Edit ${contact.email}` }).click()
    await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click()

    const add = page.getByRole('button', { name: 'Add Contact', exact: true })
    await add.click()
    const panel = page.getByRole('dialog', { name: 'Add Contact' })
    await expect(panel.getByLabel('Email')).toHaveValue('')
    await expect(panel.getByLabel('Name')).toHaveValue('')

    await panel.getByRole('button', { name: 'Close' }).click()
    await expect(panel).toBeHidden()
    await expect(add).toBeFocused()
  })

  test('navigating back closes the panel without saving', async ({ page, baseURL }) => {
    // An in-app navigation first, so Back stays inside the single-page app.
    await page.goto('/dashboard')
    await page.getByRole('link', { name: 'Contacts', exact: true }).click()
    await page.waitForFunction(() => !document.querySelector('tbody .animate-pulse'), { timeout: 15000 })
    await rowOf(page, contact.email).getByRole('button', { name: `Edit ${contact.email}` }).click()
    const panel = page.getByRole('dialog', { name: 'Edit Contact' })
    await panel.getByLabel('Name').fill('Not Saved')

    await page.goBack()
    await expect(page).toHaveURL(/\/dashboard$/)
    await expect(panel).toHaveCount(0)
    expect((await findContact(baseURL, token, contact.email))?.name).toBe('Panel Contact')
  })

  test('@mobile fills the screen and reaches edit and delete through the row menu', async ({ page, baseURL }) => {
    const row = rowOf(page, contact.email)
    await expect(row.getByRole('button', { name: `Edit ${contact.email}` })).toBeHidden()

    // Edit through the row menu.
    const more = row.getByRole('button', { name: `Actions for ${contact.email}` })
    await more.click()
    await page.getByRole('menuitem', { name: 'Edit' }).click()

    const panel = page.getByRole('dialog', { name: 'Edit Contact' })
    await expect(panel).toBeVisible()
    await expect.poll(() => panel.boundingBox()).toMatchObject({ x: 0, y: 0, width: 390, height: 844 })
    expect(await page.evaluate(() => document.scrollingElement.scrollWidth)).toBe(390)

    await panel.getByLabel('Name').fill('Phone Edited')
    await panel.getByRole('button', { name: 'Save' }).click()
    await expect(panel).toBeHidden()
    await expect(row).toContainText('Phone Edited')
    await expect(more).toBeFocused()

    // Delete through the row menu.
    await more.click()
    await page.getByRole('menuitem', { name: 'Delete' }).click()
    await page.getByRole('alertdialog').getByRole('button', { name: 'Delete' }).click()
    await expect(rowOf(page, contact.email)).toHaveCount(0)
    expect(await findContact(baseURL, token, contact.email)).toBeUndefined()
  })

  test('@mobile creates a contact in the full-screen panel', async ({ page, baseURL }) => {
    const email = `panel-phone-${Date.now()}@example.org`
    await page.getByRole('button', { name: 'Add Contact', exact: true }).click()

    const panel = page.getByRole('dialog', { name: 'Add Contact' })
    await expect.poll(() => panel.boundingBox()).toMatchObject({ x: 0, y: 0, width: 390, height: 844 })
    await panel.getByLabel('Email').fill(email)
    await panel.getByRole('button', { name: 'Add Contact', exact: true }).click()

    await expect(panel).toBeHidden()
    await expect(rowOf(page, email)).toBeVisible()
    const created = await findContact(baseURL, token, email)
    await deleteContact(baseURL, token, created.id)
  })
})
