// @ts-check
import { test, expect } from '@playwright/test'
import {
  loginAsAdmin,
  getAdminToken,
  createContact,
  deleteContact,
  createFlow,
  activateFlow,
  pauseFlow,
  deleteFlow,
  triggerEvent,
  debugFlowTick,
} from './helpers.js'

const BASE_URL = process.env.E2E_BASE_URL || 'http://localhost:3000'

/** Wait until the list has replaced its skeleton rows. */
async function listLoaded(page) {
  await page.waitForFunction(() => !document.querySelector('tbody .animate-pulse'), { timeout: 15000 })
}

const rowOf = (page, name) => page.locator('tbody tr', { hasText: name })

/** A flow without mails, so it can be activated in any tenant state. */
const yamlFor = (name, event) => [`flow: ${name}`, `trigger: event(${event})`, 'steps:', '  - set: tag.e2e-flow-page', '  - stop'].join('\n')

/** Creates a flow through the API and brings it to `status`. */
async function seedFlow(token, name, status = 'draft') {
  const flow = await createFlow(BASE_URL, token, yamlFor(name, `${name}-event`))
  if (status !== 'draft') await activateFlow(BASE_URL, token, flow.id)
  if (status === 'paused') await pauseFlow(BASE_URL, token, flow.id)
  return flow
}

async function removeFlow(token, flow) {
  await pauseFlow(BASE_URL, token, flow.id).catch(() => {})
  await deleteFlow(BASE_URL, token, flow.id)
}

test.describe('Flow pages', () => {
  test.beforeEach(async ({ page }) => {
    await loginAsAdmin(page)
    await page.goto('/flows')
    await listLoaded(page)
  })

  test('an active flow opens read-only with its steps and enrollments, without a save button', async ({ page }) => {
    const ts = Date.now()
    const name = `e2e-active-${ts}`
    const token = await getAdminToken(BASE_URL)
    const flow = await seedFlow(token, name, 'active')
    const contact = await createContact(BASE_URL, token, `flow-page-${ts}@example.org`, 'Flow Page')

    try {
      await triggerEvent(BASE_URL, token, contact.id, `${name}-event`)
      await debugFlowTick(BASE_URL, token)

      await page.reload()
      await listLoaded(page)
      await rowOf(page, name).getByRole('link', { name, exact: true }).click()
      await expect(page).toHaveURL(new RegExp(`/flows/${flow.id}$`))

      await expect(page.getByRole('heading', { name, level: 1 })).toBeVisible()
      // The backend stores the parsed trigger of `event(x)` as `custom:x`.
      await expect(page.getByText(`custom:${name}-event`)).toBeVisible()
      const steps = page.getByRole('region', { name: 'Steps' })
      await expect(steps.getByRole('listitem')).toHaveCount(2)
      const enrollments = page.getByRole('region', { name: /^Enrollments/ })
      await expect(enrollments.getByRole('heading')).toHaveText('Enrollments (1)')
      await expect(enrollments.locator('tbody tr')).toHaveCount(1)

      await expect(page.locator('textarea')).toHaveCount(0)
      await expect(page.getByRole('button', { name: 'Save Changes' })).toHaveCount(0)
    } finally {
      await removeFlow(token, flow)
      await deleteContact(BASE_URL, token, contact.id)
    }
  })

  test('a 409 on a paused flow shows the backend message in a toast and keeps the YAML', async ({ page }) => {
    const ts = Date.now()
    const token = await getAdminToken(BASE_URL)
    const taken = await seedFlow(token, `e2e-taken-${ts}`)
    const paused = await seedFlow(token, `e2e-paused-${ts}`, 'paused')

    try {
      await page.goto(`/flows/${paused.id}`)
      const yaml = page.getByLabel('YAML Definition')
      const renamed = yamlFor(`e2e-taken-${ts}`, `e2e-paused-${ts}-event`)
      await yaml.fill(renamed)
      await page.getByRole('button', { name: 'Save Changes' }).click()

      await expect(page.getByText('flow name already exists')).toBeVisible()
      await expect(page).toHaveURL(new RegExp(`/flows/${paused.id}$`))
      await expect(yaml).toHaveValue(renamed)
    } finally {
      await removeFlow(token, paused)
      await removeFlow(token, taken)
    }
  })

  test('an unknown id shows a not-found state with a link to the list', async ({ page }) => {
    await page.goto('/flows/00000000-0000-4000-8000-000000000000')
    await expect(page.getByRole('heading', { name: 'Flow not found' })).toBeVisible()
    await page.getByRole('link', { name: 'Back to flows' }).click()
    await expect(page).toHaveURL(/\/flows$/)
  })

  test('@mobile the row menu offers activate, edit and delete for a draft or paused flow, only pause for an active one', async ({ page }) => {
    const ts = Date.now()
    const token = await getAdminToken(BASE_URL)
    const flows = {
      draft: await seedFlow(token, `e2e-phone-draft-${ts}`),
      paused: await seedFlow(token, `e2e-phone-paused-${ts}`, 'paused'),
      active: await seedFlow(token, `e2e-phone-active-${ts}`, 'active'),
    }

    try {
      await page.reload()
      await listLoaded(page)
      expect(await page.evaluate(() => document.scrollingElement.scrollWidth)).toBe(390)

      const menuOf = async (status) => {
        const name = `e2e-phone-${status}-${ts}`
        const row = rowOf(page, name)
        await expect(row.getByRole('button', { name: `Delete ${name}` })).toBeHidden()
        await row.getByRole('button', { name: `Actions for ${name}` }).click()
        const items = await page.getByRole('menuitem').allTextContents()
        await page.keyboard.press('Escape')
        await expect(page.getByRole('menu')).toBeHidden()
        return items.map((s) => s.trim())
      }

      expect(await menuOf('draft')).toEqual(['Activate', 'Edit', 'Delete'])
      expect(await menuOf('paused')).toEqual(['Activate', 'Edit', 'Delete'])
      expect(await menuOf('active')).toEqual(['Pause'])

      // Edit opens the flow's page.
      await rowOf(page, `e2e-phone-paused-${ts}`).getByRole('button', { name: `Actions for e2e-phone-paused-${ts}` }).click()
      await page.getByRole('menuitem', { name: 'Edit' }).click()
      await expect(page).toHaveURL(new RegExp(`/flows/${flows.paused.id}$`))
      await expect(page.getByLabel('YAML Definition')).toBeVisible()
      expect(await page.evaluate(() => document.scrollingElement.scrollWidth)).toBe(390)
    } finally {
      for (const flow of Object.values(flows)) await removeFlow(token, flow)
    }
  })
})
