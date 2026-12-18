// @ts-check
import { test, expect } from '@playwright/test'
import { loginAsAdmin } from './helpers.js'

// The admin shell: phone drawer, and the theme and language choice in
// Settings that must survive a reload.

test.describe('Phone drawer @mobile', () => {
  test.beforeEach(async ({ page }) => {
    await loginAsAdmin(page)
  })

  test('the menu button opens the drawer; Esc and the scrim close it and focus returns', async ({ page }) => {
    const menu = page.getByRole('button', { name: 'Open navigation' })
    const drawer = page.locator('#app-sidebar')
    await expect(menu).toHaveAttribute('aria-expanded', 'false')
    await expect(drawer).toBeHidden()

    await menu.click()
    await expect(menu).toHaveAttribute('aria-expanded', 'true')
    await expect(drawer).toBeVisible()
    await expect(drawer.getByRole('link', { name: 'Users' })).toBeInViewport()

    await page.keyboard.press('Escape')
    await expect(drawer).toBeHidden()
    await expect(menu).toHaveAttribute('aria-expanded', 'false')
    await expect(menu).toBeFocused()

    await menu.click()
    await expect(drawer).toBeVisible()
    // Tap the scrim to the right of the drawer.
    await page.getByTestId('drawer-scrim').click({ position: { x: 370, y: 420 } })
    await expect(drawer).toBeHidden()
    await expect(menu).toBeFocused()
  })

  test('a link in the drawer navigates and closes it', async ({ page }) => {
    await page.getByRole('button', { name: 'Open navigation' }).click()
    await page.locator('#app-sidebar').getByRole('link', { name: 'Users' }).click()
    await expect(page).toHaveURL('/users')
    await expect(page.locator('#app-sidebar')).toBeHidden()
  })

  test('the page does not scroll sideways with the drawer closed', async ({ page }) => {
    const m = await page.evaluate(() => ({ vw: innerWidth, scrollW: document.scrollingElement.scrollWidth }))
    expect(m.scrollW).toBe(m.vw)
  })
})

test.describe('Theme and language in Settings', () => {
  test.beforeEach(async ({ page }) => {
    await loginAsAdmin(page)
    await page.goto('/settings')
  })

  test('the theme choice applies at once and survives a reload', async ({ page }) => {
    const html = page.locator('html')
    await page.getByRole('radio', { name: 'Dark' }).check()
    await expect(html).toHaveAttribute('data-theme', 'dark')
    const dark = await page.evaluate(() => getComputedStyle(document.body).backgroundColor)
    expect(dark).toBe('rgb(13, 14, 16)')

    await page.reload()
    await expect(html).toHaveAttribute('data-theme', 'dark')
    await expect(page.getByRole('radio', { name: 'Dark' })).toBeChecked()

    await page.getByRole('radio', { name: 'Light' }).check()
    await page.reload()
    await expect(html).toHaveAttribute('data-theme', 'light')
  })

  test('the language choice applies at once and survives a reload', async ({ page }) => {
    await page.getByRole('radio', { name: 'Deutsch' }).check()
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Einstellungen')
    await expect(page.locator('aside').getByRole('button', { name: 'Abmelden' })).toBeVisible()

    await page.reload()
    await expect(page.locator('html')).toHaveAttribute('lang', 'de')
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Einstellungen')
    await expect(page.getByRole('radio', { name: 'Deutsch' })).toBeChecked()
  })

  test('Dunkel and English chosen in German survive a reload', async ({ page }) => {
    await page.getByRole('radio', { name: 'Deutsch' }).check()
    await page.getByRole('radio', { name: 'Dunkel' }).check()
    await page.getByRole('radio', { name: 'English' }).check()

    await page.reload()
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
    await expect(page.locator('html')).toHaveAttribute('lang', 'en')
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Settings')
  })
})

test.describe('Sidebar on a desktop', () => {
  test('marks the current page and links the build commit to the styleguide', async ({ page }) => {
    await loginAsAdmin(page)
    const sidebar = page.locator('aside')
    await expect(sidebar.getByRole('link', { name: 'Dashboard' })).toHaveAttribute('aria-current', 'page')
    await sidebar.getByTestId('build-commits').click()
    await expect(page).toHaveURL('/styleguide')
    await expect(page.getByRole('heading', { level: 1, name: 'Styleguide' })).toBeVisible()
  })
})
