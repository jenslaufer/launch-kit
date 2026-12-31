import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import ClientsView from '../ClientsView.vue'
import SidePanel from '../../components/SidePanel.vue'
import AdminTable from '../../components/AdminTable.vue'
import EmptyState from '../../components/EmptyState.vue'
import PageHeader from '../../components/PageHeader.vue'
import RowMenu from '../../components/RowMenu.vue'
import Chip from '../../components/Chip.vue'
import { useToastStore } from '../../stores/toast.js'
import { useTenantStore } from '../../stores/tenant.js'
import { testI18n } from '../../test/i18n.js'

vi.mock('../../api/clients.js', () => ({
  getClients: vi.fn(),
  createClient: vi.fn(),
  updateClient: vi.fn(),
  deleteClient: vi.fn(),
  rotateClientSecret: vi.fn(),
}))

const mockConfirm = vi.fn().mockResolvedValue(true)

vi.mock('../../composables/useConfirm.js', () => ({
  useConfirm: () => ({
    confirm: mockConfirm,
  }),
}))

vi.mock('vue-router', async (importOriginal) => ({
  ...(await importOriginal()),
  useRoute: () => ({ path: '/clients', meta: { titleKey: 'nav.clients' } }),
}))

import { getClients, createClient, updateClient, deleteClient, rotateClientSecret } from '../../api/clients.js'

const CLIENTS = [
  {
    client_id: 'client-abc-123',
    name: 'My App',
    redirect_uris: ['https://myapp.com/callback'],
    post_logout_redirect_uris: ['https://myapp.com/bye'],
    created_at: '2024-01-01T00:00:00Z',
  },
  {
    client_id: 'client-def-456',
    name: 'Other App',
    redirect_uris: ['https://other.com/callback'],
    created_at: '2024-02-01T00:00:00Z',
  },
]

const CREATED_CLIENT = {
  client_id: 'new-client-id',
  name: 'New App',
  client_secret: 'super-secret-value',
  redirect_uris: ['https://newapp.com/callback'],
  created_at: '2024-03-01T00:00:00Z',
}

const attachTo = document.createElement('div')
document.body.appendChild(attachTo)

// fieldByLabel finds a modal field by its visible label (the modal teleports
// into document.body).
function fieldByLabel(text) {
  const label = Array.from(document.querySelectorAll('label')).find((l) =>
    l.textContent.includes(text),
  )
  return label && document.getElementById(label.htmlFor)
}

function setField(el, value) {
  el.value = value
  el.dispatchEvent(new Event('input'))
}

const PLATFORM_TENANTS = [
  { id: 'tid-platform', slug: 'platform' },
  { id: 'tid-acme', slug: 'acme' },
]

function mountClients(tenant = {}, locale) {
  return mount(ClientsView, {
    attachTo,
    global: {
      plugins: [createTestingPinia({ createSpy: vi.fn, initialState: { tenant } }), ...(locale ? [testI18n(locale)] : [])],
    },
  })
}

// mountInPlatformTenant mounts as a platform admin with the platform tenant selected.
function mountInPlatformTenant() {
  return mountClients({
    tenants: PLATFORM_TENANTS,
    selectedSlug: 'platform',
    platformTenantId: 'tid-platform',
    isPlatformAdmin: true,
  })
}

function toggle(label) {
  return document.querySelector(`input[type="checkbox"][aria-label="${label}"]`)
}

function setToggle(el, checked) {
  el.checked = checked
  el.dispatchEvent(new Event('change'))
}

function rowOf(wrapper, name) {
  return wrapper.findAll('tbody tr').find((r) => r.text().includes(name))
}

async function openCreateModal(wrapper) {
  const btn = wrapper.findAll('button').find((b) => b.text().includes('New Client'))
  await btn.trigger('click')
  setField(fieldByLabel('Application Name'), 'New App')
  setField(fieldByLabel('Redirect URIs'), 'https://newapp.com/callback')
}

async function submitModal() {
  document.querySelector('form').dispatchEvent(new Event('submit'))
  await flushPromises()
}

