// @ts-check
import { test, expect } from '@playwright/test'
import {
  loginAsAdmin,
  getAdminToken,
  createMailApi,
  deleteMailApi,
  createFlow,
  activateFlow,
  pauseFlow,
  deleteFlow,
  deleteSegment,
  importTenant,
  deleteTenant,
} from './helpers.js'

// The list lives at /mails; a mail is written and edited on its own page
// (/mails/new, /mails/:id) with the preview beside the form.

const BASE_URL = process.env.E2E_BASE_URL || 'http://localhost:3000'
const MARKETING = (tenant = 'default') => `${BASE_URL}/t/${tenant}/marketing`

/** Wait until the list has replaced its skeleton rows. */
async function listLoaded(page) {
  await page.waitForFunction(() => !document.querySelector('tbody .animate-pulse'), { timeout: 15000 })
}

async function openList(page) {
  await page.goto('/mails')
  await listLoaded(page)
}

async function mailsOf(token, tenant) {
  const res = await fetch(`${MARKETING(tenant)}/admin/mails`, { headers: { Authorization: `Bearer ${token}` } })
  return res.ok ? res.json() : []
}

const rowOf = (page, subject) => page.locator('tbody tr', { hasText: subject })
const preview = (page) => page.getByRole('complementary', { name: 'Preview' })

