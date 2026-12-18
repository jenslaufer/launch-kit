// @ts-check
import { test, expect } from '@playwright/test'
import {
  loginAsAdmin,
  getAdminToken,
  createMailApi,
  deleteMailApi,
  createContact,
  deleteContact,
  createFlow as createFlowApi,
  activateFlow as activateFlowApi,
  pauseFlow as pauseFlowApi,
  deleteFlow as deleteFlowApi,
  triggerEvent,
  debugFlowTick,
  getCapturedSends,
  clearCapturedSends,
} from './helpers.js'

const BASE_URL = process.env.E2E_BASE_URL || 'http://localhost:3000'

/** Wait until the list has replaced its skeleton rows. */
async function listLoaded(page) {
  await page.waitForFunction(() => !document.querySelector('tbody .animate-pulse'), { timeout: 15000 })
}

test.describe('Flow + Mail integration', () => {
  test('happy path: create mails, build flow via UI, activate, trigger, verify send', async ({ page }) => {
    const token = await getAdminToken(BASE_URL)
    const ts = Date.now()

    // --- Setup: second mail and contact via API ---
    const mail2 = await createMailApi(BASE_URL, token, `integration-tips-${ts}`, `Tips ${ts}`, '<p>Tip: RTFM</p>')
    const contact = await createContact(BASE_URL, token, `flow-test-${ts}@example.org`, 'Flow Test')
    await clearCapturedSends(BASE_URL, token)

    let flowId
    let mail1

    try {
      await loginAsAdmin(page)

      // --- Via UI: write the first mail on its own page ---
      await page.goto('/mails/new')
      await page.getByLabel('Subject').fill(`Welcome ${ts}`)
      await page.getByLabel('Slug').fill(`integration-welcome-${ts}`)
      await page.getByLabel('HTML Body').fill('<p>Hello from the happy path</p>')
      await page.getByRole('button', { name: 'Save' }).click()
      await expect(page.getByText('Mail created')).toBeVisible()
      await expect(page).toHaveURL(/\/mails$/)
      const mailsRes = await fetch(`${BASE_URL}/t/default/marketing/admin/mails`, {
        headers: { Authorization: `Bearer ${token}` },
      })
      mail1 = (await mailsRes.json()).find((m) => m.slug === `integration-welcome-${ts}`)
      expect(mail1).toBeTruthy()

      // --- Via UI: create flow ---
      await page.goto('/flows')
      await page.waitForFunction(() => !document.querySelector('tbody .animate-pulse'), { timeout: 15000 })

      await page.getByTestId('new-flow-btn').click()
      await expect(page).toHaveURL(/\/flows\/new$/)
      await expect(page.getByRole('heading', { name: 'New Flow', level: 1 })).toBeVisible()

      const yamlDef = [
        `flow: integration-test-flow-${ts}`,
        'trigger: event(signup)',
        'steps:',
        `  - send: integration-welcome-${ts}`,
        '  - wait: 1m',
        `  - send: integration-tips-${ts}`,
        '  - stop',
      ].join('\n')

      await page.getByLabel('YAML Definition').fill(yamlDef)
      await page.getByRole('button', { name: 'Create Flow' }).click()

      // Saving returns to the list.
      await expect(page.getByText('Flow created')).toBeVisible()
      await expect(page).toHaveURL(/\/flows$/)
      const flowRow = page.locator('tbody tr', { hasText: `integration-test-flow-${ts}` })
      await expect(flowRow).toBeVisible()

      // Verify draft status
      await expect(flowRow.getByText('Draft')).toBeVisible()

      // --- Activate flow via UI ---
      await flowRow.getByRole('button', { name: `Activate integration-test-flow-${ts}` }).click()
      await expect(flowRow.getByText('Active')).toBeVisible()

      // --- Get flow ID via API for later cleanup ---
      const flowsRes = await fetch(`${BASE_URL}/t/default/marketing/admin/flows`, {
        headers: { Authorization: `Bearer ${token}` },
      })
      const flows = await flowsRes.json()
      const flow = flows.find((f) => f.name === `integration-test-flow-${ts}`)
      expect(flow).toBeTruthy()
      flowId = flow.id

      // --- Trigger enrollment via API ---
      await triggerEvent(BASE_URL, token, contact.id, 'signup')

      // Force the executor to process immediately
      await debugFlowTick(BASE_URL, token)

      // --- Verify: first mail was sent ---
      const sends = await getCapturedSends(BASE_URL, token)
      const welcomeSend = sends.find((s) => s.subject === `Welcome ${ts}`)
      expect(welcomeSend).toBeTruthy()
      expect(welcomeSend.to).toBe(`flow-test-${ts}@example.org`)

      // The wait: 1m step means the second send won't happen yet — only assert the first.
    } finally {
      // --- Teardown ---
      if (flowId) {
        await pauseFlowApi(BASE_URL, token, flowId)
        await deleteFlowApi(BASE_URL, token, flowId)
      }
      if (mail1) await deleteMailApi(BASE_URL, token, mail1.id)
      await deleteMailApi(BASE_URL, token, mail2.id)
      await deleteContact(BASE_URL, token, contact.id)
      await clearCapturedSends(BASE_URL, token)
    }
  })

  test('negative: flow with nonexistent mail slug shows error and is not created', async ({ page }) => {
    const ts = Date.now()

    await loginAsAdmin(page)
    await page.goto('/flows')
    await page.waitForFunction(() => !document.querySelector('tbody .animate-pulse'), { timeout: 15000 })

    await page.getByTestId('new-flow-btn').click()
    await expect(page).toHaveURL(/\/flows\/new$/)
    await expect(page.getByRole('heading', { name: 'New Flow', level: 1 })).toBeVisible()

    const yamlDef = [
      `flow: bad-flow-${ts}`,
      'trigger: event(signup)',
      'steps:',
      `  - send: nonexistent-slug-${ts}`,
      '  - stop',
    ].join('\n')

    const yaml = page.getByLabel('YAML Definition')
    await yaml.fill(yamlDef)
    await page.getByRole('button', { name: 'Create Flow' }).click()

    // An error toast with the backend's text appears (it rejects unknown mail slugs)
    await expect(page.getByText('unknown mail slugs')).toBeVisible({ timeout: 5000 })

    // The page stays open with the YAML on error (no silent success)
    await expect(page).toHaveURL(/\/flows\/new$/)
    await expect(page.getByRole('heading', { name: 'New Flow', level: 1 })).toBeVisible()
    await expect(yaml).toHaveValue(yamlDef)

    // Leave the page (the typed YAML is unsaved, so Cancel asks first) and
    // verify the flow was NOT created
    await page.getByRole('button', { name: 'Cancel' }).click()
    await page.getByRole('alertdialog').getByRole('button', { name: 'Leave without saving' }).click()
    await expect(page).toHaveURL(/\/flows$/)
    await listLoaded(page)
    await expect(page.locator('tbody').getByText(`bad-flow-${ts}`)).not.toBeVisible()
  })
})