describe('ClientsView', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    // A copy: the view pushes created clients into the array it was given.
    getClients.mockResolvedValue(CLIENTS.map((c) => ({ ...c })))
    mockConfirm.mockResolvedValue(true)
    // Reset clipboard mock
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: vi.fn().mockResolvedValue(undefined) },
      writable: true,
      configurable: true,
    })
  })

  it('renders client list from API', async () => {
    const wrapper = mountClients()
    await flushPromises()

    expect(wrapper.text()).toContain('My App')
    expect(wrapper.text()).toContain('Other App')
    wrapper.unmount()
  })

  it('"New Client" button opens modal', async () => {
    const wrapper = mountClients()
    await flushPromises()

    const newClientBtn = wrapper.findAll('button').find((b) => b.text().includes('New Client'))
    await newClientBtn.trigger('click')

    // Modal title should appear in body
    expect(document.body.textContent).toContain('New OAuth2 Client')
    wrapper.unmount()
  })

  it('creating client shows secret alert', async () => {
    createClient.mockResolvedValue(CREATED_CLIENT)

    const wrapper = mountClients()
    await flushPromises()

    // Open modal
    const newClientBtn = wrapper.findAll('button').find((b) => b.text().includes('New Client'))
    await newClientBtn.trigger('click')

    // Fill form — find inputs in modal
    const modalInputs = document.querySelectorAll('input')
    const nameInput = Array.from(modalInputs).find(
      (el) => el.placeholder === 'My App' || el.getAttribute('placeholder') === 'My App',
    )
    if (nameInput) {
      nameInput.value = 'New App'
      nameInput.dispatchEvent(new Event('input'))
    }

    const textarea = document.querySelector('textarea')
    if (textarea) {
      textarea.value = 'https://newapp.com/callback'
      textarea.dispatchEvent(new Event('input'))
    }

    // Submit form
    const form = document.querySelector('form')
    form.dispatchEvent(new Event('submit'))
    await flushPromises()

    // Secret alert should now be visible
    expect(wrapper.text()).toContain('super-secret-value')
    wrapper.unmount()
  })

  it('copy button copies secret to clipboard', async () => {
    createClient.mockResolvedValue(CREATED_CLIENT)

    const wrapper = mountClients()
    await flushPromises()

    // Trigger create flow to show secret
    const newClientBtn = wrapper.findAll('button').find((b) => b.text().includes('New Client'))
    await newClientBtn.trigger('click')

    const form = document.querySelector('form')
    form.dispatchEvent(new Event('submit'))
    await flushPromises()

    // Find copy button by its title attribute
    const copyBtn = wrapper.find('button[title="Copy to clipboard"]')
    await copyBtn.trigger('click')
    await flushPromises()

    expect(navigator.clipboard.writeText).toHaveBeenCalledWith('super-secret-value')
    wrapper.unmount()
  })

  it('delete button shows confirm dialog', async () => {
    deleteClient.mockResolvedValue()

    const wrapper = mountClients()
    await flushPromises()

    const deleteButtons = wrapper.findAll('[data-testid="delete-btn"]')
    await deleteButtons[0].trigger('click')
    await flushPromises()

    expect(mockConfirm).toHaveBeenCalledWith(
      expect.objectContaining({ title: expect.stringContaining('My App') }),
    )
    wrapper.unmount()
  })

  it('removes client from list after confirmed delete', async () => {
    deleteClient.mockResolvedValue()

    const wrapper = mountClients()
    await flushPromises()

    const deleteButtons = wrapper.findAll('[data-testid="delete-btn"]')
    await deleteButtons[0].trigger('click')
    await flushPromises()

    expect(wrapper.text()).not.toContain('My App')
    expect(wrapper.text()).toContain('Other App')
    wrapper.unmount()
  })

  describe('post-logout URIs in the table', () => {
    function postLogoutLine(wrapper, name) {
      return rowOf(wrapper, name).find('[data-testid="post-logout-uris"]')
    }

    it('lists each post-logout URI below the redirect URIs, labelled', async () => {
      getClients.mockResolvedValue([
        { ...CLIENTS[0], post_logout_redirect_uris: ['https://myapp.com/bye', 'https://myapp.com/out'] },
      ])
      const wrapper = mountClients()
      await flushPromises()

      const line = postLogoutLine(wrapper, 'My App')
      expect(line.text()).toContain('Post-logout:')
      const uris = line.findAll('[data-testid="post-logout-uri"]').map((s) => s.text())
      expect(uris).toEqual(['https://myapp.com/bye', 'https://myapp.com/out'])
      // Same cell as the redirect URIs, no new column.
      expect(line.element.closest('td').textContent).toContain('https://myapp.com/callback')
      expect(wrapper.findAll('thead th')).toHaveLength(6)
      wrapper.unmount()
    })

    it('shows a dash for an empty list', async () => {
      getClients.mockResolvedValue([{ ...CLIENTS[0], post_logout_redirect_uris: [] }])
      const wrapper = mountClients()
      await flushPromises()

      const line = postLogoutLine(wrapper, 'My App')
      expect(line.text().replace(/\s+/g, ' ')).toBe('Post-logout: —')
      expect(line.findAll('[data-testid="post-logout-uri"]')).toHaveLength(0)
      wrapper.unmount()
    })

    it('shows a dash when the field is missing', async () => {
      const wrapper = mountClients()
      await flushPromises()

      expect(postLogoutLine(wrapper, 'Other App').text().replace(/\s+/g, ' ')).toBe('Post-logout: —')
      wrapper.unmount()
    })

    it('wraps long URIs instead of widening the page', async () => {
      const wrapper = mountClients()
      await flushPromises()

      expect(postLogoutLine(wrapper, 'My App').element.closest('td').className).toContain('break-all')
      wrapper.unmount()
    })

    it('keeps the Post-logout label on one line', async () => {
      const wrapper = mountClients()
      await flushPromises()

      const label = postLogoutLine(wrapper, 'My App').findAll('span').find((s) => s.text() === 'Post-logout:')
      expect(label.classes()).toContain('whitespace-nowrap')
      wrapper.unmount()
    })

    it('shows an added post-logout URI after an edit, without reload', async () => {
      updateClient.mockResolvedValue({
        ...CLIENTS[1],
        post_logout_redirect_uris: ['https://other.com/bye'],
      })
      const wrapper = mountClients()
      await flushPromises()

      await rowOf(wrapper, 'Other App').find('[data-testid="edit-btn"]').trigger('click')
      setField(fieldByLabel('Post-logout redirect URIs'), 'https://other.com/bye')
      await submitModal()

      const uris = postLogoutLine(wrapper, 'Other App').findAll('[data-testid="post-logout-uri"]')
      expect(uris.map((s) => s.text())).toEqual(['https://other.com/bye'])
      expect(getClients).toHaveBeenCalledTimes(1)
      wrapper.unmount()
    })

    it('shows the dash after an edit removes the last post-logout URI', async () => {
      updateClient.mockResolvedValue({ ...CLIENTS[0], post_logout_redirect_uris: [] })
      const wrapper = mountClients()
      await flushPromises()

      await rowOf(wrapper, 'My App').find('[data-testid="edit-btn"]').trigger('click')
      setField(fieldByLabel('Post-logout redirect URIs'), '')
      await submitModal()

      expect(postLogoutLine(wrapper, 'My App').text().replace(/\s+/g, ' ')).toBe('Post-logout: —')
      wrapper.unmount()
    })
  })

  it('edit modal shows and saves the post-logout redirect URIs', async () => {
    updateClient.mockResolvedValue({
      ...CLIENTS[0],
      post_logout_redirect_uris: ['https://myapp.com/bye', 'https://myapp.com/signed-out'],
    })
    const wrapper = mountClients()
    await flushPromises()

    const editButtons = wrapper.findAll('[data-testid="edit-btn"]')
    await editButtons[0].trigger('click')

    const field = fieldByLabel('Post-logout redirect URIs')
    expect(field.value).toBe('https://myapp.com/bye')
    setField(field, 'https://myapp.com/bye\n  https://myapp.com/signed-out \n\n')
    document.querySelector('form').dispatchEvent(new Event('submit'))
    await flushPromises()

    expect(updateClient).toHaveBeenCalledWith('client-abc-123', {
      name: 'My App',
      redirect_uris: ['https://myapp.com/callback'],
      post_logout_redirect_uris: ['https://myapp.com/bye', 'https://myapp.com/signed-out'],
    })
    wrapper.unmount()
  })

  it('edit modal clears the post-logout redirect URIs when emptied', async () => {
    updateClient.mockResolvedValue({ ...CLIENTS[0], post_logout_redirect_uris: [] })
    const wrapper = mountClients()
    await flushPromises()

    const editButtons = wrapper.findAll('[data-testid="edit-btn"]')
    await editButtons[0].trigger('click')
    setField(fieldByLabel('Post-logout redirect URIs'), '')
    document.querySelector('form').dispatchEvent(new Event('submit'))
    await flushPromises()

    expect(updateClient.mock.calls[0][1].post_logout_redirect_uris).toEqual([])
    wrapper.unmount()
  })

  it('edit modal of a client without post-logout URIs starts empty', async () => {
    const wrapper = mountClients()
    await flushPromises()

    const editButtons = wrapper.findAll('[data-testid="edit-btn"]')
    await editButtons[1].trigger('click')
    expect(fieldByLabel('Post-logout redirect URIs').value).toBe('')
    wrapper.unmount()
  })

  it('create sends the post-logout redirect URIs', async () => {
    createClient.mockResolvedValue(CREATED_CLIENT)
    const wrapper = mountClients()
    await flushPromises()

    const newClientBtn = wrapper.findAll('button').find((b) => b.text().includes('New Client'))
    await newClientBtn.trigger('click')
    setField(fieldByLabel('Application Name'), 'New App')
    setField(fieldByLabel('Redirect URIs'), 'https://newapp.com/callback')
    setField(fieldByLabel('Post-logout redirect URIs'), 'https://newapp.com/bye')
    document.querySelector('form').dispatchEvent(new Event('submit'))
    await flushPromises()

    expect(createClient).toHaveBeenCalledWith({
      name: 'New App',
      redirect_uris: ['https://newapp.com/callback'],
      post_logout_redirect_uris: ['https://newapp.com/bye'],
    })
    wrapper.unmount()
  })

  describe('API key scopes (launch-kit#50)', () => {
    const SHOP = { client_id: 'shop-1', name: 'Shop', redirect_uris: ['https://shop.example/cb'], api_key_scopes: ['orders:read', 'orders:write'], created_at: '2024-01-01T00:00:00Z' }
    const PLAIN = { ...SHOP, client_id: 'plain-1', name: 'Plain', api_key_scopes: [] }

    async function editFirst(...clients) {
      getClients.mockResolvedValue(clients)
      const wrapper = mountClients()
      await flushPromises()
      await wrapper.find('[data-testid="edit-btn"]').trigger('click')
      return wrapper
    }

    it('marks only clients that offer keys', async () => {
      const wrapper = await editFirst(SHOP, PLAIN)
      expect(rowOf(wrapper, 'Shop').text()).toContain('API keys')
      expect(rowOf(wrapper, 'Plain').text()).not.toContain('API keys')
      wrapper.unmount()
    })

    it('shows the scopes one per line and saves a change', async () => {
      updateClient.mockResolvedValue({ ...SHOP, api_key_scopes: ['orders:read', 'stock:read'] })
      const wrapper = await editFirst(SHOP)
      expect(fieldByLabel('API key scopes').value).toBe('orders:read\norders:write')
      setField(fieldByLabel('API key scopes'), 'orders:read\n\n stock:read ')
      await submitModal()
      expect(updateClient.mock.calls.at(-1)[1].api_key_scopes).toEqual(['orders:read', 'stock:read'])
      wrapper.unmount()
    })

    it('clears the scopes when emptied, and leaves them out when unchanged', async () => {
      updateClient.mockResolvedValue({ ...SHOP, api_key_scopes: [] })
      let wrapper = await editFirst(SHOP)
      setField(fieldByLabel('API key scopes'), '')
      await submitModal()
      expect(updateClient.mock.calls.at(-1)[1].api_key_scopes).toEqual([])
      wrapper.unmount()

      wrapper = await editFirst(SHOP)
      await submitModal()
      expect(updateClient.mock.calls.at(-1)[1]).not.toHaveProperty('api_key_scopes')
      wrapper.unmount()
    })

    it('creates a client with scopes', async () => {
      createClient.mockResolvedValue(CREATED_CLIENT)
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      setField(fieldByLabel('API key scopes'), 'orders:read')
      await submitModal()
      expect(createClient.mock.calls.at(-1)[0].api_key_scopes).toEqual(['orders:read'])
      wrapper.unmount()
    })

    it('offers and sends no scopes for a public client', async () => {
      updateClient.mockResolvedValue({ ...SHOP, public: true, api_key_scopes: [] })
      const wrapper = await editFirst(SHOP)
      setToggle(toggle('App can keep a secret'), false)
      await flushPromises()
      expect(document.body.textContent).not.toContain('API key scopes')
      await submitModal()
      expect(updateClient.mock.calls.at(-1)[1]).toMatchObject({ public: true })
      expect(updateClient.mock.calls.at(-1)[1]).not.toHaveProperty('api_key_scopes')
      wrapper.unmount()
    })
  })

  it('shows skeleton loading state before data arrives', () => {
    getClients.mockReturnValue(new Promise(() => {}))
    const wrapper = mountClients()

    expect(wrapper.find('.animate-pulse').exists()).toBe(true)
    wrapper.unmount()
  })

  describe('client type (#363)', () => {
    const TYPED = [
      { client_id: 'pub-1', name: 'SPA', redirect_uris: [], public: true, can_create_tenants: false },
      { client_id: 'conf-1', name: 'Backend', redirect_uris: [], public: false },
      { client_id: 'svc-1', name: 'Provisioner', redirect_uris: [], public: false, can_create_tenants: true },
      { client_id: 'bare-1', name: 'Legacy', redirect_uris: [] },
    ]

    beforeEach(() => {
      getClients.mockResolvedValue(TYPED.map((c) => ({ ...c })))
    })

    it('has a Type column header', async () => {
      const wrapper = mountClients()
      await flushPromises()
      expect(wrapper.findAll('th').map((th) => th.text())).toContain('Type')
      wrapper.unmount()
    })

    it('shows Public for a public client', async () => {
      const wrapper = mountClients()
      await flushPromises()
      expect(rowOf(wrapper, 'SPA').text()).toContain('Public')
      expect(rowOf(wrapper, 'SPA').text()).not.toContain('Confidential')
      wrapper.unmount()
    })

    it('shows Confidential when public is false or absent', async () => {
      const wrapper = mountClients()
      await flushPromises()
      expect(rowOf(wrapper, 'Backend').text()).toContain('Confidential')
      expect(rowOf(wrapper, 'Legacy').text()).toContain('Confidential')
      wrapper.unmount()
    })

    it('shows the Can create tenants badge only when the capability is set', async () => {
      const wrapper = mountClients()
      await flushPromises()
      expect(rowOf(wrapper, 'Provisioner').text()).toContain('Confidential')
      expect(rowOf(wrapper, 'Provisioner').text()).toContain('Can create tenants')
      for (const name of ['SPA', 'Backend', 'Legacy']) {
        expect(rowOf(wrapper, name).text()).not.toContain('Can create tenants')
      }
      wrapper.unmount()
    })

    it('renders a skeleton cell for every column, Type included', () => {
      getClients.mockReturnValue(new Promise(() => {}))
      const wrapper = mountClients()
      // Client ID, Name, Type, Redirect URIs, Created — the actions column has no bar.
      expect(wrapper.find('tbody tr').findAll('.animate-pulse')).toHaveLength(5)
      wrapper.unmount()
    })

    it('types a freshly created confidential client without reload', async () => {
      createClient.mockResolvedValue(CREATED_CLIENT)
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      await submitModal()
      expect(rowOf(wrapper, 'New App').text()).toContain('Confidential')
      expect(rowOf(wrapper, 'New App').text()).not.toContain('Can create tenants')
      wrapper.unmount()
    })

    it('types a freshly created public client without reload', async () => {
      createClient.mockResolvedValue({ client_id: 'new-pub', name: 'New App', redirect_uris: [], public: true })
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      setToggle(toggle('App can keep a secret'), false)
      await submitModal()
      expect(rowOf(wrapper, 'New App').text()).toContain('Public')
      wrapper.unmount()
    })

    it('badges a freshly created client from the response flag', async () => {
      createClient.mockResolvedValue({ ...CREATED_CLIENT, can_create_tenants: true })
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      await submitModal()
      expect(createClient.mock.calls[0][0]).not.toHaveProperty('can_create_tenants')
      expect(rowOf(wrapper, 'New App').text()).toContain('Can create tenants')
      wrapper.unmount()
    })

    it('shows no badge when the response flag is false although the request set it', async () => {
      createClient.mockResolvedValue({ ...CREATED_CLIENT, can_create_tenants: false })
      const wrapper = mountInPlatformTenant()
      await flushPromises()
      await openCreateModal(wrapper)
      setToggle(toggle('Can create tenants'), true)
      await submitModal()
      expect(createClient.mock.calls[0][0].can_create_tenants).toBe(true)
      expect(rowOf(wrapper, 'New App').text()).not.toContain('Can create tenants')
      wrapper.unmount()
    })

    it('pushes the create response without the one-time secret', async () => {
      const created = { ...CREATED_CLIENT, public: false, can_create_tenants: false, post_logout_redirect_uris: [] }
      createClient.mockResolvedValue(created)
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      await submitModal()
      const { client_secret: _, ...listed } = created
      expect(wrapper.vm.clients.at(-1)).toEqual(listed)
      wrapper.unmount()
    })
  })

  // #377: the secret is shown once in the banner; the list must not keep it.
  describe('one-time secret stays out of the list (#377)', () => {
    it('a confidential create keeps the secret only in the banner', async () => {
      createClient.mockResolvedValue(CREATED_CLIENT)
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      await submitModal()
      const row = wrapper.vm.clients.at(-1)
      expect(row.client_id).toBe(CREATED_CLIENT.client_id)
      expect(row).not.toHaveProperty('client_secret')
      expect(JSON.stringify(wrapper.vm.clients)).not.toContain(CREATED_CLIENT.client_secret)
      expect(wrapper.text()).toContain(CREATED_CLIENT.client_secret)
      wrapper.unmount()
    })

    it('a public create lists the client and shows no banner', async () => {
      const { client_secret: _, ...publicClient } = { ...CREATED_CLIENT, public: true }
      createClient.mockResolvedValue(publicClient)
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      setToggle(toggle('App can keep a secret'), false)
      await submitModal()
      expect(wrapper.vm.clients.at(-1)).toEqual(publicClient)
      expect(wrapper.text()).not.toContain('copy now')
      wrapper.unmount()
    })
  })

  describe('missing secret (#367)', () => {
    const MISSING = 'Client created but no secret was returned — delete and recreate it'

    it('toasts an error when a confidential create returns no secret', async () => {
      const { client_secret: _, ...noSecret } = CREATED_CLIENT
      createClient.mockResolvedValue(noSecret)
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      await submitModal()
      expect(useToastStore().add).toHaveBeenCalledWith('error', MISSING)
      expect(wrapper.text()).not.toContain('Client secret — copy now')
      wrapper.unmount()
    })

    it('toasts an error when a confidential create returns an empty secret', async () => {
      createClient.mockResolvedValue({ ...CREATED_CLIENT, client_secret: '' })
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      await submitModal()
      expect(useToastStore().add).toHaveBeenCalledWith('error', MISSING)
      wrapper.unmount()
    })

    it('shows the banner and no error toast when the secret is present', async () => {
      createClient.mockResolvedValue(CREATED_CLIENT)
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      await submitModal()
      expect(wrapper.text()).toContain('Client secret — copy now')
      expect(wrapper.text()).toContain(`Client: ${CREATED_CLIENT.name}`)
      expect(useToastStore().add).not.toHaveBeenCalledWith('error', MISSING)
      wrapper.unmount()
    })

    it('a public create shows neither banner nor error toast', async () => {
      createClient.mockResolvedValue({ client_id: 'new-pub', name: 'New App', redirect_uris: [], public: true })
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      setToggle(toggle('App can keep a secret'), false)
      await submitModal()
      expect(wrapper.text()).not.toContain('Client secret — copy now')
      expect(useToastStore().add).not.toHaveBeenCalledWith('error', MISSING)
      wrapper.unmount()
    })

    it('a failed create shows no missing-secret toast', async () => {
      createClient.mockRejectedValue(new Error('boom'))
      const wrapper = mountClients()
      await flushPromises()
      const rows = wrapper.findAll('tbody tr').length
      await openCreateModal(wrapper)
      await submitModal()
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to create client')
      expect(useToastStore().add).not.toHaveBeenCalledWith('error', MISSING)
      expect(wrapper.findAll('tbody tr')).toHaveLength(rows)
      wrapper.unmount()
    })
  })

  describe('rejected create (#369)', () => {
    it('adds no row, shows no banner and keeps the modal open', async () => {
      createClient.mockRejectedValue({
        response: { status: 400, data: { error: 'invalid_request', error_description: 'invalid redirect_uri: x' } },
      })
      const wrapper = mountClients()
      await flushPromises()
      const rows = wrapper.findAll('tbody tr').length
      await openCreateModal(wrapper)
      await submitModal()
      expect(wrapper.findAll('tbody tr')).toHaveLength(rows)
      expect(rowOf(wrapper, 'New App')).toBeUndefined()
      expect(wrapper.text()).not.toContain('Client secret — copy now')
      expect(document.body.textContent).toContain('New OAuth2 Client')
      expect(fieldByLabel('Application Name').value).toBe('New App')
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'invalid redirect_uri: x')
      wrapper.unmount()
    })

    it('keeps the banner of an earlier create when a later create fails', async () => {
      createClient.mockResolvedValueOnce(CREATED_CLIENT)
      createClient.mockRejectedValueOnce(new Error('boom'))
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      await submitModal()
      await openCreateModal(wrapper)
      await submitModal()
      expect(wrapper.text()).toContain('super-secret-value')
      expect(wrapper.findAll('tbody tr').filter((r) => r.text().includes('New App'))).toHaveLength(1)
      wrapper.unmount()
    })
  })

  describe('tenant list failed to load (#369)', () => {
    const NOTICE = 'Tenant list failed to load'

    function mountWithLoadError(extra = {}) {
      return mountClients({ selectedSlug: 'default', platformTenantId: 'tid-platform', loadError: true, ...extra })
    }

    it('shows a notice instead of the capability toggle and never sends the flag', async () => {
      createClient.mockResolvedValue(CREATED_CLIENT)
      const wrapper = mountWithLoadError()
      await flushPromises()
      await openCreateModal(wrapper)
      expect(document.body.textContent).toContain(NOTICE)
      expect(toggle('Can create tenants')).toBeNull()
      await submitModal()
      expect(createClient.mock.calls[0][0]).not.toHaveProperty('can_create_tenants')
      wrapper.unmount()
    })

    it('hides the notice for a public client', async () => {
      const wrapper = mountWithLoadError()
      await flushPromises()
      await openCreateModal(wrapper)
      setToggle(toggle('App can keep a secret'), false)
      await flushPromises()
      expect(document.body.textContent).not.toContain(NOTICE)
      wrapper.unmount()
    })

    it('shows the notice in the edit modal of a confidential client only', async () => {
      getClients.mockResolvedValue([
        { client_id: 'conf-1', name: 'Backend', redirect_uris: [], public: false },
        { client_id: 'pub-1', name: 'SPA', redirect_uris: [], public: true },
      ])
      const wrapper = mountWithLoadError()
      await flushPromises()
      await rowOf(wrapper, 'Backend').find('[data-testid="edit-btn"]').trigger('click')
      expect(document.body.textContent).toContain(NOTICE)
      expect(toggle('Can create tenants')).toBeNull()
      await rowOf(wrapper, 'SPA').find('[data-testid="edit-btn"]').trigger('click')
      expect(document.body.textContent).not.toContain(NOTICE)
      wrapper.unmount()
    })

    it('shows no notice when the tenant list loaded', async () => {
      const wrapper = mountInPlatformTenant()
      await flushPromises()
      await openCreateModal(wrapper)
      expect(document.body.textContent).not.toContain(NOTICE)
      expect(toggle('Can create tenants')).not.toBeNull()
      wrapper.unmount()
    })

    it('shows no notice for a tenant admin whose list stays empty without error', async () => {
      const wrapper = mountClients({ selectedSlug: 'acme', platformTenantId: 'tid-acme' })
      await flushPromises()
      await openCreateModal(wrapper)
      expect(document.body.textContent).not.toContain(NOTICE)
      wrapper.unmount()
    })
  })

  describe('choose type at creation (#364)', () => {
    it('secret toggle is on by default and the body stays confidential', async () => {
      createClient.mockResolvedValue(CREATED_CLIENT)
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      expect(toggle('App can keep a secret').checked).toBe(true)
      await submitModal()
      const body = createClient.mock.calls[0][0]
      expect(body).not.toHaveProperty('public')
      expect(body).not.toHaveProperty('can_create_tenants')
      expect(wrapper.text()).toContain('super-secret-value')
      expect(wrapper.text()).toContain('Client secret — copy now')
      wrapper.unmount()
    })

    it('toggle off sends public: true and shows no secret banner but a PKCE hint', async () => {
      createClient.mockResolvedValue({ client_id: 'new-pub', name: 'New App', redirect_uris: [], public: true })
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      setToggle(toggle('App can keep a secret'), false)
      await flushPromises()
      expect(document.body.textContent).toContain('PKCE')
      await submitModal()
      expect(createClient.mock.calls[0][0].public).toBe(true)
      expect(wrapper.text()).not.toContain('Client secret — copy now')
      expect(wrapper.find('button[title="Copy to clipboard"]').exists()).toBe(false)
      wrapper.unmount()
    })

    it('clears the banner of an earlier confidential create on a public create', async () => {
      createClient.mockResolvedValueOnce(CREATED_CLIENT)
      createClient.mockResolvedValueOnce({ client_id: 'new-pub', name: 'Pub', redirect_uris: [], public: true })
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      await submitModal()
      expect(wrapper.text()).toContain('super-secret-value')
      await openCreateModal(wrapper)
      setToggle(toggle('App can keep a secret'), false)
      await submitModal()
      expect(wrapper.text()).not.toContain('super-secret-value')
      wrapper.unmount()
    })

    it('hides the capability toggle outside the platform tenant and never sends it', async () => {
      createClient.mockResolvedValue(CREATED_CLIENT)
      const wrapper = mountClients({
        tenants: PLATFORM_TENANTS,
        selectedSlug: 'acme',
        platformTenantId: 'tid-platform',
        isPlatformAdmin: true,
      })
      await flushPromises()
      await openCreateModal(wrapper)
      expect(toggle('Can create tenants')).toBeNull()
      await submitModal()
      expect(createClient.mock.calls[0][0]).not.toHaveProperty('can_create_tenants')
      wrapper.unmount()
    })

    it('hides the capability toggle for a tenant admin (no tenant list)', async () => {
      const wrapper = mountClients({ selectedSlug: 'acme', platformTenantId: 'tid-acme' })
      await flushPromises()
      await openCreateModal(wrapper)
      expect(toggle('Can create tenants')).toBeNull()
      wrapper.unmount()
    })

    it('shows the capability toggle, off by default, in the platform tenant and sends it', async () => {
      createClient.mockResolvedValue(CREATED_CLIENT)
      const wrapper = mountInPlatformTenant()
      await flushPromises()
      await openCreateModal(wrapper)
      const cap = toggle('Can create tenants')
      expect(cap).not.toBeNull()
      expect(cap.checked).toBe(false)
      setToggle(cap, true)
      await submitModal()
      expect(createClient.mock.calls[0][0].can_create_tenants).toBe(true)
      expect(createClient.mock.calls[0][0]).not.toHaveProperty('public')
      wrapper.unmount()
    })

    it('hides the capability toggle for a public client and drops it from the body', async () => {
      createClient.mockResolvedValue({ client_id: 'new-pub', name: 'New App', redirect_uris: [], public: true })
      const wrapper = mountInPlatformTenant()
      await flushPromises()
      await openCreateModal(wrapper)
      setToggle(toggle('Can create tenants'), true)
      setToggle(toggle('App can keep a secret'), false)
      await flushPromises()
      expect(toggle('Can create tenants')).toBeNull()
      await submitModal()
      const body = createClient.mock.calls[0][0]
      expect(body.public).toBe(true)
      expect(body).not.toHaveProperty('can_create_tenants')
      wrapper.unmount()
    })

    it('resets the toggles when the create modal reopens', async () => {
      const wrapper = mountInPlatformTenant()
      await flushPromises()
      await openCreateModal(wrapper)
      setToggle(toggle('Can create tenants'), true)
      setToggle(toggle('App can keep a secret'), false)
      await flushPromises()
      await openCreateModal(wrapper)
      expect(toggle('App can keep a secret').checked).toBe(true)
      expect(toggle('Can create tenants').checked).toBe(false)
      wrapper.unmount()
    })

    it('edit modal sends no type fields when the toggles stay unchanged', async () => {
      updateClient.mockResolvedValue(CLIENTS[0])
      const wrapper = mountInPlatformTenant()
      await flushPromises()
      const editButtons = wrapper.findAll('[data-testid="edit-btn"]')
      await editButtons[0].trigger('click')
      await submitModal()
      const body = updateClient.mock.calls[0][1]
      expect(body).not.toHaveProperty('public')
      expect(body).not.toHaveProperty('can_create_tenants')
      wrapper.unmount()
    })
  })

  // #387: the edit modal changes a client's type and capability; a minted
  // secret shows once in the banner and never enters the list state.
  describe('change type in the edit modal (#387)', () => {
    const TYPED = [
      { client_id: 'pub-1', name: 'SPA', redirect_uris: ['https://s/cb'], public: true },
      { client_id: 'conf-1', name: 'Backend', redirect_uris: ['https://b/cb'], public: false },
      { client_id: 'prov-1', name: 'Provisioner', redirect_uris: ['https://p/cb'], public: false, can_create_tenants: true },
    ]
    const WARNING = 'current secret stops working'

    beforeEach(() => {
      getClients.mockResolvedValue(TYPED.map((c) => ({ ...c })))
    })

    async function openEdit(wrapper, name) {
      await rowOf(wrapper, name).find('[data-testid="edit-btn"]').trigger('click')
    }

    function typeBadge(wrapper, name) {
      return rowOf(wrapper, name).findAll('td')[2].text()
    }

    it('prefills both toggles from the client', async () => {
      const wrapper = mountInPlatformTenant()
      await flushPromises()
      await openEdit(wrapper, 'SPA')
      expect(toggle('App can keep a secret').checked).toBe(false)
      expect(toggle('Can create tenants')).toBeNull()
      await openEdit(wrapper, 'Backend')
      expect(toggle('App can keep a secret').checked).toBe(true)
      expect(toggle('Can create tenants').checked).toBe(false)
      await openEdit(wrapper, 'Provisioner')
      expect(toggle('Can create tenants').checked).toBe(true)
      wrapper.unmount()
    })

    it('sends only public: false when a public client becomes confidential', async () => {
      updateClient.mockResolvedValue({ ...TYPED[0], public: false, client_secret: 'minted-secret' })
      const wrapper = mountInPlatformTenant()
      await flushPromises()
      await openEdit(wrapper, 'SPA')
      setToggle(toggle('App can keep a secret'), true)
      await submitModal()
      const body = updateClient.mock.calls[0][1]
      expect(body.public).toBe(false)
      expect(body).not.toHaveProperty('can_create_tenants')
      wrapper.unmount()
    })

    it('sends only can_create_tenants when the capability changes', async () => {
      updateClient.mockResolvedValue({ ...TYPED[1], can_create_tenants: true })
      const wrapper = mountInPlatformTenant()
      await flushPromises()
      await openEdit(wrapper, 'Backend')
      setToggle(toggle('Can create tenants'), true)
      await submitModal()
      const body = updateClient.mock.calls[0][1]
      expect(body.can_create_tenants).toBe(true)
      expect(body).not.toHaveProperty('public')
      expect(rowOf(wrapper, 'Backend').text()).toContain('Can create tenants')
      wrapper.unmount()
    })

    it('hides the capability toggle outside the platform tenant', async () => {
      const wrapper = mountClients({
        tenants: PLATFORM_TENANTS,
        selectedSlug: 'acme',
        platformTenantId: 'tid-platform',
        isPlatformAdmin: true,
      })
      await flushPromises()
      await openEdit(wrapper, 'Backend')
      expect(toggle('App can keep a secret')).not.toBeNull()
      expect(toggle('Can create tenants')).toBeNull()
      wrapper.unmount()
    })

    it('switching a capable client to public switches the capability off and sends both', async () => {
      updateClient.mockResolvedValue({ ...TYPED[2], public: true, can_create_tenants: false })
      const wrapper = mountInPlatformTenant()
      await flushPromises()
      await openEdit(wrapper, 'Provisioner')
      setToggle(toggle('App can keep a secret'), false)
      await flushPromises()
      expect(toggle('Can create tenants')).toBeNull()
      setToggle(toggle('App can keep a secret'), true)
      await flushPromises()
      expect(toggle('Can create tenants').checked).toBe(true)
      setToggle(toggle('App can keep a secret'), false)
      await submitModal()
      expect(updateClient).toHaveBeenCalledWith('prov-1', expect.objectContaining({ public: true, can_create_tenants: false }))
      wrapper.unmount()
    })

    it('switching a capable client to public and back keeps the capability and sends no change', async () => {
      updateClient.mockResolvedValue(TYPED[2])
      const wrapper = mountInPlatformTenant()
      await flushPromises()
      await openEdit(wrapper, 'Provisioner')
      setToggle(toggle('App can keep a secret'), false)
      await flushPromises()
      setToggle(toggle('App can keep a secret'), true)
      await submitModal()
      const body = updateClient.mock.calls[0][1]
      expect(body).not.toHaveProperty('public')
      expect(body).not.toHaveProperty('can_create_tenants')
      wrapper.unmount()
    })

    it('keeps a capability whose toggle is hidden by a tenant-list error when the type flips back', async () => {
      updateClient.mockResolvedValue(TYPED[2])
      const wrapper = mountClients({ selectedSlug: 'default', platformTenantId: 'tid-platform', loadError: true })
      await flushPromises()
      await openEdit(wrapper, 'Provisioner')
      expect(toggle('Can create tenants')).toBeNull()
      setToggle(toggle('App can keep a secret'), false)
      await flushPromises()
      setToggle(toggle('App can keep a secret'), true)
      await submitModal()
      expect(updateClient.mock.calls[0][1]).not.toHaveProperty('can_create_tenants')
      wrapper.unmount()
    })

    it('warns that the current secret stops working only when switching to public', async () => {
      const wrapper = mountInPlatformTenant()
      await flushPromises()
      await openEdit(wrapper, 'Backend')
      expect(document.body.textContent).not.toContain(WARNING)
      setToggle(toggle('App can keep a secret'), false)
      await flushPromises()
      expect(document.body.textContent).toContain(WARNING)
      await openEdit(wrapper, 'SPA')
      expect(document.body.textContent).not.toContain(WARNING)
      wrapper.unmount()
    })

    it('shows a minted secret once in the banner, keeps it out of the row and updates the badge', async () => {
      updateClient.mockResolvedValue({ ...TYPED[0], public: false, client_secret: 'minted-secret' })
      const wrapper = mountInPlatformTenant()
      await flushPromises()
      expect(typeBadge(wrapper, 'SPA')).toContain('Public')
      await openEdit(wrapper, 'SPA')
      setToggle(toggle('App can keep a secret'), true)
      await submitModal()

      expect(wrapper.vm.newSecret).toEqual({ id: 'pub-1', name: 'SPA', secret: 'minted-secret' })
      expect(wrapper.text()).toContain('Client: SPA')
      expect((wrapper.text().match(/minted-secret/g) || []).length).toBe(1)
      expect(JSON.stringify(wrapper.vm.clients)).not.toContain('minted-secret')
      for (const c of wrapper.vm.clients) expect(c).not.toHaveProperty('client_secret')
      expect(typeBadge(wrapper, 'SPA')).toContain('Confidential')
      expect(getClients).toHaveBeenCalledTimes(1)
      wrapper.unmount()
    })

    it('switching to public updates the badge, shows no banner and drops the rotate action', async () => {
      updateClient.mockResolvedValue({ ...TYPED[1], public: true })
      const wrapper = mountInPlatformTenant()
      await flushPromises()
      await openEdit(wrapper, 'Backend')
      setToggle(toggle('App can keep a secret'), false)
      await submitModal()
      expect(updateClient.mock.calls[0][1].public).toBe(true)
      expect(typeBadge(wrapper, 'Backend')).toContain('Public')
      expect(wrapper.vm.newSecret).toBeNull()
      expect(rowOf(wrapper, 'Backend').find('[data-testid="rotate-btn"]').exists()).toBe(false)
      wrapper.unmount()
    })

    it('drops a shown secret of a client that turns public', async () => {
      rotateClientSecret.mockResolvedValue({ client_id: 'conf-1', client_secret: 'rotated-secret' })
      updateClient.mockResolvedValue({ ...TYPED[1], public: true })
      const wrapper = mountInPlatformTenant()
      await flushPromises()
      await rowOf(wrapper, 'Backend').find('[data-testid="rotate-btn"]').trigger('click')
      await flushPromises()
      expect(wrapper.text()).toContain('rotated-secret')
      await openEdit(wrapper, 'Backend')
      setToggle(toggle('App can keep a secret'), false)
      await submitModal()
      expect(wrapper.vm.newSecret).toBeNull()
      wrapper.unmount()
    })

    it('a rename keeps the banner of an earlier secret', async () => {
      rotateClientSecret.mockResolvedValue({ client_id: 'conf-1', client_secret: 'rotated-secret' })
      updateClient.mockResolvedValue({ ...TYPED[1], name: 'Renamed' })
      const wrapper = mountInPlatformTenant()
      await flushPromises()
      await rowOf(wrapper, 'Backend').find('[data-testid="rotate-btn"]').trigger('click')
      await flushPromises()
      await openEdit(wrapper, 'Backend')
      setField(fieldByLabel('Application Name'), 'Renamed')
      await submitModal()
      expect(wrapper.text()).toContain('rotated-secret')
      wrapper.unmount()
    })

    it('toasts an error when a type change to confidential returns no secret', async () => {
      updateClient.mockResolvedValue({ ...TYPED[0], public: false })
      const wrapper = mountInPlatformTenant()
      await flushPromises()
      await openEdit(wrapper, 'SPA')
      setToggle(toggle('App can keep a secret'), true)
      await submitModal()
      expect(wrapper.vm.newSecret).toBeNull()
      expect(useToastStore().add).toHaveBeenCalledWith('error', expect.stringContaining('no secret'))
      wrapper.unmount()
    })

    it('a rejected change keeps the row and shows no banner', async () => {
      updateClient.mockRejectedValue({
        response: { status: 400, data: { error: 'invalid_request', error_description: 'can_create_tenants is only allowed in the platform tenant' } },
      })
      const wrapper = mountInPlatformTenant()
      await flushPromises()
      const before = JSON.parse(JSON.stringify(wrapper.vm.clients))
      await openEdit(wrapper, 'SPA')
      setToggle(toggle('App can keep a secret'), true)
      await submitModal()
      expect(wrapper.vm.clients).toEqual(before)
      expect(wrapper.vm.newSecret).toBeNull()
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'can_create_tenants is only allowed in the platform tenant')
      wrapper.unmount()
    })
  })

  // #386: an admin replaces a confidential client's secret; the new one shows
  // once in the banner and never enters the list state.
  describe('rotate secret (#386)', () => {
    const TYPED = [
      { client_id: 'pub-1', name: 'SPA', redirect_uris: [], public: true },
      { client_id: 'conf-1', name: 'Backend', redirect_uris: ['https://b/cb'], public: false },
      { client_id: 'bare-1', name: 'Legacy', redirect_uris: [] },
    ]
    const ROTATED = { client_id: 'conf-1', client_secret: 'rotated-secret-value' }

    beforeEach(() => {
      getClients.mockResolvedValue(TYPED.map((c) => ({ ...c })))
      rotateClientSecret.mockResolvedValue(ROTATED)
    })

    function rotateButton(wrapper, name) {
      const button = rowOf(wrapper, name).find('[data-testid="rotate-btn"]')
      return button.exists() ? button : undefined
    }

    it('shows the action on confidential rows only', async () => {
      const wrapper = mountClients()
      await flushPromises()
      expect(rotateButton(wrapper, 'SPA')).toBeUndefined()
      expect(rotateButton(wrapper, 'Backend')).toBeDefined()
      expect(rotateButton(wrapper, 'Legacy')).toBeDefined()
      wrapper.unmount()
    })

    it('asks for confirmation and warns that the old secret stops working', async () => {
      const wrapper = mountClients()
      await flushPromises()
      await rotateButton(wrapper, 'Backend').trigger('click')
      await flushPromises()
      expect(mockConfirm).toHaveBeenCalledTimes(1)
      const opts = mockConfirm.mock.calls[0][0]
      expect(opts.title).toContain('Backend')
      expect(opts.description).toMatch(/old secret stops working immediately/i)
      expect(opts.description).toMatch(/update/i)
      // Issued tokens survive the rotation; an admin reacting to a leak must know.
      expect(opts.description).toMatch(/tokens already issued stay valid/i)
      expect(opts.description).not.toMatch(/tenant provisioning/i)
      expect(opts.confirmLabel).toBe('Rotate secret')
      wrapper.unmount()
    })

    it('warns that tenant provisioning stops for a client that can create tenants', async () => {
      getClients.mockResolvedValue([{ client_id: 'prov-1', name: 'Provisioner', redirect_uris: [], public: false, can_create_tenants: true }])
      const wrapper = mountClients()
      await flushPromises()
      await rotateButton(wrapper, 'Provisioner').trigger('click')
      await flushPromises()
      expect(mockConfirm.mock.calls[0][0].description).toMatch(/tenant provisioning stops/i)
      wrapper.unmount()
    })

    it('names the client in the secret banner', async () => {
      const wrapper = mountClients()
      await flushPromises()
      await rotateButton(wrapper, 'Backend').trigger('click')
      await flushPromises()
      expect(wrapper.text()).toContain('Client: Backend')
      wrapper.unmount()
    })

    it('cancel sends nothing and shows no banner', async () => {
      mockConfirm.mockResolvedValue(false)
      const wrapper = mountClients()
      await flushPromises()
      await rotateButton(wrapper, 'Backend').trigger('click')
      await flushPromises()
      expect(rotateClientSecret).not.toHaveBeenCalled()
      expect(wrapper.text()).not.toContain('copy now')
      wrapper.unmount()
    })

    it('shows the new secret in the banner and keeps the row unchanged', async () => {
      const wrapper = mountClients()
      await flushPromises()
      const before = JSON.parse(JSON.stringify(wrapper.vm.clients))
      await rotateButton(wrapper, 'Backend').trigger('click')
      await flushPromises()
      expect(rotateClientSecret).toHaveBeenCalledWith('conf-1')
      expect(wrapper.text()).toContain('Client secret — copy now')
      expect(wrapper.text()).toContain(ROTATED.client_secret)
      expect(wrapper.vm.newSecret).toEqual({ id: 'conf-1', name: 'Backend', secret: ROTATED.client_secret })
      expect(wrapper.vm.clients).toEqual(before)
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Client secret rotated')
      wrapper.unmount()
    })

    it('never puts the secret into the list state', async () => {
      const wrapper = mountClients()
      await flushPromises()
      await rotateButton(wrapper, 'Backend').trigger('click')
      await flushPromises()
      expect(JSON.stringify(wrapper.vm.clients)).not.toContain(ROTATED.client_secret)
      for (const c of wrapper.vm.clients) expect(c).not.toHaveProperty('client_secret')
      wrapper.unmount()
    })

    it('an API error toasts the error and shows no banner', async () => {
      rotateClientSecret.mockRejectedValue({
        response: { status: 400, data: { error: 'invalid_request', error_description: 'public clients have no secret' } },
      })
      const wrapper = mountClients()
      await flushPromises()
      await rotateButton(wrapper, 'Backend').trigger('click')
      await flushPromises()
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'public clients have no secret')
      expect(wrapper.text()).not.toContain('copy now')
      expect(wrapper.vm.newSecret).toBeNull()
      wrapper.unmount()
    })

    it('an error without a backend message toasts the fallback', async () => {
      rotateClientSecret.mockRejectedValue(new Error('network'))
      const wrapper = mountClients()
      await flushPromises()
      await rotateButton(wrapper, 'Backend').trigger('click')
      await flushPromises()
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to rotate client secret')
      expect(wrapper.vm.newSecret).toBeNull()
      wrapper.unmount()
    })

    it('a failed rotation keeps the banner of an earlier create', async () => {
      createClient.mockResolvedValue(CREATED_CLIENT)
      rotateClientSecret.mockRejectedValue(new Error('boom'))
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      await submitModal()
      await rotateButton(wrapper, 'Backend').trigger('click')
      await flushPromises()
      expect(wrapper.text()).toContain(CREATED_CLIENT.client_secret)
      wrapper.unmount()
    })

    it('a response without a secret toasts an error and shows no banner', async () => {
      rotateClientSecret.mockResolvedValue({ client_id: 'conf-1' })
      const wrapper = mountClients()
      await flushPromises()
      await rotateButton(wrapper, 'Backend').trigger('click')
      await flushPromises()
      expect(wrapper.vm.newSecret).toBeNull()
      expect(useToastStore().add).toHaveBeenCalledWith('error', expect.stringContaining('no secret'))
      wrapper.unmount()
    })
  })

  // #488: the view on the design system — PageHeader, phone rows, row menu,
  // SidePanel, token banner, empty and error states, German.
  describe('design system (#488)', () => {
    const banner = (wrapper) => wrapper.find('[data-testid="secret-banner"]')
    const panel = (wrapper) => wrapper.findComponent(SidePanel)

    it('renders its own page header with the route title, the tenant and the create action', async () => {
      const wrapper = mountClients({ selectedSlug: 'acme' })
      await flushPromises()
      const header = wrapper.findComponent(PageHeader)
      expect(header.find('h1').text()).toBe('Clients')
      expect(header.props('context')).toContain('acme')
      expect(header.find('[data-testid="add-client-btn"]').text()).toBe('New Client')
      wrapper.unmount()
    })

    it('marks the cells for the phone layout: name as title, ID and type as meta, actions', async () => {
      const wrapper = mountClients()
      await flushPromises()
      const cells = rowOf(wrapper, 'My App').findAll('td')
      // The URIs and the date stay off the phone line; the edit panel shows the URIs.
      expect(cells.map((c) => c.attributes('data-phone'))).toEqual(['meta', 'title', 'meta', undefined, undefined, 'actions'])
      expect(cells[1].text()).toBe('My App')
      wrapper.unmount()
    })

    it('shows type and capability as neutral chips, not colour', async () => {
      getClients.mockResolvedValue([
        { client_id: 'svc-1', name: 'Provisioner', redirect_uris: [], public: false, can_create_tenants: true },
      ])
      const wrapper = mountClients()
      await flushPromises()
      expect(rowOf(wrapper, 'Provisioner').findAllComponents(Chip).map((c) => c.text())).toEqual([
        'Confidential',
        'Can create tenants',
      ])
      wrapper.unmount()
    })

    it('keeps the full client ID reachable behind the shortened one', async () => {
      getClients.mockResolvedValue([{ ...CLIENTS[0], client_id: 'client-with-a-long-identifier' }])
      const wrapper = mountClients()
      await flushPromises()
      const code = rowOf(wrapper, 'My App').find('code')
      expect(code.text()).toBe('client-with-a-lo…')
      expect(code.attributes('title')).toBe('client-with-a-long-identifier')
      wrapper.unmount()
    })

    it('the row menu offers edit, rotate and delete for a confidential client, named after it', async () => {
      getClients.mockResolvedValue([
        { client_id: 'conf-1', name: 'Backend', redirect_uris: [], public: false },
        { client_id: 'pub-1', name: 'SPA', redirect_uris: [], public: true },
      ])
      const wrapper = mountClients()
      await flushPromises()
      const menu = rowOf(wrapper, 'Backend').findComponent(RowMenu)
      expect(menu.props('label')).toBe('Actions for Backend')
      expect(menu.props('items').map((i) => [i.label, Boolean(i.danger)])).toEqual([
        ['Edit', false],
        ['Rotate secret', false],
        ['Delete', true],
      ])
      // A public client has no secret to rotate.
      expect(rowOf(wrapper, 'SPA').findComponent(RowMenu).props('items').map((i) => i.label)).toEqual(['Edit', 'Delete'])
      wrapper.unmount()
    })

    it('the row menu items edit, rotate and delete the client', async () => {
      getClients.mockResolvedValue([{ client_id: 'conf-1', name: 'Backend', redirect_uris: [], public: false }])
      rotateClientSecret.mockResolvedValue({ client_id: 'conf-1', client_secret: 'lk_EXAMPLE_not_a_real_secret' })
      deleteClient.mockResolvedValue()
      const wrapper = mountClients()
      await flushPromises()
      const items = () => rowOf(wrapper, 'Backend').findComponent(RowMenu).props('items')

      items()[0].onSelect()
      await flushPromises()
      expect(panel(wrapper).props('show')).toBe(true)
      expect(fieldByLabel('Application Name').value).toBe('Backend')
      panel(wrapper).vm.$emit('update:show', false)
      await flushPromises()

      items()[1].onSelect()
      await flushPromises()
      expect(rotateClientSecret).toHaveBeenCalledWith('conf-1')
      expect(banner(wrapper).text()).toContain('lk_EXAMPLE_not_a_real_secret')

      items()[2].onSelect()
      await flushPromises()
      expect(deleteClient).toHaveBeenCalledWith('conf-1')
      expect(rowOf(wrapper, 'Backend')).toBeUndefined()
      wrapper.unmount()
    })

    it('hides the inline buttons where the row menu shows and names them after the client', async () => {
      getClients.mockResolvedValue([{ client_id: 'conf-1', name: 'Backend', redirect_uris: [], public: false }])
      const wrapper = mountClients()
      await flushPromises()
      const row = rowOf(wrapper, 'Backend')
      const inline = row.find('[data-testid="edit-btn"]').element.parentElement
      expect(inline.className).toContain('@max-3xl:hidden')
      expect(inline.className).toContain('[@media(hover:none)]:hidden')
      expect(row.find('[data-testid="edit-btn"]').attributes('aria-label')).toBe('Edit Backend')
      expect(row.find('[data-testid="rotate-btn"]').attributes('aria-label')).toBe('Rotate secret of Backend')
      expect(row.find('[data-testid="delete-btn"]').attributes('aria-label')).toBe('Delete Backend')
      wrapper.unmount()
    })

    it('creates and edits in the side panel, not a modal', async () => {
      const wrapper = mountClients()
      await flushPromises()
      await wrapper.find('[data-testid="add-client-btn"]').trigger('click')
      expect(panel(wrapper).props()).toMatchObject({ show: true, title: 'New OAuth2 Client', submitLabel: 'Create Client' })
      panel(wrapper).vm.$emit('update:show', false)
      await flushPromises()

      await rowOf(wrapper, 'My App').find('[data-testid="edit-btn"]').trigger('click')
      expect(panel(wrapper).props()).toMatchObject({ show: true, title: 'Edit Client', submitLabel: 'Save' })
      wrapper.unmount()
    })

    it('shows the secret banner above the table on tokens, with copy and dismiss, until dismissed', async () => {
      createClient.mockResolvedValue({ ...CREATED_CLIENT })
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      await submitModal()

      expect(panel(wrapper).props('show')).toBe(false)
      const el = banner(wrapper)
      // The heading is announced; the secret itself stays out of the live region.
      expect(el.find('[role="status"]').text()).toBe('Client secret — copy now, never shown again')
      expect(el.classes()).toEqual(expect.arrayContaining(['border-warning/35', 'bg-warning/8']))
      expect(el.text()).toContain('Client secret — copy now, never shown again')
      expect(el.text()).toContain('Client: New App')
      expect(el.find('code').text()).toBe(CREATED_CLIENT.client_secret)
      // Above the table: the banner comes first in document order.
      const table = wrapper.find('table').element
      expect(el.element.compareDocumentPosition(table) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

      const dismiss = el.find('button[title="Dismiss"]')
      expect(dismiss.attributes('aria-label')).toBe('Dismiss')
      expect(el.find('button[title="Copy to clipboard"]').attributes('aria-label')).toBe('Copy to clipboard')
      await dismiss.trigger('click')
      expect(banner(wrapper).exists()).toBe(false)
      wrapper.unmount()
    })

    describe('the banner and its client', () => {
      const ROTATED = 'lk_EXAMPLE_not_a_real_secret'
      async function showSecretOf(wrapper, name) {
        await rowOf(wrapper, name).find('[data-testid="rotate-btn"]').trigger('click')
        await flushPromises()
        expect(banner(wrapper).text()).toContain(ROTATED)
      }

      beforeEach(() => {
        getClients.mockResolvedValue([
          { client_id: 'conf-1', name: 'Backend', redirect_uris: [], public: false },
          { client_id: 'conf-2', name: 'Worker', redirect_uris: [], public: false },
        ])
        rotateClientSecret.mockImplementation((id) => Promise.resolve({ client_id: id, client_secret: ROTATED }))
        deleteClient.mockResolvedValue()
      })

      it('deleting the client whose secret is shown clears the banner', async () => {
        const wrapper = mountClients()
        await flushPromises()
        await showSecretOf(wrapper, 'Backend')
        await rowOf(wrapper, 'Backend').find('[data-testid="delete-btn"]').trigger('click')
        await flushPromises()
        expect(deleteClient).toHaveBeenCalledWith('conf-1')
        expect(banner(wrapper).exists()).toBe(false)
        wrapper.unmount()
      })

      it('deleting another client keeps the banner', async () => {
        const wrapper = mountClients()
        await flushPromises()
        await showSecretOf(wrapper, 'Backend')
        await rowOf(wrapper, 'Worker').find('[data-testid="delete-btn"]').trigger('click')
        await flushPromises()
        expect(banner(wrapper).text()).toContain('Client: Backend')
        wrapper.unmount()
      })

      it('a failed or cancelled delete keeps the banner', async () => {
        const wrapper = mountClients()
        await flushPromises()
        await showSecretOf(wrapper, 'Backend')
        mockConfirm.mockResolvedValueOnce(false)
        await rowOf(wrapper, 'Backend').find('[data-testid="delete-btn"]').trigger('click')
        await flushPromises()
        deleteClient.mockRejectedValueOnce(new Error('down'))
        await rowOf(wrapper, 'Backend').find('[data-testid="delete-btn"]').trigger('click')
        await flushPromises()
        expect(banner(wrapper).text()).toContain(ROTATED)
        wrapper.unmount()
      })

      it('the secret value is in no live region', async () => {
        const wrapper = mountClients()
        await flushPromises()
        await showSecretOf(wrapper, 'Backend')
        const code = banner(wrapper).find('code').element
        expect(code.closest('[role="status"], [role="alert"], [aria-live]')).toBeNull()
        expect(banner(wrapper).attributes('role')).toBeUndefined()
        expect(banner(wrapper).attributes('aria-live')).toBeUndefined()
        wrapper.unmount()
      })
    })

    it('toasts when copying fails', async () => {
      createClient.mockResolvedValue({ ...CREATED_CLIENT })
      navigator.clipboard.writeText.mockRejectedValue(new Error('insecure'))
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      await submitModal()
      await banner(wrapper).find('button[title="Copy to clipboard"]').trigger('click')
      await flushPromises()
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Could not copy — copy the secret manually')
      wrapper.unmount()
    })

    it('keeps the panel open while a save runs, so a late answer cannot hit another record', async () => {
      let finish
      createClient.mockReturnValue(new Promise((res) => (finish = res)))
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      document.querySelector('form').dispatchEvent(new Event('submit'))
      await flushPromises()

      panel(wrapper).vm.$emit('update:show', false)
      await flushPromises()
      expect(panel(wrapper).props('show')).toBe(true)

      finish({ ...CREATED_CLIENT })
      await flushPromises()
      expect(panel(wrapper).props('show')).toBe(false)
      expect(banner(wrapper).text()).toContain(CREATED_CLIENT.client_secret)
      wrapper.unmount()
    })

    it('drops the banner on a tenant switch', async () => {
      createClient.mockResolvedValue({ ...CREATED_CLIENT })
      const wrapper = mountClients({ selectedSlug: 'acme' })
      await flushPromises()
      await openCreateModal(wrapper)
      await submitModal()
      expect(banner(wrapper).exists()).toBe(true)

      useTenantStore().selectedSlug = 'other'
      await flushPromises()
      expect(banner(wrapper).exists()).toBe(false)
      wrapper.unmount()
    })

    describe('the secret and a tenant switch (#512)', () => {
      const SECRET = 'lk_EXAMPLE_not_a_real_secret'
      const SPA = { client_id: 'pub-1', name: 'SPA', redirect_uris: ['https://spa.example.org/cb'], public: true }
      const BACKEND = { client_id: 'conf-1', name: 'Backend', redirect_uris: ['https://api.example.org/cb'], public: false }

      function deferred() {
        let resolve, reject
        const promise = new Promise((res, rej) => {
          resolve = res
          reject = rej
        })
        return { promise, resolve, reject }
      }

      async function mountWithBanner() {
        getClients.mockResolvedValue([{ ...BACKEND }])
        rotateClientSecret.mockResolvedValue({ client_id: 'conf-1', client_secret: SECRET })
        const wrapper = mountClients({ selectedSlug: 'acme' })
        await flushPromises()
        await rowOf(wrapper, 'Backend').find('[data-testid="rotate-btn"]').trigger('click')
        await flushPromises()
        expect(banner(wrapper).text()).toContain(SECRET)
        return wrapper
      }

      it('drops the banner the moment the tenant changes, while the new list still loads', async () => {
        const wrapper = await mountWithBanner()
        getClients.mockReturnValue(new Promise(() => {}))
        useTenantStore().selectedSlug = 'other'
        await flushPromises()
        expect(banner(wrapper).exists()).toBe(false)
        expect(wrapper.text()).not.toContain(SECRET)
        wrapper.unmount()
      })

      it('keeps the banner away when the new tenant’s list fails to load', async () => {
        const wrapper = await mountWithBanner()
        getClients.mockRejectedValue(new Error('Network error'))
        useTenantStore().selectedSlug = 'other'
        await flushPromises()
        expect(wrapper.find('[role="alert"]').exists()).toBe(true)
        expect(banner(wrapper).exists()).toBe(false)
        expect(wrapper.text()).not.toContain(SECRET)
        wrapper.unmount()
      })

      it('a create answered after the switch sets no banner, adds no row and toasts nothing', async () => {
        const answer = deferred()
        createClient.mockReturnValue(answer.promise)
        getClients.mockResolvedValue([{ ...SPA }])
        const wrapper = mountClients({ selectedSlug: 'acme' })
        await flushPromises()
        await openCreateModal(wrapper)
        await submitModal()

        getClients.mockResolvedValue([])
        useTenantStore().selectedSlug = 'other'
        await flushPromises()
        useToastStore().add.mockClear()
        answer.resolve({ ...CREATED_CLIENT, client_secret: SECRET })
        await flushPromises()

        expect(banner(wrapper).exists()).toBe(false)
        expect(wrapper.text()).not.toContain(SECRET)
        expect(wrapper.vm.clients).toEqual([])
        expect(useToastStore().add).not.toHaveBeenCalled()
        wrapper.unmount()
      })

      it('a create without a secret answered after the switch toasts no missing-secret error', async () => {
        const answer = deferred()
        createClient.mockReturnValue(answer.promise)
        const wrapper = mountClients({ selectedSlug: 'acme' })
        await flushPromises()
        await openCreateModal(wrapper)
        await submitModal()

        useTenantStore().selectedSlug = 'other'
        await flushPromises()
        useToastStore().add.mockClear()
        answer.resolve({ ...CREATED_CLIENT, client_secret: '' })
        await flushPromises()

        expect(useToastStore().add).not.toHaveBeenCalled()
        wrapper.unmount()
      })

      it('a failed create answered after the switch toasts nothing', async () => {
        const answer = deferred()
        createClient.mockReturnValue(answer.promise)
        const wrapper = mountClients({ selectedSlug: 'acme' })
        await flushPromises()
        await openCreateModal(wrapper)
        await submitModal()

        useTenantStore().selectedSlug = 'other'
        await flushPromises()
        useToastStore().add.mockClear()
        answer.reject({ response: { data: { error_description: 'name taken' } } })
        await flushPromises()

        expect(useToastStore().add).not.toHaveBeenCalled()
        wrapper.unmount()
      })

      it('an edit to confidential answered after the switch sets no banner and toasts nothing', async () => {
        const answer = deferred()
        updateClient.mockReturnValue(answer.promise)
        getClients.mockResolvedValue([{ ...SPA }])
        const wrapper = mountClients({ selectedSlug: 'acme' })
        await flushPromises()
        await rowOf(wrapper, 'SPA').find('[data-testid="edit-btn"]').trigger('click')
        setToggle(toggle('App can keep a secret'), true)
        await submitModal()
        expect(updateClient).toHaveBeenCalledWith('pub-1', expect.objectContaining({ public: false }))

        getClients.mockResolvedValue([{ ...SPA, client_id: 'pub-2', name: 'Other SPA' }])
        useTenantStore().selectedSlug = 'other'
        await flushPromises()
        useToastStore().add.mockClear()
        answer.resolve({ ...SPA, public: false, client_secret: SECRET })
        await flushPromises()

        expect(banner(wrapper).exists()).toBe(false)
        expect(wrapper.text()).not.toContain(SECRET)
        expect(useToastStore().add).not.toHaveBeenCalled()
        wrapper.unmount()
      })

      it('a rotation answered after the switch sets no banner and toasts nothing', async () => {
        const answer = deferred()
        rotateClientSecret.mockReturnValue(answer.promise)
        getClients.mockResolvedValue([{ ...BACKEND }])
        const wrapper = mountClients({ selectedSlug: 'acme' })
        await flushPromises()
        await rowOf(wrapper, 'Backend').find('[data-testid="rotate-btn"]').trigger('click')
        await flushPromises()

        useTenantStore().selectedSlug = 'other'
        await flushPromises()
        useToastStore().add.mockClear()
        answer.resolve({ client_id: 'conf-1', client_secret: SECRET })
        await flushPromises()

        expect(banner(wrapper).exists()).toBe(false)
        expect(wrapper.text()).not.toContain(SECRET)
        expect(useToastStore().add).not.toHaveBeenCalled()
        wrapper.unmount()
      })

      it('a failed rotation answered after the switch toasts nothing', async () => {
        const answer = deferred()
        rotateClientSecret.mockReturnValue(answer.promise)
        getClients.mockResolvedValue([{ ...BACKEND }])
        const wrapper = mountClients({ selectedSlug: 'acme' })
        await flushPromises()
        await rowOf(wrapper, 'Backend').find('[data-testid="rotate-btn"]').trigger('click')
        await flushPromises()

        useTenantStore().selectedSlug = 'other'
        await flushPromises()
        useToastStore().add.mockClear()
        answer.reject({ response: { data: { error_description: 'gone' } } })
        await flushPromises()

        expect(useToastStore().add).not.toHaveBeenCalled()
        wrapper.unmount()
      })
    })

    it('shows an empty state with the create action and no table when there are no clients', async () => {
      getClients.mockResolvedValue([])
      const wrapper = mountClients()
      await flushPromises()
      const empty = wrapper.findComponent(EmptyState)
      expect(empty.find('h2').text()).toBe('No clients registered yet')
      expect(wrapper.find('table').exists()).toBe(false)
      expect(wrapper.findAll('[data-testid="add-client-btn"]')).toHaveLength(1)
      await empty.find('[data-testid="add-client-btn"]').trigger('click')
      expect(panel(wrapper).props('show')).toBe(true)
      wrapper.unmount()
    })

    it('shows an error with a retry, not the empty state, when the list fails to load', async () => {
      getClients.mockRejectedValueOnce(new Error('Network error'))
      const wrapper = mountClients()
      await flushPromises()
      const alert = wrapper.find('[role="alert"]')
      expect(alert.text()).toContain('Clients could not be loaded.')
      expect(wrapper.findComponent(EmptyState).exists()).toBe(false)
      expect(wrapper.find('table').exists()).toBe(false)
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to load clients')

      await alert.find('button').trigger('click')
      await flushPromises()
      expect(wrapper.find('[role="alert"]').exists()).toBe(false)
      expect(wrapper.findComponent(AdminTable).exists()).toBe(true)
      expect(wrapper.text()).toContain('My App')
      wrapper.unmount()
    })

    it('speaks German', async () => {
      const wrapper = mountClients({}, 'de')
      await flushPromises()
      expect(wrapper.find('h1').text()).toBe('Clients')
      expect(wrapper.find('[data-testid="add-client-btn"]').text()).toBe('Client anlegen')
      expect(wrapper.findAll('th').map((th) => th.text())).toContain('Typ')
      expect(rowOf(wrapper, 'My App').text()).toContain('Vertraulich')
      await rowOf(wrapper, 'My App').find('[data-testid="edit-btn"]').trigger('click')
      expect(panel(wrapper).props('title')).toBe('Client bearbeiten')
      wrapper.unmount()
    })
  })

  // A client's service tokens reach the admin API only with this grant.
  describe('admin API grant', () => {
    const LABEL = 'Service tokens may use the admin API'

    it('sends the grant on create and badges the client', async () => {
      createClient.mockResolvedValue({ ...CREATED_CLIENT, can_use_admin_api: true })
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      expect(toggle(LABEL).checked).toBe(false)
      setToggle(toggle(LABEL), true)
      await submitModal()
      expect(createClient.mock.calls[0][0].can_use_admin_api).toBe(true)
      expect(rowOf(wrapper, 'New App').text()).toContain('Admin API')
      wrapper.unmount()
    })

    it('hides the toggle for a public client and never sends the grant', async () => {
      createClient.mockResolvedValue({ ...CREATED_CLIENT, public: true })
      const wrapper = mountClients()
      await flushPromises()
      await openCreateModal(wrapper)
      setToggle(toggle(LABEL), true)
      setToggle(toggle('App can keep a secret'), false)
      await flushPromises()
      expect(toggle(LABEL)).toBeNull()
      await submitModal()
      expect(createClient.mock.calls[0][0]).not.toHaveProperty('can_use_admin_api')
      wrapper.unmount()
    })

    it('sends only the changed grant on edit', async () => {
      getClients.mockResolvedValue([
        { client_id: 'bot-1', name: 'Bot', redirect_uris: ['https://b/cb'], public: false, can_use_admin_api: true },
      ])
      updateClient.mockResolvedValue({ client_id: 'bot-1', name: 'Bot', redirect_uris: ['https://b/cb'], public: false, can_use_admin_api: false })
      const wrapper = mountClients()
      await flushPromises()
      await rowOf(wrapper, 'Bot').find('[data-testid="edit-btn"]').trigger('click')
      expect(toggle(LABEL).checked).toBe(true)
      setToggle(toggle(LABEL), false)
      await submitModal()
      const body = updateClient.mock.calls[0][1]
      expect(body.can_use_admin_api).toBe(false)
      expect(body).not.toHaveProperty('public')
      expect(rowOf(wrapper, 'Bot').text()).not.toContain('Admin API')
      wrapper.unmount()
    })
  })
})
