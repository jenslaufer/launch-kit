import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, RouterLinkStub } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import TenantsView from '../TenantsView.vue'
import BaseModal from '../../components/BaseModal.vue'
import SidePanel from '../../components/SidePanel.vue'
import AdminTable from '../../components/AdminTable.vue'
import EmptyState from '../../components/EmptyState.vue'
import PageHeader from '../../components/PageHeader.vue'
import RowMenu from '../../components/RowMenu.vue'
import { useToastStore } from '../../stores/toast.js'
import { useTenantStore } from '../../stores/tenant.js'
import { testI18n } from '../../test/i18n.js'

vi.mock('../../api/tenants.js', () => ({
  getTenants: vi.fn(),
  deleteTenant: vi.fn(),
  exportTenant: vi.fn(),
  importTenant: vi.fn(),
}))

const mockConfirm = vi.fn()
vi.mock('../../composables/useConfirm.js', () => ({
  useConfirm: () => ({ confirm: mockConfirm }),
}))

vi.mock('vue-router', async (importOriginal) => ({
  ...(await importOriginal()),
  useRoute: () => ({ path: '/tenants', meta: { titleKey: 'nav.tenants' } }),
}))

import { getTenants, deleteTenant, exportTenant, importTenant } from '../../api/tenants.js'

const TENANTS = [
  { id: 't-1', slug: 'default', name: 'Default', created_at: '2026-01-05T10:00:00Z' },
  { id: 't-2', slug: 'acme', name: 'Acme GmbH', created_at: '2026-03-01T10:00:00Z' },
]

// Fake one-time values: the gate's secrets scan reads every commit.
const SECRET = 'lk_EXAMPLE_not_a_real_secret'
const IMPORTED = {
  tenant_id: 't-3',
  slug: 'beta',
  clients: [
    { name: 'Beta App', client_id: 'client-example-beta', client_secret: SECRET, redirect_uris: [] },
    { name: 'Beta SPA', client_id: 'client-example-spa', client_secret: '', redirect_uris: [] },
  ],
}

let wrapper

function mountTenants(locale) {
  wrapper = mount(TenantsView, {
    global: {
      plugins: [createTestingPinia({ createSpy: vi.fn }), ...(locale ? [testI18n(locale)] : [])],
      stubs: { Teleport: true, RouterLink: RouterLinkStub },
    },
    attachTo: document.body,
  })
  return wrapper
}

const rows = () => wrapper.findAll('tbody tr')
const rowOf = (slug) => rows().find((r) => r.text().includes(slug))
const modal = (title) => wrapper.findAllComponents(BaseModal).find((m) => m.props('title') === title)
const button = (scope, name) => scope.findAll('button').find((b) => b.text().trim() === name)

async function chooseFile(content) {
  const input = wrapper.find('input[type="file"]')
  const file = new File([content], 'beta.json', { type: 'application/json' })
  Object.defineProperty(input.element, 'files', { value: [file], configurable: true })
  await input.trigger('change')
}

async function importFile(content = JSON.stringify({ slug: 'beta', name: 'Beta' })) {
  await button(wrapper, 'Import Tenant').trigger('click')
  await chooseFile(content)
  await wrapper.find('[data-testid="import-form"]').trigger('submit')
  await flushPromises()
}

