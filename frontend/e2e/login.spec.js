// @ts-check
import { test, expect } from '@playwright/test'
import { registerUser, getAdminToken, getUserToken, deleteUserApi, getCapturedSends } from './helpers.js'

const BASE_URL = process.env.E2E_BASE_URL || 'http://localhost:3000'

test.describe('Login page', () => {
  test('shows login page at /login', async ({ page }) => {
    await page.goto('/login')
    await expect(page).toHaveURL('/login')
    await expect(page).toHaveTitle('Launch Kit Admin')
    await expect(page.getByRole('banner')).toHaveText(/Launch Kit/)
    // The logo file is served and decodes, not just referenced.
    const logo = page.getByRole('banner').locator('img')
    await expect.poll(() => logo.evaluate((img) => img.naturalWidth)).toBeGreaterThan(0)
    await expect(page.getByRole('heading', { level: 1, name: 'Sign in' })).toBeVisible()
    await expect(page.getByLabel('Tenant')).toBeVisible()
    await expect(page.getByText('Leave empty for platform admin')).toBeVisible()
    await expect(page.getByPlaceholder('admin@example.com')).toBeVisible()
    await expect(page.getByPlaceholder('••••••••')).toBeVisible()
    await expect(page.getByRole('button', { name: 'Sign in', exact: true })).toBeVisible()
  })

  test('redirects to /login when not authenticated', async ({ page }) => {
    await page.goto('/login')
    await page.evaluate(() => localStorage.clear())

    await page.goto('/dashboard')
    await expect(page).toHaveURL('/login')

    await page.goto('/users')
    await expect(page).toHaveURL('/login')

    await page.goto('/clients')
    await expect(page).toHaveURL('/login')
  })

  test('shows English labels and error on wrong credentials in an English browser', async ({ page }) => {
    await page.goto('/login')
    await page.getByLabel('Email').fill('admin@launch-kit.local')
    await page.getByLabel('Password').fill('wrongpassword')
    await page.getByRole('button', { name: 'Sign in', exact: true }).click()
    await expect(page.getByRole('alert')).toHaveText('Email or password is wrong.')
    await expect(page).toHaveURL('/login')
  })

  test('shows error when non-admin tries to login', async ({ page }) => {
    const email = `user-${Date.now()}@example.com`
    const { id } = await registerUser(BASE_URL, email, 'testpass123', 'Regular User')

    await page.goto('/login')
    await page.getByPlaceholder('admin@example.com').fill(email)
    await page.getByPlaceholder('••••••••').fill('testpass123')
    await page.getByRole('button', { name: 'Sign in', exact: true }).click()

    await expect(page.getByRole('alert')).toHaveText('This account has no admin rights.')
    await expect(page).toHaveURL('/login')

    // Cleanup
    const token = await getAdminToken(BASE_URL)
    await deleteUserApi(BASE_URL, token, id)
  })

  test('successful admin login redirects to dashboard with loaded data', async ({ page }) => {
    // Capture JS errors
    const jsErrors = []
    page.on('pageerror', (err) => jsErrors.push(err.message))

    await page.goto('/login')
    await page.getByLabel('Tenant').fill('')
    await page.getByPlaceholder('admin@example.com').fill('admin@launch-kit.local')
    await page.getByPlaceholder('••••••••').fill('changeme')
    await page.getByRole('button', { name: 'Sign in', exact: true }).click()
    await expect(page).toHaveURL('/dashboard', { timeout: 15000 })

    // Verify dashboard actually loaded data (not stuck in loading state)
    await expect(page.getByText('Total Users')).toBeVisible()
    await page.waitForFunction(() => !document.querySelector('.animate-pulse'), { timeout: 10000 })

    // Verify tenant store initialized (platform admin sees selector)
    await expect(page.locator('aside select')).toBeVisible({ timeout: 5000 })

    // No JS errors during login flow
    expect(jsErrors).toEqual([])
  })

  test('logout returns to login page', async ({ page }) => {
    await page.goto('/login')
    await page.getByPlaceholder('admin@example.com').fill('admin@launch-kit.local')
    await page.getByPlaceholder('••••••••').fill('changeme')
    await page.getByRole('button', { name: 'Sign in', exact: true }).click()
    await expect(page).toHaveURL('/dashboard', { timeout: 10000 })

    await page.getByRole('button', { name: 'Sign out' }).click()
    await expect(page).toHaveURL('/login')

    await page.goto('/dashboard')
    await expect(page).toHaveURL('/login')
  })

  test('names the tenant when it does not exist', async ({ page }) => {
    await page.goto('/login')
    await page.getByLabel('Tenant').fill('doesnotexist')
    await page.getByPlaceholder('admin@example.com').fill('admin@launch-kit.local')
    await page.getByPlaceholder('••••••••').fill('whatever123')
    await page.getByRole('button', { name: 'Sign in', exact: true }).click()
    await expect(page.getByRole('alert')).toHaveText('Tenant “doesnotexist” not found.')
  })

  test('shows the rate-limit message on 429', async ({ page }) => {
    await page.route('**/auth/login', (route) =>
      route.fulfill({
        status: 429,
        contentType: 'application/json',
        body: JSON.stringify({ error: 'too_many_requests', error_description: 'rate limit exceeded' }),
      }),
    )
    await page.goto('/login')
    await page.getByPlaceholder('admin@example.com').fill('admin@launch-kit.local')
    await page.getByPlaceholder('••••••••').fill('whatever123')
    await page.getByRole('button', { name: 'Sign in', exact: true }).click()
    await expect(page.getByRole('alert')).toHaveText('Too many attempts. Please try again in a minute.')
  })
})

