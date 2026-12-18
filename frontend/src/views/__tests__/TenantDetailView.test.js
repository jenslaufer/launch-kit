import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, RouterLinkStub } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import TenantDetailView from '../TenantDetailView.vue'
import PageHeader from '../../components/PageHeader.vue'
import EmptyState from '../../components/EmptyState.vue'
import { useToastStore } from '../../stores/toast.js'
import { testI18n } from '../../test/i18n.js'

vi.mock('vue-router', async (importOriginal) => ({
  ...(await importOriginal()),
  useRoute: () => ({ params: { id: 't1' }, meta: { titleKey: 'tenantDetail.title' } }),
}))
vi.mock('../../api/tenants.js', () => ({ getTenant: vi.fn(), updateTenant: vi.fn() }))

import { getTenant, updateTenant } from '../../api/tenants.js'

const STORED = {
  id: 't1', slug: 'acme', name: 'Acme', registration_enabled: false, created_at: '2026-01-01T00:00:00Z',
  smtp: { smtp_host: 'smtp.example.org', smtp_port: '587', smtp_user: 'u', smtp_from: 'mailer@example.org', smtp_from_name: 'Acme', smtp_rate_ms: 200 },
}

let wrapper

async function mountDetail(locale) {
  wrapper = mount(TenantDetailView, {
    global: {
      plugins: [createTestingPinia({ stubActions: false }), ...(locale ? [testI18n(locale)] : [])],
      stubs: { RouterLink: RouterLinkStub },
    },
    // Attached, so the submit button submits its form.
    attachTo: document.body,
  })
  await flushPromises()
  return wrapper
}

const saveButton = () => wrapper.findAll('button').find((b) => /save/i.test(b.text()))
const input = (label) => {
  const l = wrapper.findAll('label').find((x) => x.text().replace('*', '').trim() === label)
  return l && wrapper.find(`#${CSS.escape(l.attributes('for'))}`)
}

describe('TenantDetailView', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    getTenant.mockResolvedValue(structuredClone(STORED))
    updateTenant.mockResolvedValue(structuredClone(STORED))
  })
  afterEach(() => wrapper?.unmount())

  // #471: PUT /admin/tenants/{id} takes the smtp_-prefixed keys GET returns.
  it('sends the SMTP block with smtp_ keys', async () => {
    await mountDetail()
    await saveButton().trigger('click')
    await flushPromises()

    expect(updateTenant).toHaveBeenCalledWith('t1', {
      name: 'Acme',
      registration_enabled: false,
      smtp: {
        smtp_host: 'smtp.example.org',
        smtp_port: '587',
        smtp_user: 'u',
        smtp_from: 'mailer@example.org',
        smtp_from_name: 'Acme',
        smtp_rate_ms: 200,
      },
    })
    expect(useToastStore().add).toHaveBeenCalledWith('success', 'Tenant saved')
  })

  it('sends the password only after it was typed', async () => {
    await mountDetail()
    await input('Password').setValue('example-password')
    await saveButton().trigger('click')
    await flushPromises()
    expect(updateTenant.mock.calls[0][1].smtp.smtp_password).toBe('example-password')
    expect(input('Password').element.value).toBe('')

    await saveButton().trigger('click')
    await flushPromises()
    expect(updateTenant.mock.calls[1][1].smtp).not.toHaveProperty('smtp_password')
  })

  it('shows the backend error in a toast when saving fails', async () => {
    updateTenant.mockRejectedValue({ response: { data: { error_description: 'smtp_port must be a number' } } })
    await mountDetail()
    await saveButton().trigger('click')
    await flushPromises()
    expect(useToastStore().add).toHaveBeenCalledWith('error', 'smtp_port must be a number')
  })

  it('titles the page with the tenant name and links back to the list', async () => {
    await mountDetail()
    expect(wrapper.findComponent(PageHeader).props('title')).toBe('Acme')
    const back = wrapper.findAllComponents(RouterLinkStub).find((l) => l.props('to') === '/tenants')
    expect(back.text()).toBe('Tenants')
    expect(back.attributes('aria-label')).toBe('Back to Tenants')
  })

  it('groups the form by hairlines, without a card', async () => {
    await mountDetail()
    const sections = wrapper.findAll('section')
    expect(sections.map((s) => s.find('h2').text())).toEqual(['General', 'SMTP'])
    for (const s of sections) expect(s.classes()).toContain('border-t')
    expect(wrapper.html()).not.toMatch(/rounded-xl|shadow-sm|bg-white/)
  })

  it('shows slug and creation date read-only, the slug in mono', async () => {
    await mountDetail()
    const slug = wrapper.find('[data-testid="tenant-slug"]')
    expect(slug.text()).toBe('acme')
    expect(slug.classes()).toContain('font-mono')
    expect(wrapper.text()).toContain('Created')
    expect(wrapper.find('input[value="acme"]').exists()).toBe(false)
  })

  it('names every field', async () => {
    await mountDetail()
    for (const label of ['Name', 'Host', 'Port', 'User', 'Password', 'From', 'From Name', 'Rate (ms)']) {
      expect(input(label)?.exists(), label).toBe(true)
    }
    expect(wrapper.find('input[type="checkbox"]').attributes('aria-label')).toBe('Registration enabled')
  })

  it('shows "not found" with a link back when the id is unknown', async () => {
    getTenant.mockRejectedValue({ response: { status: 404 } })
    await mountDetail()
    const empty = wrapper.findComponent(EmptyState)
    expect(empty.props('title')).toBe('Tenant not found')
    expect(empty.findComponent(RouterLinkStub).props('to')).toBe('/tenants')
    expect(saveButton()).toBeUndefined()
  })

  it('shows an error with a retry when loading fails otherwise', async () => {
    getTenant.mockRejectedValueOnce({ response: { status: 500 } })
    await mountDetail()
    const alert = wrapper.find('[role="alert"]')
    expect(alert.text()).toContain('The tenant could not be loaded.')
    expect(saveButton()).toBeUndefined()
    await alert.findAll('button').find((b) => b.text() === 'Try again').trigger('click')
    await flushPromises()
    expect(getTenant).toHaveBeenCalledTimes(2)
    expect(input('Name').element.value).toBe('Acme')
  })

  it('speaks German', async () => {
    await mountDetail('de')
    expect(wrapper.findAll('section h2').map((h) => h.text())).toEqual(['Allgemein', 'SMTP'])
    expect(wrapper.find('button[type="submit"]').text()).toBe('Speichern')
  })
})
