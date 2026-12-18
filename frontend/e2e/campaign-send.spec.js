// @ts-check
import { test, expect } from '@playwright/test'
import { loginAsAdmin, getAdminToken, importTenant, deleteTenant } from './helpers.js'

const BASE_URL = process.env.E2E_BASE_URL || 'http://localhost:3000'

// Sending is the only irreversible bulk action in the product: it mails every
// contact in the campaign's segments and the campaign can never go back to
// draft. These tests drive the send from the UI and verify the actual mails via
// the capture mailer (MAILER_MODE=capture), the same simulator
// flow-mail-integration.spec.js uses.
//
// The suite runs against a tenant it imports itself rather than the shared
// `default` tenant, for two reasons:
//   1. The capture mailer is bypassed for any tenant that has an SMTP host
//      configured (marketing/sender.go mailerForTenant), and other specs edit
//      the SMTP settings of whichever tenant sorts first. A fresh tenant has no
//      SMTP host, so capture always applies regardless of spec order.
//   2. /admin/debug/sent-mails scopes captures to the tenant in the request
//      path, so these assertions cannot see — or clear — another spec's mails.

const ts = Date.now()
const SLUG = `send-${ts}`
const RECIPIENTS = [`recipient-1-${ts}@example.com`, `recipient-2-${ts}@example.com`]

/** @type {string} */ let token
/** @type {string} */ let tenantId
/** @type {string} */ let segmentId
let mailCounter = 0

