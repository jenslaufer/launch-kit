// @ts-check
import { test, expect } from '@playwright/test'
import { getAdminToken, createClient, deleteClientApi, createContact, deleteContact } from './helpers.js'

// The eye next to the password reveals and hides it, and keeps a 48px
// touch target over the right end of the input.
let client, loginPath
test.beforeAll(async ({ baseURL }) => {
  const token = await getAdminToken(baseURL)
  client = await createClient(baseURL, token, 'Eye', ['http://localhost:9999/cb'])
  const q = new URLSearchParams({ client_id: client.client_id, redirect_uri: 'http://localhost:9999/cb', response_type: 'code' })
  loginPath = `/t/default/auth/authorize?${q}`
})
test.afterAll(async ({ baseURL }) => {
  await deleteClientApi(baseURL, await getAdminToken(baseURL), client.client_id)
})

test('eye button reveals and hides the password', async ({ page }) => {
  await page.goto(loginPath)
  const input = page.locator('#password')
  // Toggle-button pattern: fixed name, state in aria-pressed.
  const eye = page.getByRole('button', { name: 'Passwort anzeigen' })
  await expect(eye).toBeVisible()
  await input.fill('geheim123')

  await eye.click()
  await expect(input).toHaveAttribute('type', 'text')
  await expect(eye).toHaveAttribute('aria-pressed', 'true')

  await eye.click()
  await expect(input).toHaveAttribute('type', 'password')
  await expect(eye).toHaveAttribute('aria-pressed', 'false')
  await expect(input).toHaveValue('geheim123')

  const box = await eye.boundingBox()
  const field = await input.boundingBox()
  expect(box.height).toBeGreaterThanOrEqual(44)
  expect(Math.abs(box.x + box.width - (field.x + field.width))).toBeLessThanOrEqual(1)
  expect(Math.abs(box.y + box.height - (field.y + field.height))).toBeLessThanOrEqual(1)
})

// A revealed password is submitted as a password field, so the browser
// never stores it as plain text.
test('submitting hides a revealed password', async ({ page }) => {
  await page.goto(loginPath)
  await page.getByLabel('E-Mail').fill('nobody@example.com')
  await page.locator('#password').fill('falsch123')
  await page.getByRole('button', { name: 'Passwort anzeigen' }).click()
  // auth.js registered its submit listener at load; this one runs after it.
  await page.evaluate(() => {
    document.querySelector('form').addEventListener('submit', (e) => {
      e.preventDefault()
      window.__typeAtSubmit = document.getElementById('password').type
    })
  })
  await page.getByRole('button', { name: 'Anmelden', exact: true }).click()
  expect(await page.evaluate(() => window.__typeAtSubmit)).toBe('password')
})

// The password form has two fields; each eye has its own name and reveals
// only its own field.
test('each field on the password form has its own eye', async ({ page, baseURL }) => {
  const token = await getAdminToken(baseURL)
  const contact = await createContact(baseURL, token, `eye-${Date.now()}@example.com`, 'Eye')
  try {
    await page.goto(`/t/default/auth/activate/${contact.invite_token}`)
    const fields = [
      ['#password', 'Passwort anzeigen'],
      ['#confirm', 'Passwortbestätigung anzeigen'],
    ]
    for (const [id, name] of fields) {
      const eye = page.getByRole('button', { name, exact: true })
      await expect(eye).toBeVisible()
      await eye.click()
      await expect(page.locator(id)).toHaveAttribute('type', 'text')
      for (const [other] of fields.filter(([o]) => o !== id)) {
        await expect(page.locator(other)).toHaveAttribute('type', 'password')
      }
      await eye.click()
    }
  } finally {
    await deleteContact(baseURL, token, contact.id)
  }
})
