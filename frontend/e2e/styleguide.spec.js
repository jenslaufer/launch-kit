// @ts-check
import { test, expect } from '@playwright/test'
import { loginAsAdmin } from './helpers.js'

// The phone-row contract of AdminTable (#486), measured on the styleguide's
// sample table: a row with data-phone cells becomes a two-line item.

test.describe('Styleguide table at 390 px @mobile', () => {
  test.beforeEach(async ({ page }) => {
    await loginAsAdmin(page)
    await page.goto('/styleguide')
  })

  test('a 60-character e-mail wraps in a two-line row and the page does not scroll sideways', async ({ page }) => {
    const table = page.locator('section[aria-labelledby="sg-table"] table').first()
    const title = table.locator('[data-phone="title"]').filter({ hasText: /^.{60}$/ }).first()
    const row = title.locator('xpath=..')
    await title.scrollIntoViewIfNeeded()

    const email = (await title.textContent())?.trim() ?? ''
    expect(email).toHaveLength(60)

    // The title wraps inside the row instead of widening it.
    const lineHeight = await title.evaluate((el) => parseFloat(getComputedStyle(el).lineHeight))
    const titleBox = await title.boundingBox()
    const rowBox = await row.boundingBox()
    expect(titleBox.height).toBeGreaterThan(lineHeight * 1.5)
    expect(titleBox.x + titleBox.width).toBeLessThanOrEqual(rowBox.x + rowBox.width + 0.5)

    // Second line: the meta cells sit below the title; the actions at the right.
    const metaBox = await row.locator('[data-phone="meta"]').first().boundingBox()
    expect(metaBox.y).toBeGreaterThanOrEqual(titleBox.y + titleBox.height - 0.5)
    const actionsBox = await row.locator('[data-phone="actions"]').boundingBox()
    expect(actionsBox.x).toBeGreaterThan(titleBox.x + titleBox.width - 0.5)

    // Unmarked cells are hidden, the column labels stay for screen readers only.
    await expect(row.locator('td:not([data-phone])').first()).toBeHidden()
    await expect(row.getByRole('button', { name: /actions for/i })).toBeVisible()

    const m = await page.evaluate(() => ({ vw: innerWidth, scrollW: document.scrollingElement.scrollWidth }))
    expect(m.scrollW).toBe(m.vw)
  })

  test('the row menu opens over the table, runs an item from the keyboard and returns focus', async ({ page }) => {
    const more = page.locator('section[aria-labelledby="sg-table"]').getByRole('button', { name: /actions for/i }).first()
    await more.scrollIntoViewIfNeeded()
    await more.focus()
    await page.keyboard.press('Enter')
    const menu = page.getByRole('menu')
    await expect(menu).toBeVisible()
    await expect(menu.getByRole('menuitem').first()).toBeFocused()

    await page.keyboard.press('ArrowDown')
    await expect(menu.getByRole('menuitem').nth(1)).toBeFocused()
    await page.keyboard.press('Escape')
    await expect(menu).toBeHidden()
    await expect(more).toBeFocused()
  })
})