// The admin login speaks the browser's language before anyone signs in (#494).
test.describe('Login page in a German browser', () => {
  test.use({ locale: 'de-DE' })

  test('shows German labels and the German error message', async ({ page }) => {
    await page.goto('/login')
    await expect(page.getByRole('heading', { level: 1, name: 'Anmelden' })).toBeVisible()
    await expect(page.getByLabel('E-Mail')).toBeVisible()
    await expect(page.getByLabel('Passwort')).toBeVisible()
    await expect(page.getByText('Leer lassen für Plattform-Admin')).toBeVisible()
    await expect(page.getByRole('link', { name: 'Passwort vergessen?' })).toBeVisible()

    await page.getByLabel('E-Mail').fill('admin@launch-kit.local')
    await page.getByLabel('Passwort').fill('wrongpassword')
    await page.getByRole('button', { name: 'Anmelden', exact: true }).click()
    await expect(page.getByRole('alert')).toHaveText('E-Mail oder Passwort ist falsch.')
  })
})

test.describe('Password recovery (#340)', () => {
  test('"Forgot password?" points to the forgot-password page of the entered tenant', async ({ page }) => {
    await page.goto('/login')
    const link = page.getByRole('link', { name: 'Forgot password?' })
    await expect(link).toBeVisible()
    await expect(link).toHaveAttribute('href', '/t/default/auth/forgot-password')

    await page.getByLabel('Tenant').fill('  Acme ')
    await expect(link).toHaveAttribute('href', '/t/acme/auth/forgot-password')
  })

  test('resets the password from the admin login via the mailed link', async ({ page }) => {
    const email = `recover-${Date.now()}@example.com`
    const { id } = await registerUser(BASE_URL, email, 'oldpass123', 'Recover User')

    await page.goto('/login')
    await page.getByRole('link', { name: 'Forgot password?' }).click()
    await expect(page.getByRole('heading', { name: 'Passwort vergessen' })).toBeVisible()
    await page.getByLabel('E-Mail').fill(email)
    await page.getByRole('button', { name: 'Link senden' }).click()
    await expect(page.getByText('Falls ein Konto existiert, ist eine E-Mail unterwegs.')).toBeVisible()

    const token = await getAdminToken(BASE_URL)
    let mail
    await expect
      .poll(async () => {
        mail = (await getCapturedSends(BASE_URL, token)).find((m) => m.to === email)
        return Boolean(mail)
      })
      .toBe(true)
    const link = mail.body.match(/href="([^"]+)"/)[1].replaceAll('&amp;', '&')

    await page.goto(link)
    await page.getByLabel('Neues Passwort').fill('newpass123')
    await page.getByLabel('Passwort bestätigen').fill('newpass123')
    await page.getByRole('button', { name: 'Passwort zurücksetzen' }).click()
    await expect(page.getByRole('heading', { name: 'Passwort zurückgesetzt' })).toBeVisible()

    expect(await getUserToken(BASE_URL, email, 'newpass123')).toBeTruthy()

    await deleteUserApi(BASE_URL, token, id)
  })
})
