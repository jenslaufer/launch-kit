// @ts-check
import { test, expect } from '@playwright/test'
import { loginAsAdmin, getAdminToken, createSegment, deleteSegment, createCampaign, deleteCampaign, createMailApi, deleteMailApi } from './helpers.js'

const BASE_URL = process.env.E2E_BASE_URL || 'http://localhost:3000'

/** Wait until the list has replaced its skeleton rows. */
async function listLoaded(page) {
  await page.waitForFunction(() => !document.querySelector('tbody .animate-pulse'), { timeout: 15000 })
}

const rowOf = (page, subject) => page.locator('tbody tr', { hasText: subject })

/** A mail, a segment and a draft campaign on both, created through the API. */
async function seedDraft(token, tag, body = '<p>E2E body</p>') {
  const ts = Date.now()
  const mail = await createMailApi(BASE_URL, token, `e2e-${tag.toLowerCase()}-${ts}`, `${tag} Campaign ${ts}`, body)
  const segment = await createSegment(BASE_URL, token, `${tag} Seg ${ts}`, '')
  const campaign = await createCampaign(BASE_URL, token, mail.id, [segment.id])
  return { mail, segment, campaign }
}

async function cleanup(token, { mail, segment, campaign }) {
  if (campaign) await deleteCampaign(BASE_URL, token, campaign.id)
  await deleteMailApi(BASE_URL, token, mail.id)
  await deleteSegment(BASE_URL, token, segment.id)
}