/** Tenant-scoped marketing API call against the throwaway tenant. */
async function marketing(path, { method = 'GET', body } = {}) {
  const res = await fetch(`${BASE_URL}/t/${SLUG}/marketing${path}`, {
    method,
    headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${token}` },
    body: body ? JSON.stringify(body) : undefined,
  })
  return res
}

async function marketingJson(path, opts) {
  const res = await marketing(path, opts)
  if (!res.ok) throw new Error(`${opts?.method || 'GET'} ${path} failed (${res.status}): ${await res.text()}`)
  return res.json()
}

/** Captured mails for this tenant only. */
async function capturedSends() {
  return marketingJson('/admin/debug/sent-mails')
}

async function clearCaptured() {
  await marketing('/admin/debug/sent-mails', { method: 'DELETE' })
}

/** A fresh mail + draft campaign wired to the seeded segment. */
async function createDraftCampaign() {
  mailCounter += 1
  // Deliberately free of the word "Send": the subject renders as a link, and
  // an accessible-name match for "Send" would also hit it.
  const subject = `Blast ${ts} #${mailCounter}`
  const mail = await marketingJson('/admin/mails', {
    method: 'POST',
    body: {
      slug: `send-mail-${ts}-${mailCounter}`,
      subject,
      html_body: `<p>Payload ${ts} #${mailCounter}</p>`,
    },
  })
  const campaign = await marketingJson('/admin/campaigns', {
    method: 'POST',
    body: { mail_id: mail.id, segment_ids: [segmentId] },
  })
  return { mail, campaign, subject }
}

/**
 * The send worker is async and there is no debug tick to force it, so poll.
 * Status and count must both settle: the worker flips the campaign to 'sent'
 * only after the last recipient, so a count-only wait races the status.
 */
async function waitForSent(campaignId, expectedSent) {
  await expect
    .poll(
      async () => {
        const { campaign, stats } = await marketingJson(`/admin/campaigns/${campaignId}`)
        return `${campaign.status}:${stats.sent}`
      },
      {
        timeout: 20000,
        message: `campaign ${campaignId} never settled on sent:${expectedSent}`,
      },
    )
    .toBe(`sent:${expectedSent}`)
}

async function openCampaigns(page) {
  await loginAsAdmin(page)
  // Point the platform admin at the throwaway tenant via the real switcher.
  await page.locator('aside select').selectOption(SLUG)
  await page.goto('/campaigns')
  await page.waitForFunction(() => !document.querySelector('tbody .animate-pulse'), { timeout: 15000 })
}

/** The campaign's own page, opened from its row like an admin would. */
async function openCampaignPage(page, campaign, subject) {
  await openCampaigns(page)
  await page.locator('tr', { hasText: subject }).getByRole('link', { name: subject, exact: true }).click()
  await expect(page).toHaveURL(new RegExp(`/campaigns/${campaign.id}$`))
}

const confirmDialog = (page) => page.getByRole('alertdialog')

test.describe('Campaign send', () => {
  test.beforeAll(async () => {
    token = await getAdminToken(BASE_URL)

    // No `smtp` key -> no SMTP host -> the capture mailer handles the sends.
    const created = await importTenant(BASE_URL, token, {
      slug: SLUG,
      name: `Send Tenant ${ts}`,
      clients: [],
    })
    tenantId = created.tenant_id

    const segment = await marketingJson('/admin/segments', {
      method: 'POST',
      body: { name: `Send Segment ${ts}`, description: 'campaign send e2e' },
    })
    segmentId = segment.id

    for (const email of RECIPIENTS) {
      const contact = await marketingJson('/admin/contacts', {
        method: 'POST',
        body: { email, name: email.split('@')[0] },
      })
      await marketingJson(`/admin/segments/${segmentId}/contacts`, {
        method: 'POST',
        body: { contact_id: contact.id },
      })
    }
  })

  test.afterAll(async () => {
    if (tenantId) await deleteTenant(BASE_URL, token, tenantId)
  })

  test.beforeEach(async () => {
    await clearCaptured()
  })

  test('sending a draft campaign from the UI mails every contact in its segments', async ({ page }) => {
    const { campaign, subject } = await createDraftCampaign()

    await openCampaigns(page)
    const row = page.locator('tr', { hasText: subject })
    await expect(row).toBeVisible()
    await expect(row.locator('span', { hasText: 'Draft' }).first()).toBeVisible()

    await row.getByRole('button', { name: `Send ${subject}` }).click()

    // The confirm names the campaign and warns that the send is irreversible.
    // It says "selected segments" rather than naming them: the campaigns list
    // endpoint does not return segment_ids, so the view has no names to show.
    await expect(page.getByRole('heading', { name: `Send "${subject}"?` })).toBeVisible()
    await expect(page.getByText('This will send to contacts in: selected segments.')).toBeVisible()
    await expect(page.getByText('This cannot be undone')).toBeVisible()

    await confirmDialog(page).getByRole('button', { name: 'Send', exact: true }).click()

    await expect(page.getByText('Campaign queued for sending')).toBeVisible()
    await expect(row.locator('span', { hasText: 'Sending' }).first()).toBeVisible()

    // The mails actually went out — one per contact, with the mail's content.
    await waitForSent(campaign.id, RECIPIENTS.length)
    const sends = await capturedSends()
    const mine = sends.filter((s) => s.subject === subject)
    expect(mine).toHaveLength(RECIPIENTS.length)
    expect(mine.map((s) => s.to).sort()).toEqual([...RECIPIENTS].sort())
    expect(mine[0].body).toContain(`Payload ${ts}`)

    // The campaign reaches a terminal 'sent' state with the full count and no
    // failures — waitForSent already pinned the status.
    const stats = await marketingJson(`/admin/campaigns/${campaign.id}/stats`)
    expect(stats.total).toBe(RECIPIENTS.length)
    expect(stats.failed).toBe(0)
  })

  test('dismissing the confirm sends nothing', async ({ page }) => {
    const { campaign, subject } = await createDraftCampaign()

    await openCampaigns(page)
    const row = page.locator('tr', { hasText: subject })
    await row.getByRole('button', { name: `Send ${subject}` }).click()

    await expect(page.getByRole('heading', { name: `Send "${subject}"?` })).toBeVisible()
    await confirmDialog(page).getByRole('button', { name: 'Cancel' }).click()

    await expect(page.getByText('Campaign queued for sending')).toHaveCount(0)
    await expect(row.locator('span', { hasText: 'Draft' }).first()).toBeVisible()

    // Nothing was mailed and the campaign is still sendable.
    expect(await capturedSends()).toHaveLength(0)
    const { campaign: after } = await marketingJson(`/admin/campaigns/${campaign.id}`)
    expect(after.status).toBe('draft')
  })

  test('a sent campaign can no longer be sent, edited or deleted', async ({ page }) => {
    const { campaign, subject } = await createDraftCampaign()
    expect((await marketing(`/admin/campaigns/${campaign.id}/send`, { method: 'POST' })).status).toBe(202)
    await waitForSent(campaign.id, RECIPIENTS.length)

    await openCampaigns(page)
    const row = page.locator('tr', { hasText: subject })
    await expect(row.locator('span', { hasText: 'Sent' }).first()).toBeVisible()

    // The irreversible action leaves no way back: only Stats remains.
    await expect(row.getByRole('button', { name: `Send ${subject}` })).toHaveCount(0)
    await expect(row.getByRole('link', { name: `Edit ${subject}` })).toHaveCount(0)
    await expect(row.getByRole('button', { name: `Delete ${subject}` })).toHaveCount(0)
    await expect(row.getByRole('link', { name: `Stats for ${subject}` })).toBeVisible()

    // Its page is read-only: no form, no save, no send.
    await row.getByRole('link', { name: `Stats for ${subject}` }).click()
    await expect(page).toHaveURL(new RegExp(`/campaigns/${campaign.id}$`))
    await expect(page.getByText('Total', { exact: true })).toBeVisible()
    await expect(page.getByRole('combobox', { name: 'Mail' })).toHaveCount(0)
    await expect(page.getByRole('button', { name: 'Save Changes' })).toHaveCount(0)
    await expect(page.getByRole('button', { name: 'Send', exact: true })).toHaveCount(0)
  })

  test('without tracking consent the detail shows coverage instead of a 0% open rate', async ({ page }) => {
    // The seeded contacts carry no tracking_consent property, so opens are
    // never recorded for them (#399).
    const { campaign, subject } = await createDraftCampaign()
    expect((await marketing(`/admin/campaigns/${campaign.id}/send`, { method: 'POST' })).status).toBe(202)
    await waitForSent(campaign.id, RECIPIENTS.length)

    const stats = await marketingJson(`/admin/campaigns/${campaign.id}/stats`)
    expect(stats.tracking_consented).toBe(0)

    await openCampaigns(page)
    const row = page.locator('tr', { hasText: subject })
    // Opened column: no consent means no number.
    await expect(row.locator('td').nth(4)).toHaveText('—')

    await row.getByRole('link', { name: `Stats for ${subject}` }).click()
    await expect(page.getByText(`Tracking consent: 0 of ${RECIPIENTS.length} recipients`)).toBeVisible()
    await expect(page.getByText('Open tracking is off: no recipient has given tracking consent')).toBeVisible()
    await expect(page.getByText('Open rate: —')).toBeVisible()

    // The snapshot the campaign went out with, in a fully sandboxed frame.
    await expect(page.getByText('Showing snapshot at time of send')).toBeVisible()
    await expect(page.locator('iframe')).toHaveAttribute('sandbox', '')
    await expect(page.frameLocator('iframe').getByText(`Payload ${ts}`)).toBeVisible()

    // A reload of the page shows the same campaign.
    await page.reload()
    await expect(page.getByText('Open rate: —')).toBeVisible()
  })

  test('sending from the campaign page mails the segment and turns the page read-only', async ({ page }) => {
    const { campaign, subject } = await createDraftCampaign()

    await openCampaignPage(page, campaign, subject)
    await page.getByRole('button', { name: 'Send', exact: true }).click()

    // On its page the confirm can name the segments.
    await expect(page.getByText(`This will send to contacts in: Send Segment ${ts}.`)).toBeVisible()
    await confirmDialog(page).getByRole('button', { name: 'Send', exact: true }).click()

    await expect(page.getByText('Campaign queued for sending')).toBeVisible()
    await expect(page.getByText('Total', { exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: 'Send', exact: true })).toHaveCount(0)

    await waitForSent(campaign.id, RECIPIENTS.length)
    expect((await capturedSends()).filter((s) => s.subject === subject)).toHaveLength(RECIPIENTS.length)
  })

  test('a second send from a stale page shows the backend message in a toast', async ({ page }) => {
    const { campaign, subject } = await createDraftCampaign()
    await openCampaignPage(page, campaign, subject)

    // Someone else sends it while this page still shows the draft.
    expect((await marketing(`/admin/campaigns/${campaign.id}/send`, { method: 'POST' })).status).toBe(202)
    await waitForSent(campaign.id, RECIPIENTS.length)

    await page.getByRole('button', { name: 'Send', exact: true }).click()
    await confirmDialog(page).getByRole('button', { name: 'Send', exact: true }).click()

    await expect(page.getByText('can only send draft campaigns')).toBeVisible()
    expect((await capturedSends()).filter((s) => s.subject === subject)).toHaveLength(RECIPIENTS.length)
  })

  test('switching tenant on a campaign page returns to the list of the new tenant', async ({ page }) => {
    const { campaign, subject } = await createDraftCampaign()
    await openCampaignPage(page, campaign, subject)
    await expect(page.getByRole('heading', { name: subject, level: 1 })).toBeVisible()

    await page.locator('aside select').selectOption('default')

    await expect(page).toHaveURL(/\/campaigns$/)
    await page.waitForFunction(() => !document.querySelector('tbody .animate-pulse'), { timeout: 15000 })
    await expect(page.getByText(subject)).toHaveCount(0)

    // Nothing was saved or sent in either tenant.
    const { campaign: after } = await marketingJson(`/admin/campaigns/${campaign.id}`)
    expect(after.status).toBe('draft')
  })

  test('the backend refuses to send the same campaign twice', async () => {
    const { campaign, subject } = await createDraftCampaign()

    expect((await marketing(`/admin/campaigns/${campaign.id}/send`, { method: 'POST' })).status).toBe(202)
    await waitForSent(campaign.id, RECIPIENTS.length)

    // A second send must not double-mail the segment.
    const second = await marketing(`/admin/campaigns/${campaign.id}/send`, { method: 'POST' })
    expect(second.status).toBe(409)
    const body = await second.json()
    expect(body.error_description).toBe('can only send draft campaigns')

    const sends = await capturedSends()
    expect(sends.filter((s) => s.subject === subject)).toHaveLength(RECIPIENTS.length)
  })
})
