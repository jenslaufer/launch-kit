// @ts-check
import { test, expect } from '@playwright/test'
import {
  loginAsAdmin,
  getAdminToken,
  createContact,
  deleteContact,
  createFlow as createFlowApi,
  activateFlow as activateFlowApi,
  pauseFlow as pauseFlowApi,
  deleteFlow as deleteFlowApi,
  triggerEvent,
  debugFlowTick,
  clearCapturedSends,
} from './helpers.js'

const BASE_URL = process.env.E2E_BASE_URL || 'http://localhost:3000'
const MARKETING = `${BASE_URL}/t/default/marketing`

/**
 * Get enrollments for a flow via the admin API.
 * @param {string} token
 * @param {string} flowId
 * @returns {Promise<Array<{id: string, status: string, current_step: number}>>}
 */
async function getFlowEnrollments(token, flowId) {
  const res = await fetch(`${MARKETING}/admin/flows/${flowId}/enrollments`, {
    headers: { Authorization: `Bearer ${token}` },
  })
  if (!res.ok) {
    const body = await res.text()
    throw new Error(`getFlowEnrollments failed (${res.status}): ${body}`)
  }
  return res.json()
}

/**
 * Get notifications for a team via the admin API.
 * @param {string} token
 * @param {string} team
 * @returns {Promise<Array<{id: string, contact_id: string, team: string, message: string}>>}
 */
async function getNotificationsByTeam(token, team) {
  const res = await fetch(`${MARKETING}/admin/notifications?team=${encodeURIComponent(team)}`, {
    headers: { Authorization: `Bearer ${token}` },
  })
  if (!res.ok) {
    const body = await res.text()
    throw new Error(`getNotificationsByTeam failed (${res.status}): ${body}`)
  }
  return res.json()
}