test.describe('Mails page', () => {
  test.beforeEach(async ({ page }) => {
    await loginAsAdmin(page)
    await openList(page)
  })

  test('shows mails list or empty state', async ({ page }) => {
    await expect(page.locator('tbody tr').first().or(page.getByRole('heading', { name: 'No mails yet' }))).toBeVisible()
  })

  test('can create a mail on its own page and it appears in the list', async ({ page }) => {
    const ts = Date.now()
    const subject = `Test Mail ${ts}`
    const slug = `test-mail-${ts}`
    const token = await getAdminToken(BASE_URL)

    await page.getByRole('button', { name: 'New Mail' }).first().click()
    await expect(page).toHaveURL(/\/mails\/new$/)
    await expect(page.getByRole('heading', { level: 1, name: 'New Mail' })).toBeVisible()

    await page.getByLabel('Subject').fill(subject)
    // The slug follows the subject until it is edited by hand.
    await expect(page.getByLabel('Slug')).toHaveValue(`test-mail-${ts}`)
    await page.getByLabel('Slug').fill(slug)
    await page.getByLabel('HTML Body').fill('<p>E2E test body</p>')

    await page.getByRole('button', { name: 'Save' }).click()

    await expect(page.getByText('Mail created')).toBeVisible()
    await expect(page).toHaveURL(/\/mails$/)
    await expect(rowOf(page, subject)).toBeVisible()

    const created = (await mailsOf(token)).find((m) => m.slug === slug)
    if (created) await deleteMailApi(BASE_URL, token, created.id)
  })

  test('the preview beside the form follows the HTML while typing', async ({ page }) => {
    // Two columns from xl (80rem); 1280 px would sit exactly on the edge.
    await page.setViewportSize({ width: 1440, height: 900 })
    await page.goto('/mails/new')
    const frame = preview(page).locator('iframe')
    await expect(frame).toHaveAttribute('sandbox', '')

    await page.getByLabel('Subject').fill('Live preview')
    await page.getByLabel('HTML Body').fill('<h1>Typed live</h1>')
    await expect(frame).toHaveAttribute('srcdoc', '<h1>Typed live</h1>')
    await expect(page.frameLocator('aside iframe').getByRole('heading', { name: 'Typed live' })).toBeVisible()
    await expect(preview(page)).toContainText('Live preview')

    // Desktop: the preview sits to the right of the fields.
    const field = await page.getByLabel('Subject').boundingBox()
    const pane = await preview(page).boundingBox()
    expect(pane.x).toBeGreaterThan(field.x + field.width)
  })

  // #510: typed text is not dropped without a question.
  test('asks before leaving a typed mail: stay keeps the text, leave navigates', async ({ page }) => {
    await page.goto('/mails/new')
    await page.getByLabel('Subject').fill('Unsaved draft')
    await expect(page.getByLabel('Slug')).toHaveValue('unsaved-draft')

    // The sidebar link asks first; staying keeps the text and the URL.
    const sidebar = page.getByRole('navigation', { name: 'Sections' })
    await sidebar.getByRole('link', { name: 'Mails' }).click()
    const dialog = page.getByRole('alertdialog', { name: 'Discard unsaved changes?' })
    await expect(dialog).toBeVisible()
    await dialog.getByRole('button', { name: 'Keep editing' }).click()
    await expect(dialog).toBeHidden()
    await expect(page).toHaveURL(/\/mails\/new$/)
    await expect(page.getByLabel('Subject')).toHaveValue('Unsaved draft')

    // Cancel asks as well; leaving navigates to the list.
    await page.getByRole('button', { name: 'Cancel' }).click()
    await dialog.getByRole('button', { name: 'Leave without saving' }).click()
    await expect(page).toHaveURL(/\/mails$/)
    await expect(page.getByLabel('Subject')).toHaveCount(0)
  })

  test('an untouched new mail leaves without a question', async ({ page }) => {
    await page.goto('/mails/new')
    await expect(page.getByLabel('Subject')).toBeVisible()
    await page.getByRole('link', { name: 'Mails' }).first().click()
    await expect(page).toHaveURL(/\/mails$/)
    await expect(page.getByRole('alertdialog')).toHaveCount(0)
  })

  test('can edit a mail subject and change persists after reload', async ({ page }) => {
    const ts = Date.now()
    const slug = `edit-mail-${ts}`
    const originalSubject = `Edit Mail ${ts}`
    const updatedSubject = `Updated Mail ${ts}`
    const token = await getAdminToken(BASE_URL)
    const mail = await createMailApi(BASE_URL, token, slug, originalSubject)

    await page.reload()
    await listLoaded(page)

    await rowOf(page, originalSubject).getByRole('link', { name: originalSubject, exact: true }).click()
    await expect(page).toHaveURL(new RegExp(`/mails/${mail.id}$`))
    await expect(page.getByRole('heading', { level: 1, name: 'Edit Mail' })).toBeVisible()
    await expect(page.getByText('Changing the slug can break flows that refer to this mail.')).toBeVisible()

    await page.getByLabel('Subject').fill(updatedSubject)
    // Editing the subject leaves the slug of a stored mail alone.
    await expect(page.getByLabel('Slug')).toHaveValue(slug)
    await page.getByRole('button', { name: 'Save' }).click()

    await expect(page.getByText('Mail saved')).toBeVisible()
    await expect(page).toHaveURL(/\/mails$/)

    await page.reload()
    await listLoaded(page)
    await expect(rowOf(page, updatedSubject)).toBeVisible()

    await deleteMailApi(BASE_URL, token, mail.id)
  })

  test('a direct link or reload of a mail page loads the record', async ({ page }) => {
    const ts = Date.now()
    const token = await getAdminToken(BASE_URL)
    const mail = await createMailApi(BASE_URL, token, `deep-link-${ts}`, `Deep Link ${ts}`, '<p>Deep body</p>')

    await page.goto(`/mails/${mail.id}`)
    await expect(page.getByLabel('Subject')).toHaveValue(`Deep Link ${ts}`)
    await page.reload()
    await expect(page.getByLabel('Slug')).toHaveValue(`deep-link-${ts}`)
    await expect(page.getByLabel('HTML Body')).toHaveValue('<p>Deep body</p>')
    await expect(preview(page).locator('iframe')).toHaveAttribute('srcdoc', '<p>Deep body</p>')

    await deleteMailApi(BASE_URL, token, mail.id)
  })

  for (const id of ['00000000-0000-4000-8000-000000000000', 'not-a-mail']) {
    test(`an unknown id (${id}) shows a not-found state with a way back`, async ({ page }) => {
      await page.goto(`/mails/${id}`)
      await expect(page.getByRole('heading', { name: 'Mail not found' })).toBeVisible()
      await page.getByRole('link', { name: 'Back to mails' }).click()
      await expect(page).toHaveURL(/\/mails$/)
    })
  }

  test('can delete a mail and it disappears from list', async ({ page }) => {
    const ts = Date.now()
    const subject = `Delete Mail ${ts}`
    const token = await getAdminToken(BASE_URL)
    await createMailApi(BASE_URL, token, `del-mail-${ts}`, subject)

    await page.reload()
    await listLoaded(page)

    await rowOf(page, subject).getByRole('button', { name: `Delete ${subject}` }).click()

    const confirm = page.getByRole('alertdialog')
    await expect(confirm.getByRole('heading', { name: new RegExp(subject) })).toBeVisible()
    await confirm.getByRole('button', { name: 'Delete' }).click()

    await expect(page.locator('tbody').getByText(subject)).not.toBeVisible()
    await expect(page.getByText('Mail deleted')).toBeVisible()
  })

  test('preview iframe sandbox blocks script execution', async ({ page }) => {
    const ts = Date.now()
    const subject = `Preview XSS ${ts}`
    const htmlBody = '<p>hi</p><script>window.parent._xss=true;window._xss=true<\/script>'
    const token = await getAdminToken(BASE_URL)
    const mail = await createMailApi(BASE_URL, token, `preview-xss-${ts}`, subject, htmlBody)

    await page.reload()
    await listLoaded(page)
    await rowOf(page, subject).getByRole('link', { name: subject, exact: true }).click()

    const frame = preview(page).locator('iframe')
    await expect(frame).toBeVisible()
    await expect(frame).toHaveAttribute('sandbox', '')
    await expect(frame).toHaveAttribute('srcdoc', htmlBody)

    // Script inside the sandboxed iframe must not execute on the parent page.
    expect(await page.evaluate(() => window._xss === true)).toBe(false)

    await page.getByRole('button', { name: 'Cancel' }).click()
    await expect(page).toHaveURL(/\/mails$/)
    await deleteMailApi(BASE_URL, token, mail.id)
  })

  test('delete blocked by active flow shows toast with flow ID', async ({ page }) => {
    const ts = Date.now()
    const slug = `delete-blocked-${ts}`
    const subject = `Delete Blocked ${ts}`
    const token = await getAdminToken(BASE_URL)
    const mail = await createMailApi(BASE_URL, token, slug, subject)

    const yaml = `flow: delete-blocked-${ts}\ntrigger: event(signup)\nsteps:\n  - send: ${slug}\n  - stop\n`
    const flow = await createFlow(BASE_URL, token, yaml, 'Block delete test')
    await activateFlow(BASE_URL, token, flow.id)

    try {
      await page.reload()
      await listLoaded(page)

      await rowOf(page, subject).getByRole('button', { name: `Delete ${subject}` }).click()
      const confirm = page.getByRole('alertdialog')
      await expect(confirm.getByRole('heading', { name: new RegExp(subject) })).toBeVisible()
      await confirm.getByRole('button', { name: 'Delete' }).click()

      // The toast names the flow that uses the mail.
      await expect(page.getByText(new RegExp(`used by flow\\(s\\) ${flow.id}`))).toBeVisible({ timeout: 5000 })

      // Mail still in list and in the API.
      await expect(page.locator('tbody').getByText(subject)).toBeVisible()
      const res = await fetch(`${MARKETING()}/admin/mails/${mail.id}`, { headers: { Authorization: `Bearer ${token}` } })
      expect(res.ok).toBe(true)
    } finally {
      await pauseFlow(BASE_URL, token, flow.id)
      await deleteFlow(BASE_URL, token, flow.id)
      await deleteMailApi(BASE_URL, token, mail.id)
    }
  })

  test('slug collision: second create with same slug shows error', async ({ page }) => {
    const ts = Date.now()
    const slug = `collision-${ts}`
    const token = await getAdminToken(BASE_URL)
    const mail = await createMailApi(BASE_URL, token, slug, `Collision Mail ${ts}`)

    await page.goto('/mails/new')
    await page.getByLabel('Subject').fill('Collision Attempt')
    await page.getByLabel('Slug').fill(slug)
    await page.getByLabel('HTML Body').fill('<p>Collision</p>')
    await page.getByRole('button', { name: 'Save' }).click()

    await expect(page.getByText('This slug already exists')).toBeVisible()
    await expect(page.getByLabel('Slug')).toHaveAttribute('aria-invalid', 'true')
    await expect(page).toHaveURL(/\/mails\/new$/)

    // The typed form is unsaved: Cancel asks before it leaves.
    await page.getByRole('button', { name: 'Cancel' }).click()
    await page.getByRole('alertdialog').getByRole('button', { name: 'Leave without saving' }).click()
    await expect(page).toHaveURL(/\/mails$/)
    await deleteMailApi(BASE_URL, token, mail.id)
  })

  // #479: a 409 that is not a slug collision shows the backend's reason.
  test('a confirmation mail that loses its placeholder shows the backend reason, not a slug error', async ({ page }) => {
    const ts = Date.now()
    const slug = `confirm-${ts}`
    const token = await getAdminToken(BASE_URL)
    const mail = await createMailApi(BASE_URL, token, slug, `Confirm ${ts}`, '<p><a href="{{.ConfirmURL}}">Confirm</a></p>')
    const res = await fetch(`${MARKETING()}/admin/segments`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${token}` },
      body: JSON.stringify({ name: `Confirm Seg ${ts}`, description: '', confirm_mail_slug: slug }),
    })
    expect(res.ok).toBe(true)
    const segment = await res.json()

    try {
      await page.goto(`/mails/${mail.id}`)
      await page.getByLabel('HTML Body').fill('<p>No placeholder</p>')
      await page.getByRole('button', { name: 'Save' }).click()

      await expect(page.getByText('mail is the confirmation mail of segments; keep its slug and {{.ConfirmURL}}')).toBeVisible()
      await expect(page.getByLabel('Slug')).toHaveAttribute('aria-invalid', 'false')
      await expect(page.getByText('This slug already exists')).toHaveCount(0)
      await expect(page).toHaveURL(new RegExp(`/mails/${mail.id}$`))
    } finally {
      await deleteSegment(BASE_URL, token, segment.id)
      await deleteMailApi(BASE_URL, token, mail.id)
    }
  })

  test('switching tenant on the mail page returns to the list and saves nothing', async ({ page }) => {
    const ts = Date.now()
    const other = `mails-switch-${ts}`
    const slug = `switch-draft-${ts}`
    const token = await getAdminToken(BASE_URL)
    const { tenant_id: tenantId } = await importTenant(BASE_URL, token, { slug: other, name: `Mail Switch ${ts}`, clients: [] })

    try {
      await page.reload()
      await listLoaded(page)
      await page.getByRole('button', { name: 'New Mail' }).first().click()
      await page.getByLabel('Subject').fill(`Switch Draft ${ts}`)
      await page.getByLabel('Slug').fill(slug)
      await page.getByLabel('HTML Body').fill('<p>Draft</p>')

      await page.locator('aside select').selectOption(other)
      await expect(page).toHaveURL(/\/mails$/)
      await expect(page.getByLabel('Subject')).toHaveCount(0)

      for (const tenant of ['default', other]) {
        expect((await mailsOf(token, tenant)).some((m) => m.slug === slug)).toBe(false)
      }
    } finally {
      await deleteTenant(BASE_URL, token, tenantId)
    }
  })

  test('@mobile edits a mail through the row menu with the fields first and the save bar in reach', async ({ page }) => {
    const ts = Date.now()
    const subject = `Phone Mail ${ts}`
    const token = await getAdminToken(BASE_URL)
    const mail = await createMailApi(BASE_URL, token, `phone-mail-${ts}`, subject)

    try {
      await page.reload()
      await listLoaded(page)
      const row = rowOf(page, subject)
      await expect(row.getByRole('button', { name: `Delete ${subject}` })).toBeHidden()
      await row.getByRole('button', { name: `Actions for ${subject}` }).click()
      await page.getByRole('menuitem', { name: 'Edit' }).click()
      await expect(page).toHaveURL(new RegExp(`/mails/${mail.id}$`))

      // Fields first, the preview below them.
      const html = await page.getByLabel('HTML Body').boundingBox()
      const pane = await preview(page).boundingBox()
      expect(pane.y).toBeGreaterThan(html.y + html.height)
      // The save bar stays on screen while the top of the form is in view.
      await expect(page.getByRole('button', { name: 'Save' })).toBeInViewport()
      expect(await page.evaluate(() => document.scrollingElement.scrollWidth)).toBe(390)

      await page.getByLabel('Subject').fill(`${subject} edited`)
      await page.getByRole('button', { name: 'Save' }).click()
      await expect(page.getByText('Mail saved')).toBeVisible()
      await expect(rowOf(page, `${subject} edited`)).toBeVisible()
    } finally {
      await deleteMailApi(BASE_URL, token, mail.id)
    }
  })
})