describe('TenantsView', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    getTenants.mockResolvedValue(structuredClone(TENANTS))
    mockConfirm.mockResolvedValue(true)
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
  })

  it('renders its own page header with the route title and the import action', async () => {
    mountTenants()
    await flushPromises()
    const header = wrapper.findComponent(PageHeader)
    expect(header.props('title')).toBe('Tenants')
    expect(header.find('[data-actions]').text()).toContain('Import Tenant')
  })

  it('lists the tenants with the name linking to the detail page', async () => {
    mountTenants()
    await flushPromises()
    expect(rows()).toHaveLength(2)
    const link = rowOf('acme').findComponent(RouterLinkStub)
    expect(link.props('to')).toBe('/tenants/t-2')
    expect(link.text()).toBe('Acme GmbH')
  })

  it('marks the cells for the phone layout: name as title, slug as meta, actions', async () => {
    mountTenants()
    await flushPromises()
    const row = rowOf('acme')
    expect(row.find('[data-phone="title"]').text()).toBe('Acme GmbH')
    expect(row.find('[data-phone="meta"]').text()).toBe('acme')
    expect(row.find('[data-phone="actions"]').exists()).toBe(true)
  })

  it('draws the table on tokens, without palette classes', async () => {
    mountTenants()
    await flushPromises()
    expect(wrapper.findComponent(AdminTable).exists()).toBe(true)
    expect(wrapper.html()).not.toMatch(/(?:bg|text|border)-(?:slate|blue|red|amber)-\d+/)
    expect(rowOf('acme').find('code').classes()).toContain('font-mono')
  })

  it('renders no create-tenant form: import stays the only way', async () => {
    mountTenants()
    await flushPromises()
    expect(wrapper.findComponent(SidePanel).exists()).toBe(false)
    expect(wrapper.text()).not.toMatch(/create tenant|new tenant/i)
  })

  describe('row actions', () => {
    it('names the inline buttons after the tenant and hides them where the row menu shows', async () => {
      mountTenants()
      await flushPromises()
      const row = rowOf('acme')
      expect(row.find('[data-testid="export-btn"]').attributes('aria-label')).toBe('Export Acme GmbH')
      expect(row.find('[data-testid="delete-btn"]').attributes('aria-label')).toBe('Delete Acme GmbH')
      const inline = row.find('[data-testid="export-btn"]').element.parentElement
      expect(inline.className).toContain('@max-3xl:hidden')
      expect(inline.className).toContain('[@media(hover:none)]:hidden')
    })

    it('offers export and delete in a row menu for phones', async () => {
      mountTenants()
      await flushPromises()
      const menu = rowOf('acme').findComponent(RowMenu)
      expect(menu.props('label')).toBe('Actions for Acme GmbH')
      const items = menu.props('items')
      expect(items.map((i) => i.label)).toEqual(['Export', 'Delete'])
      expect(items[1].danger).toBe(true)
    })

    it('exports the tenant as a JSON download named after the slug', async () => {
      exportTenant.mockResolvedValue({ slug: 'acme', name: 'Acme GmbH' })
      const createObjectURL = vi.fn(() => 'blob:example')
      const revokeObjectURL = vi.fn()
      vi.stubGlobal('URL', Object.assign(URL, { createObjectURL, revokeObjectURL }))
      const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function () {
        expect(this.download).toBe('acme.json')
      })
      mountTenants()
      await flushPromises()
      await rowOf('acme').find('[data-testid="export-btn"]').trigger('click')
      await flushPromises()
      expect(exportTenant).toHaveBeenCalledWith('t-2')
      expect(click).toHaveBeenCalledTimes(1)
      expect(revokeObjectURL).toHaveBeenCalledWith('blob:example')
      click.mockRestore()
      vi.unstubAllGlobals()
    })

    it('the row menu export item exports too', async () => {
      exportTenant.mockRejectedValue(new Error('down'))
      mountTenants()
      await flushPromises()
      rowOf('acme').findComponent(RowMenu).props('items')[0].onSelect()
      await flushPromises()
      expect(exportTenant).toHaveBeenCalledWith('t-2')
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to export tenant')
    })

    it('deletes after confirmation, drops the row and reloads the tenant switcher', async () => {
      deleteTenant.mockResolvedValue()
      mountTenants()
      await flushPromises()
      await rowOf('acme').find('[data-testid="delete-btn"]').trigger('click')
      await flushPromises()
      expect(mockConfirm).toHaveBeenCalledWith(expect.objectContaining({ title: 'Delete "Acme GmbH"?' }))
      expect(deleteTenant).toHaveBeenCalledWith('t-2')
      expect(rowOf('acme')).toBeUndefined()
      expect(useTenantStore().loadTenants).toHaveBeenCalled()
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Tenant deleted')
    })

    it('keeps the tenant when the confirmation is cancelled', async () => {
      mockConfirm.mockResolvedValue(false)
      mountTenants()
      await flushPromises()
      rowOf('acme').findComponent(RowMenu).props('items')[1].onSelect()
      await flushPromises()
      expect(deleteTenant).not.toHaveBeenCalled()
      expect(rowOf('acme')).toBeDefined()
    })
  })

  describe('loading, empty and error', () => {
    it('shows the skeleton while loading', () => {
      getTenants.mockReturnValue(new Promise(() => {}))
      mountTenants()
      expect(wrapper.findComponent(AdminTable).props('loading')).toBe(true)
    })

    it('shows an empty state with the import action, and no table, when there is no tenant', async () => {
      getTenants.mockResolvedValue([])
      mountTenants()
      await flushPromises()
      const empty = wrapper.findComponent(EmptyState)
      expect(empty.props('title')).toBe('No tenants yet')
      expect(empty.find('[data-action]').text()).toContain('Import Tenant')
      expect(wrapper.findComponent(AdminTable).exists()).toBe(false)
    })

    it('shows an error with a retry when the list fails to load, not the empty state', async () => {
      getTenants.mockRejectedValueOnce(new Error('down'))
      mountTenants()
      await flushPromises()
      const alert = wrapper.find('[role="alert"]')
      expect(alert.text()).toContain('Tenants could not be loaded.')
      expect(wrapper.findComponent(EmptyState).exists()).toBe(false)
      expect(wrapper.findComponent(AdminTable).exists()).toBe(false)

      await button(alert, 'Try again').trigger('click')
      await flushPromises()
      expect(getTenants).toHaveBeenCalledTimes(2)
      expect(wrapper.find('[role="alert"]').exists()).toBe(false)
      expect(rows()).toHaveLength(2)
    })
  })

  describe('import', () => {
    it('opens a dialog with a required JSON file field', async () => {
      mountTenants()
      await flushPromises()
      await button(wrapper, 'Import Tenant').trigger('click')
      expect(modal('Import Tenant').props('show')).toBe(true)
      expect(modal('Import Tenant').props('persistent')).toBe(false)
      const input = wrapper.find('input[type="file"]')
      expect(input.attributes('accept')).toBe('.json')
      expect(input.attributes('required')).toBeDefined()
      expect(wrapper.find(`label[for="${input.attributes('id')}"]`).text()).toContain('Tenant file')
    })

    it('sends the parsed file, reloads the list and the switcher, and closes the dialog', async () => {
      importTenant.mockResolvedValue({ tenant_id: 't-3', slug: 'beta' })
      mountTenants()
      await flushPromises()
      getTenants.mockResolvedValue([...structuredClone(TENANTS), { id: 't-3', slug: 'beta', name: 'Beta', created_at: null }])
      await importFile()
      expect(importTenant).toHaveBeenCalledWith({ slug: 'beta', name: 'Beta' })
      expect(rowOf('beta')).toBeDefined()
      expect(useTenantStore().loadTenants).toHaveBeenCalled()
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Tenant "beta" imported')
      expect(modal('Import Tenant').props('show')).toBe(false)
      expect(modal('Client Secrets').props('show')).toBe(false)
    })

    it('keeps the dialog open and sends nothing when the file is no JSON', async () => {
      mountTenants()
      await flushPromises()
      await importFile('not json')
      expect(importTenant).not.toHaveBeenCalled()
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to import tenant')
      expect(modal('Import Tenant').props('show')).toBe(true)
    })

    it('shows the backend error and keeps the dialog open when the import fails', async () => {
      importTenant.mockRejectedValue({ response: { data: { error_description: 'slug already exists' } } })
      mountTenants()
      await flushPromises()
      await importFile()
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'slug already exists')
      expect(modal('Import Tenant').props('show')).toBe(true)
    })
  })

  describe('one-time client secrets', () => {
    beforeEach(() => importTenant.mockResolvedValue(structuredClone(IMPORTED)))

    it('shows the clients with a secret in a persistent dialog', async () => {
      mountTenants()
      await flushPromises()
      await importFile()
      const dialog = modal('Client Secrets')
      expect(dialog.props('show')).toBe(true)
      expect(dialog.props('persistent')).toBe(true)
      expect(dialog.text()).toContain('client-example-beta')
      expect(dialog.text()).toContain(SECRET)
      // Only clients that got a secret are listed.
      expect(dialog.text()).not.toContain('client-example-spa')
      expect(dialog.text()).toContain("Save these — they won't be shown again")
    })

    it('stays open on Esc and on a click outside, and has no close button', async () => {
      mountTenants()
      await flushPromises()
      await importFile()
      const dialog = modal('Client Secrets')
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
      await dialog.find('.fixed.inset-0').trigger('click')
      await flushPromises()
      expect(dialog.props('show')).toBe(true)
      expect(dialog.find('[aria-label="Close"]').exists()).toBe(false)
      expect(dialog.text()).toContain(SECRET)
    })

    it('closes through its own button and clears the secrets from component state', async () => {
      mountTenants()
      await flushPromises()
      await importFile()
      await button(modal('Client Secrets'), 'Done').trigger('click')
      await flushPromises()
      expect(modal('Client Secrets').props('show')).toBe(false)
      expect(wrapper.vm.secrets).toBeNull()
      expect(document.body.innerHTML).not.toContain(SECRET)
    })

    it('never puts a secret into a toast or the console', async () => {
      const log = vi.spyOn(console, 'log')
      const info = vi.spyOn(console, 'info')
      mountTenants()
      await flushPromises()
      await importFile()
      const toasts = JSON.stringify(useToastStore().add.mock.calls)
      expect(toasts).not.toContain(SECRET)
      expect(JSON.stringify([...log.mock.calls, ...info.mock.calls])).not.toContain(SECRET)
      log.mockRestore()
      info.mockRestore()
    })

    it('still shows the secrets when the list fails to reload after the import', async () => {
      mountTenants()
      await flushPromises()
      getTenants.mockRejectedValue(new Error('down'))
      await importFile()
      expect(modal('Client Secrets').props('show')).toBe(true)
      expect(modal('Client Secrets').text()).toContain(SECRET)
      expect(wrapper.find('[role="alert"]').text()).toContain('Tenants could not be loaded.')
    })
  })

  it('speaks German', async () => {
    mountTenants('de')
    await flushPromises()
    expect(wrapper.findComponent(PageHeader).props('title')).toBe('Mandanten')
    expect(wrapper.text()).toContain('Mandant importieren')
    expect(wrapper.text()).not.toMatch(/Tenant/)
    expect(wrapper.findAll('th').map((th) => th.text())).toEqual(['Name', 'Slug', 'Angelegt', ''])
  })
})