test.describe('Flow Phase 5+6 integration', () => {
  test('set step: create flow via UI → activate → trigger → verify flow completes', async ({ page }) => {
    const token = await getAdminToken(BASE_URL)
    const ts = Date.now()

    const contact = await createContact(BASE_URL, token, `set-test-${ts}@example.org`, 'Set Test')
    await clearCapturedSends(BASE_URL, token)

    let flowId

    try {
      // --- Via UI: create flow with set step ---
      await loginAsAdmin(page)
      await page.goto('/flows')
      await page.waitForFunction(() => !document.querySelector('tbody .animate-pulse'), { timeout: 15000 })

      await page.getByTestId('new-flow-btn').click()
      await expect(page).toHaveURL(/\/flows\/new$/)
      await expect(page.getByRole('heading', { name: 'New Flow', level: 1 })).toBeVisible()

      const teamSlug = `qa-team-${ts}`
      const yamlDef = [
        `flow: set-e2e-${ts}`,
        'trigger: event(set-test)',
        'steps:',
        '  - set: tag.e2e-tested',
        `  - set: 'status = "verified"'`,
        '  - set: score + 10',
        `  - notify: ${teamSlug}`,
        '  - stop',
      ].join('\n')

      await page.getByLabel('YAML Definition').fill(yamlDef)
      await page.getByRole('button', { name: 'Create Flow' }).click()

      // Saving returns to the list.
      await expect(page.getByText('Flow created')).toBeVisible()
      await expect(page).toHaveURL(/\/flows$/)
      const flowRow = page.locator('tbody tr', { hasText: `set-e2e-${ts}` })
      await expect(flowRow).toBeVisible()

      // --- Activate flow via UI ---
      await flowRow.getByRole('button', { name: `Activate set-e2e-${ts}` }).click()
      await expect(flowRow.getByText('Active')).toBeVisible()

      // --- Get flow ID via API ---
      const flowsRes = await fetch(`${MARKETING}/admin/flows`, {
        headers: { Authorization: `Bearer ${token}` },
      })
      const flows = await flowsRes.json()
      const flow = flows.find((f) => f.name === `set-e2e-${ts}`)
      expect(flow).toBeTruthy()
      flowId = flow.id

      // --- Trigger enrollment via API ---
      await triggerEvent(BASE_URL, token, contact.id, 'set-test')
      await debugFlowTick(BASE_URL, token)

      // --- Verify enrollment completed ---
      const enrollments = await getFlowEnrollments(token, flowId)
      expect(enrollments.length).toBe(1)
      expect(enrollments[0].status).toBe('completed')

      // --- Verify server-side state: notify step created a notification row ---
      const notifications = await getNotificationsByTeam(token, teamSlug)
      const forContact = notifications.filter((n) => n.contact_id === contact.id)
      expect(forContact.length).toBe(1)
      expect(forContact[0].team).toBe(teamSlug)
    } finally {
      if (flowId) {
        await pauseFlowApi(BASE_URL, token, flowId).catch(() => {})
        await deleteFlowApi(BASE_URL, token, flowId)
      }
      await deleteContact(BASE_URL, token, contact.id)
      await clearCapturedSends(BASE_URL, token)
    }
  })

  test('webhook step: create flow via UI → activate → trigger → verify flow completes', async ({ page }) => {
    const token = await getAdminToken(BASE_URL)
    const ts = Date.now()

    const contact = await createContact(BASE_URL, token, `webhook-test-${ts}@example.org`, 'Webhook Test')
    await clearCapturedSends(BASE_URL, token)

    let flowId

    try {
      // --- Via UI: create flow with webhook step ---
      await loginAsAdmin(page)
      await page.goto('/flows')
      await page.waitForFunction(() => !document.querySelector('tbody .animate-pulse'), { timeout: 15000 })

      await page.getByTestId('new-flow-btn').click()
      await expect(page).toHaveURL(/\/flows\/new$/)
      await expect(page.getByRole('heading', { name: 'New Flow', level: 1 })).toBeVisible()

      // Use a webhook URL that deterministically fails DNS resolution —
      // .invalid is an RFC 2606 reserved TLD that never resolves, so the
      // backend webhook call will always error. Webhook failures must not
      // block flow progression: the enrollment must still reach 'completed'.
      const teamSlug = `webhook-qa-${ts}`
      const yamlDef = [
        `flow: webhook-e2e-${ts}`,
        'trigger: event(webhook-test)',
        'steps:',
        '  - set: tag.webhook-triggered',
        '  - webhook: http://webhook.invalid/status',
        '    method: POST',
        '    body:',
        '      email: "{{user.email}}"',
        `  - notify: ${teamSlug}`,
        '  - stop',
      ].join('\n')

      await page.getByLabel('YAML Definition').fill(yamlDef)
      await page.getByRole('button', { name: 'Create Flow' }).click()

      // Saving returns to the list.
      await expect(page.getByText('Flow created')).toBeVisible()
      await expect(page).toHaveURL(/\/flows$/)
      const flowRow = page.locator('tbody tr', { hasText: `webhook-e2e-${ts}` })
      await expect(flowRow).toBeVisible()

      // --- Activate flow via UI ---
      await flowRow.getByRole('button', { name: `Activate webhook-e2e-${ts}` }).click()
      await expect(flowRow.getByText('Active')).toBeVisible()

      // --- Get flow ID via API ---
      const flowsRes = await fetch(`${MARKETING}/admin/flows`, {
        headers: { Authorization: `Bearer ${token}` },
      })
      const flows = await flowsRes.json()
      const flow = flows.find((f) => f.name === `webhook-e2e-${ts}`)
      expect(flow).toBeTruthy()
      flowId = flow.id

      // --- Trigger enrollment via API ---
      await triggerEvent(BASE_URL, token, contact.id, 'webhook-test')

      // Webhook call fails (DNS error on .invalid TLD) but flow must still
      // complete. Failed webhooks retry with persisted exponential backoff
      // (1s/2s/4s, 4 attempts) before the step advances, so keep ticking
      // until the enrollment leaves the retry loop and completes.
      let enrollments = []
      await expect
        .poll(
          async () => {
            await debugFlowTick(BASE_URL, token)
            enrollments = await getFlowEnrollments(token, flowId)
            return enrollments.length === 1 ? enrollments[0].status : 'no-enrollment'
          },
          { timeout: 30000, intervals: [1000] },
        )
        .toBe('completed')
      expect(enrollments.length).toBe(1)

      // Verify server-side state: notify step (after the failed webhook) ran,
      // proving that webhook failure did not abort the remainder of the flow.
      const notifications = await getNotificationsByTeam(token, teamSlug)
      const forContact = notifications.filter((n) => n.contact_id === contact.id)
      expect(forContact.length).toBe(1)
      expect(forContact[0].team).toBe(teamSlug)
    } finally {
      if (flowId) {
        await pauseFlowApi(BASE_URL, token, flowId).catch(() => {})
        await deleteFlowApi(BASE_URL, token, flowId)
      }
      await deleteContact(BASE_URL, token, contact.id)
      await clearCapturedSends(BASE_URL, token)
    }
  })
})
