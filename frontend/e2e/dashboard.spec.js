// @ts-check
import { test, expect } from '@playwright/test'
import { loginAsAdmin } from './helpers.js'

/** The number under a stat label in the dashboard's StatRow. */
function statValue(page, label) {
  return page.getByRole('main').locator('dl > div', { has: page.getByRole('term').filter({ hasText: new RegExp(`^${label}$`) }) }).getByRole('definition')
}

test.describe('Dashboard', () => {
  test.beforeEach(async ({ page }) => {
    await loginAsAdmin(page)
  })

  test('shows dashboard with stat cards', async ({ page }) => {
    await expect(page.getByRole('heading', { level: 1, name: 'Dashboard' })).toBeVisible()
    await expect(page.getByText('Total Users')).toBeVisible()
    await expect(page.getByText('Admins', { exact: true })).toBeVisible()
    await expect(page.getByText('OAuth2 Clients').first()).toBeVisible()
  })

  test('dashboard content persists after loading', async ({ page }) => {
    // Wait for loading to finish
    await expect(page.getByText('—')).toHaveCount(0, { timeout: 10000 })

    // Stat cards and quick links must remain visible (regression: flash-then-blank bug)
    await expect(page.getByText('Total Users')).toBeVisible()
    await expect(page.getByText('Campaigns', { exact: true }).first()).toBeVisible()
    await expect(page.getByRole('link', { name: 'Manage Users' })).toBeVisible()

    // Wait a moment to ensure content doesn't disappear
    await page.waitForTimeout(1000)
    await expect(page.getByText('Total Users')).toBeVisible()
    await expect(page.getByRole('link', { name: 'Manage Users' })).toBeVisible()
  })

  test('stat cards show correct counts', async ({ page }) => {
    // Wait for the loading placeholders to resolve (they show '—' while loading)
    await expect(page.getByText('—')).toHaveCount(0, { timeout: 10000 })

    // At minimum the seeded admin account is counted, as a user and as an admin
    await expect(statValue(page, 'Total Users')).toHaveText(/^[1-9][\d,]*$/)
    await expect(statValue(page, 'Admins')).toHaveText(/^[1-9][\d,]*$/)
    await expect(statValue(page, 'OAuth2 Clients')).toHaveText(/^\d[\d,]*$/)
    for (const label of ['Contacts', 'Segments', 'Campaigns']) {
      await expect(statValue(page, label)).toHaveText(/^\d[\d,]*$/)
    }
  })

  test('quick links navigate to contacts and campaigns', async ({ page }) => {
    const links = page.getByRole('main').getByRole('listitem').getByRole('link')
    await expect(links).toHaveCount(4)
    await links.filter({ hasText: 'Contacts' }).click()
    await expect(page).toHaveURL('/contacts')
    await page.goBack()
    await links.filter({ hasText: 'Campaigns' }).click()
    await expect(page).toHaveURL('/campaigns')
  })

  test('quick links navigate to users page', async ({ page }) => {
    await page.getByRole('link', { name: 'Manage Users' }).click()
    await expect(page).toHaveURL('/users')
    await expect(page.getByPlaceholder('Search users...')).toBeVisible()
  })

  test('quick links navigate to clients page', async ({ page }) => {
    await page.getByRole('link', { name: 'OAuth2 Clients' }).click()
    await expect(page).toHaveURL('/clients')
    await expect(page.getByRole('button', { name: 'New Client', exact: true })).toBeVisible()
  })

  test('sidebar navigation works', async ({ page }) => {
    const sidebar = page.locator('aside')

    // Navigate to Users via sidebar
    await sidebar.getByRole('link', { name: 'Users' }).click()
    await expect(page).toHaveURL('/users')

    // Navigate to Clients via sidebar
    await sidebar.getByRole('link', { name: 'Clients' }).click()
    await expect(page).toHaveURL('/clients')

    // Navigate back to Dashboard via sidebar
    await sidebar.getByRole('link', { name: 'Dashboard' }).click()
    await expect(page).toHaveURL('/dashboard')
  })

  test('sidebar shows the frontend and backend build commit', async ({ page }) => {
    // The test stack builds without COMMIT, so both sides report dev; waiting
    // for "Backend dev" proves the health response arrived through nginx.
    const commits = page.getByTestId('build-commits').first()
    await expect(commits).toHaveText('Frontend dev · Backend dev')
  })
})

test.describe('Dashboard on a phone @mobile', () => {
  test.beforeEach(async ({ page }) => {
    await loginAsAdmin(page)
    await expect(page.getByText('—')).toHaveCount(0, { timeout: 10000 })
  })

  test('the six numbers wrap into two columns and the page does not scroll sideways', async ({ page }) => {
    const cells = page.locator('main dl > div')
    await expect(cells).toHaveCount(6)
    const boxes = await cells.evaluateAll((els) =>
      els.map((el) => {
        const r = el.getBoundingClientRect()
        return { left: Math.round(r.left), top: Math.round(r.top) }
      }),
    )
    expect(new Set(boxes.map((b) => b.left)).size).toBe(2)
    expect(new Set(boxes.map((b) => b.top)).size).toBe(3)

    // Neither the document nor the scrolling main area is wider than the screen.
    const m = await page.evaluate(() => {
      const main = document.querySelector('main')
      return {
        vw: innerWidth,
        scrollW: document.scrollingElement.scrollWidth,
        mainOverflow: main.scrollWidth - main.clientWidth,
      }
    })
    expect(m.scrollW).toBe(m.vw)
    expect(m.mainOverflow).toBe(0)
  })
})