test.describe('Campaigns page', () => {
  test.beforeEach(async ({ page }) => {
    await loginAsAdmin(page)
    await page.goto('/campaigns')
    await listLoaded(page)
  })

  test('shows campaigns list or empty state', async ({ page }) => {
    await expect(
      page.locator('tbody tr').or(page.getByRole('heading', { name: 'No campaigns yet' })).first(),
    ).toBeVisible()
  })

  test('content persists after loading', async ({ page }) => {
    const add = page.getByTestId('new-campaign-btn')
    await expect(add).toBeVisible()
    await page.waitForTimeout(1000)
    await expect(add).toBeVisible()
    await expect(page.getByRole('heading', { name: 'Campaigns', level: 1 })).toBeVisible()
  })

  test('can create campaign on its own page', async ({ page }) => {
    const ts = Date.now()
    const token = await getAdminToken(BASE_URL)
    const mail = await createMailApi(BASE_URL, token, `e2e-cam-${ts}`, `Test Campaign ${ts}`, '<p>E2E test body</p>')
    const segment = await createSegment(BASE_URL, token, `Cam Seg ${ts}`, '')

    await page.reload()
    await listLoaded(page)
    await page.getByTestId('new-campaign-btn').click()

    await expect(page).toHaveURL(/\/campaigns\/new$/)
    await expect(page.getByRole('heading', { name: 'New Campaign', level: 1 })).toBeVisible()

    await page.getByRole('combobox', { name: 'Mail' }).selectOption(mail.id)
    // The preview renders the mail without any sandbox permission.
    const preview = page.frameLocator('iframe')
    await expect(preview.getByText('E2E test body')).toBeVisible()
    await expect(page.locator('iframe')).toHaveAttribute('sandbox', '')

    await page.getByRole('checkbox', { name: new RegExp(segment.name) }).check()
    await page.getByRole('button', { name: 'Create Campaign' }).click()

    await expect(page.getByText('Campaign created')).toBeVisible()
    await expect(page).toHaveURL(/\/campaigns$/)
    await expect(page.locator('tbody').getByText(mail.subject)).toBeVisible()

    // Cleanup
    const res = await fetch(`${BASE_URL}/t/default/marketing/admin/campaigns`, {
      headers: { Authorization: `Bearer ${token}` },
    })
    const created = (await res.json()).find((c) => c.mail_id === mail.id)
    await cleanup(token, { mail, segment, campaign: created })
  })

  test('without a mail the page creates nothing', async ({ page }) => {
    await page.goto('/campaigns/new')
    await page.getByRole('button', { name: 'Create Campaign' }).click()
    await expect(page.getByText('Please select a mail')).toBeVisible()
    await expect(page).toHaveURL(/\/campaigns\/new$/)
  })

  test('created campaign appears in list with draft status', async ({ page }) => {
    const token = await getAdminToken(BASE_URL)
    const seeded = await seedDraft(token, 'Draft')

    await page.reload()
    await listLoaded(page)

    const row = rowOf(page, seeded.mail.subject)
    await expect(row).toBeVisible()
    await expect(row.locator('span', { hasText: 'Draft' }).first()).toBeVisible()

    await cleanup(token, seeded)
  })

  test('a draft opens as the editor with its stored mail and segments, also after a reload', async ({ page }) => {
    const token = await getAdminToken(BASE_URL)
    const seeded = await seedDraft(token, 'Deep', '<p>Deep link body</p>')
    const { mail, segment, campaign } = seeded

    await page.reload()
    await listLoaded(page)
    await rowOf(page, mail.subject).getByRole('link', { name: mail.subject, exact: true }).click()
    await expect(page).toHaveURL(new RegExp(`/campaigns/${campaign.id}$`))

    for (const pass of ['link', 'reload']) {
      if (pass === 'reload') await page.reload()
      await expect(page.getByRole('heading', { name: mail.subject, level: 1 })).toBeVisible()
      const select = page.getByRole('combobox', { name: 'Mail' })
      await expect(select).toHaveValue(mail.id)
      await expect(select).toBeDisabled()
      await expect(page.getByRole('checkbox', { name: new RegExp(segment.name) })).toBeChecked()
      await expect(page.frameLocator('iframe').getByText('Deep link body')).toBeVisible()
      await expect(page.getByRole('button', { name: 'Send', exact: true })).toBeVisible()
    }

    // Saving keeps today's edit: segments only, then back to the list.
    await page.getByRole('checkbox', { name: new RegExp(segment.name) }).uncheck()
    await page.getByRole('button', { name: 'Save Changes' }).click()
    await expect(page.getByText('Campaign updated')).toBeVisible()
    await expect(page).toHaveURL(/\/campaigns$/)

    const res = await fetch(`${BASE_URL}/t/default/marketing/admin/campaigns/${campaign.id}`, {
      headers: { Authorization: `Bearer ${token}` },
    })
    expect((await res.json()).campaign.segment_ids ?? []).toEqual([])

    await cleanup(token, seeded)
  })

  for (const id of ['00000000-0000-4000-8000-000000000000', 'not-a-campaign']) {
    test(`an unknown id (${id}) shows a not-found state with a way back`, async ({ page }) => {
      await page.goto(`/campaigns/${id}`)
      await expect(page.getByRole('heading', { name: 'Campaign not found' })).toBeVisible()
      await page.getByRole('link', { name: 'Back to campaigns' }).click()
      await expect(page).toHaveURL(/\/campaigns$/)
    })
  }

  test('can delete draft campaign', async ({ page }) => {
    const token = await getAdminToken(BASE_URL)
    const seeded = await seedDraft(token, 'Del')
    const { mail } = seeded

    await page.reload()
    await listLoaded(page)

    await rowOf(page, mail.subject).getByRole('button', { name: `Delete ${mail.subject}` }).click()

    const confirm = page.getByRole('alertdialog')
    await expect(confirm.getByRole('heading', { name: new RegExp(mail.subject) })).toBeVisible()
    await confirm.getByRole('button', { name: 'Delete' }).click()

    await expect(page.locator('tbody').getByText(mail.subject)).not.toBeVisible()
    await expect(page.getByText('Campaign deleted')).toBeVisible()

    await cleanup(token, { ...seeded, campaign: null })
  })

  test('@mobile reaches the campaign page through the row menu', async ({ page }) => {
    const token = await getAdminToken(BASE_URL)
    const seeded = await seedDraft(token, 'Phone')
    const { mail, campaign } = seeded

    await page.reload()
    await listLoaded(page)
    const row = rowOf(page, mail.subject)
    await expect(row.getByRole('button', { name: `Send ${mail.subject}` })).toBeHidden()

    await row.getByRole('button', { name: `Actions for ${mail.subject}` }).click()
    await page.getByRole('menuitem', { name: 'Edit' }).click()
    await expect(page).toHaveURL(new RegExp(`/campaigns/${campaign.id}$`))
    await expect(page.getByRole('combobox', { name: 'Mail' })).toHaveValue(mail.id)
    expect(await page.evaluate(() => document.scrollingElement.scrollWidth)).toBe(390)

    await cleanup(token, seeded)
  })
})
