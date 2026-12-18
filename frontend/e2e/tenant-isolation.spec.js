// @ts-check
import { test, expect } from '@playwright/test'
import { loginAsTenantAdmin, getAdminToken, getUserToken, importTenant, deleteTenant } from './helpers.js'

const BASE_URL = process.env.E2E_BASE_URL || 'http://localhost:3000'
const TENANT_ADMIN_PASSWORD = 'isoadminpass1'

// The core multi-tenancy promise: a tenant admin is all-powerful inside their
// own tenant and blind outside it.
//
// This suite is hermetic — it imports two throwaway tenants of its own and
// deletes them again. It never touches the shared `default` tenant, so it can
// assert on exact contact lists without another spec's fixtures bleeding in.
//
// The backend enforces isolation in iam.validateTenantAccess: a token whose
// `tid` claim does not match the tenant in the request path is rejected with
// 403 `invalid_token` / "token tenant mismatch", unless the token belongs to
// the platform tenant. Every assertion below pins one edge of that rule.

/** @param {string} slug @param {string} token @param {string} email */
async function createContactIn(slug, token, email) {
  const res = await fetch(`${BASE_URL}/t/${slug}/marketing/admin/contacts`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${token}` },
    body: JSON.stringify({ email, name: email.split('@')[0] }),
  })
  if (!res.ok) throw new Error(`createContactIn(${slug}) failed (${res.status}): ${await res.text()}`)
  return res.json()
}

/** @param {string} slug @param {string} token */
async function listContactsIn(slug, token) {
  const res = await fetch(`${BASE_URL}/t/${slug}/marketing/admin/contacts`, {
    headers: { Authorization: `Bearer ${token}` },
  })
  if (!res.ok) throw new Error(`listContactsIn(${slug}) failed (${res.status}): ${await res.text()}`)
  return res.json()
}

test.describe('Tenant admin isolation', () => {
  const ts = Date.now()
  const A = { slug: `iso-a-${ts}`, email: `admin@iso-a-${ts}.test`, contact: `alpha-${ts}@example.com` }
  const B = { slug: `iso-b-${ts}`, email: `admin@iso-b-${ts}.test`, contact: `beta-secret-${ts}@example.com` }

  /** @type {string} */ let platformToken
  /** @type {string} */ let tokenA

  test.beforeAll(async () => {
    platformToken = await getAdminToken(BASE_URL)

    // Two fresh tenants, each seeded with its own admin via the import API.
    for (const t of [A, B]) {
      const created = await importTenant(BASE_URL, platformToken, {
        slug: t.slug,
        name: `Isolation ${t.slug}`,
        admin: { email: t.email, password: TENANT_ADMIN_PASSWORD },
      })
      t.id = created.tenant_id
    }

    // One contact in each tenant, created with the platform admin's token.
    await createContactIn(A.slug, platformToken, A.contact)
    await createContactIn(B.slug, platformToken, B.contact)

    tokenA = await getUserToken(BASE_URL, A.email, TENANT_ADMIN_PASSWORD, A.slug)
  })

  test.afterAll(async () => {
    for (const t of [A, B]) {
      if (t.id) await deleteTenant(BASE_URL, platformToken, t.id)
    }
  })

  test('control: tenant admin CAN read their own tenant (isolation, not a broken token)', async () => {
    const contacts = await listContactsIn(A.slug, tokenA)
    expect(contacts.map((c) => c.email)).toContain(A.contact)
    // If this ever fails, the 403s below prove nothing — the token would simply be bad.
  })

  test('tenant admin sees only their own contacts in the UI', async ({ page }) => {
    await loginAsTenantAdmin(page, A.slug, A.email, TENANT_ADMIN_PASSWORD)
    await page.goto('/contacts')
    await page.waitForFunction(() => !document.querySelector('tbody .animate-pulse'), { timeout: 15000 })

    await expect(page.locator('tbody').getByText(A.contact)).toBeVisible()
    await expect(page.locator('tbody').getByText(B.contact)).toHaveCount(0)
  })

  test('tenant admin gets no tenant switcher and no platform navigation', async ({ page }) => {
    await loginAsTenantAdmin(page, A.slug, A.email, TENANT_ADMIN_PASSWORD)

    // The tenant <select> and the Platform section are platform-admin only.
    await expect(page.locator('aside select, nav select')).toHaveCount(0)
    await expect(page.getByRole('link', { name: 'Tenants' })).toHaveCount(0)
    await expect(page.getByText('Platform', { exact: true })).toHaveCount(0)
  })

  test('tampering with the selected tenant in localStorage exposes nothing', async ({ page }) => {
    await loginAsTenantAdmin(page, A.slug, A.email, TENANT_ADMIN_PASSWORD)

    // Point the client at tenant B and reload — the API must still refuse.
    await page.evaluate((slug) => localStorage.setItem('selected_tenant', slug), B.slug)

    const forbidden = page.waitForResponse(
      (r) => r.url().includes(`/t/${B.slug}/marketing/admin/contacts`),
      { timeout: 15000 },
    )
    await page.goto('/contacts')
    expect((await forbidden).status()).toBe(403)

    await expect(page.locator('tbody').getByText(B.contact)).toHaveCount(0)
    await expect(page.locator('body')).not.toContainText(B.contact)
  })

  test('tenant admin cannot READ another tenant\'s contacts', async () => {
    const res = await fetch(`${BASE_URL}/t/${B.slug}/marketing/admin/contacts`, {
      headers: { Authorization: `Bearer ${tokenA}` },
    })

    expect(res.status).toBe(403)
    const body = await res.json()
    expect(body.error).toBe('insufficient_scope')
    expect(body.error_description).toBe('token tenant mismatch')
  })

  test('tenant admin cannot MUTATE another tenant (no contact is created)', async () => {
    const injected = `injected-${ts}@example.com`
    const res = await fetch(`${BASE_URL}/t/${B.slug}/marketing/admin/contacts`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${tokenA}` },
      body: JSON.stringify({ email: injected, name: 'Injected' }),
    })

    expect(res.status).toBe(403)

    // The write must not have landed — verify with a token that CAN see tenant B.
    const contactsB = await listContactsIn(B.slug, platformToken)
    expect(contactsB.map((c) => c.email)).not.toContain(injected)
    expect(contactsB.map((c) => c.email)).toContain(B.contact)
  })

  test('tenant admin cannot read another tenant\'s users', async () => {
    const res = await fetch(`${BASE_URL}/t/${B.slug}/auth/admin/users`, {
      headers: { Authorization: `Bearer ${tokenA}` },
    })

    expect(res.status).toBe(403)
    expect((await res.json()).error_description).toBe('token tenant mismatch')
  })

  test('tenant admin cannot list tenants on the platform API', async () => {
    const res = await fetch(`${BASE_URL}/platform/admin/tenants`, {
      headers: { Authorization: `Bearer ${tokenA}` },
    })

    expect(res.status).toBe(403)
    const body = await res.json()
    expect(body.error).toBe('insufficient_scope')
    expect(body.error_description).toBe('platform admin required')
  })

  test('tenant admin cannot delete another tenant', async () => {
    const res = await fetch(`${BASE_URL}/platform/admin/tenants/${B.id}`, {
      method: 'DELETE',
      headers: { Authorization: `Bearer ${tokenA}` },
    })

    expect(res.status).toBe(403)

    // Tenant B is still alive and still has its data.
    const contactsB = await listContactsIn(B.slug, platformToken)
    expect(contactsB.map((c) => c.email)).toContain(B.contact)
  })

  test('tenant admin cannot export another tenant', async () => {
    const res = await fetch(`${BASE_URL}/platform/admin/tenants/${B.id}/export`, {
      headers: { Authorization: `Bearer ${tokenA}` },
    })

    expect(res.status).toBe(403)
    expect(await res.text()).not.toContain(B.email)
  })
})
