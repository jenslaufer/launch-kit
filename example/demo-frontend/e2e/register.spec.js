// @ts-check
import { test, expect } from '@playwright/test'
import { uniqueEmail, DEMO_EMAIL } from './helpers.js'

// ─── UX GAPS OBSERVED ────────────────────────────────────────────────────────
// GAP-14: If both /register and the landing-page early-access flow exist,
//         there are two separate account-creation paths. The UX should make
//         clear which one is for whom (e.g., self-service vs. invite-only).
// /register only mails a verify link; the account and its password are set
// behind that link, and the answer never tells whether the email is known.
// ─────────────────────────────────────────────────────────────────────────────

test.describe('Register page (if available)', () => {
  test('register page exists at /register', async ({ page }) => {
    const response = await page.goto('/register')

    // If the server returns 404 or redirects away, registration is not available.
    // We skip remaining tests in that case.
    const url = page.url()
    const notFound = !url.includes('/register')
    if (notFound) {
      test.skip(true, '/register does not exist or redirects — registration may be disabled')
      return
    }

    await expect(page).toHaveURL('/register')
  })

  test('shows registration form with name and email fields', async ({ page }) => {
    await page.goto('/register')
    if (!page.url().includes('/register')) {
      test.skip(true, '/register not available')
      return
    }

    await expect(page.getByPlaceholder(/name/i)).toBeVisible()
    await expect(page.getByPlaceholder(/email/i)).toBeVisible()
    await expect(page.getByPlaceholder(/password/i)).toHaveCount(0)
    await expect(page.getByRole('button', { name: /register|sign up|create account/i })).toBeVisible()
  })

  test('registration asks to check the email', async ({ page }) => {
    await page.goto('/register')
    if (!page.url().includes('/register')) {
      test.skip(true, '/register not available')
      return
    }

    await page.getByPlaceholder(/name/i).fill('Register Test User')
    await page.getByPlaceholder(/email/i).fill(uniqueEmail('reg'))
    await page.getByRole('button', { name: /register|sign up|create account/i }).click()

    await expect(page.getByText('Check your email')).toBeVisible({ timeout: 10000 })
    await expect(page).toHaveURL('/register')
  })

  test('registration of a known email looks the same', async ({ page }) => {
    await page.goto('/register')
    if (!page.url().includes('/register')) {
      test.skip(true, '/register not available')
      return
    }

    await page.getByPlaceholder(/name/i).fill('Duplicate User')
    await page.getByPlaceholder(/email/i).fill(DEMO_EMAIL)
    await page.getByRole('button', { name: /register|sign up|create account/i }).click()

    await expect(page.getByText('Check your email')).toBeVisible({ timeout: 10000 })
    await expect(page.locator('.text-red-600')).toHaveCount(0)
  })

  test('registration rejects empty name', async ({ page }) => {
    await page.goto('/register')
    if (!page.url().includes('/register')) {
      test.skip(true, '/register not available')
      return
    }

    await page.getByPlaceholder(/email/i).fill(uniqueEmail('reg-no-name'))
    await page.getByRole('button', { name: /register|sign up|create account/i }).click()

    await expect(page).toHaveURL('/register')
    await expect(page.getByText('Check your email')).not.toBeVisible()
  })

  test('has a link back to /login', async ({ page }) => {
    await page.goto('/register')
    if (!page.url().includes('/register')) {
      test.skip(true, '/register not available')
      return
    }

    // Use the link in the form area (below the form), not the nav link
    const loginLink = page.locator('p').getByRole('link', { name: /login|sign in|already have/i })
    await expect(loginLink).toBeVisible()
    await loginLink.click()
    await expect(page).toHaveURL('/login', { timeout: 15000 })
  })
})
