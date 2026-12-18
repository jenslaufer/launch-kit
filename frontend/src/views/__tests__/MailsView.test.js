import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, RouterLinkStub } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import MailsView from '../MailsView.vue'
import AdminTable from '../../components/AdminTable.vue'
import EmptyState from '../../components/EmptyState.vue'
import PageHeader from '../../components/PageHeader.vue'
import RowMenu from '../../components/RowMenu.vue'
import { useTenantStore } from '../../stores/tenant.js'
import { useToastStore } from '../../stores/toast.js'
import { testI18n } from '../../test/i18n.js'

vi.mock('../../api/mails.js', () => ({
  listMails: vi.fn(),
  deleteMail: vi.fn(),
}))

const mockConfirm = vi.fn().mockResolvedValue(true)
vi.mock('../../composables/useConfirm.js', () => ({
  useConfirm: () => ({ confirm: mockConfirm }),
}))

const { push } = vi.hoisted(() => ({ push: vi.fn() }))
vi.mock('vue-router', async (importOriginal) => ({
  ...(await importOriginal()),
  useRoute: () => ({ path: '/mails', meta: { titleKey: 'nav.mails' } }),
  useRouter: () => ({ push }),
}))

import { listMails, deleteMail } from '../../api/mails.js'

const MAILS = [
  {
    id: 'mail-1',
    slug: 'welcome-day1',
    subject: 'Welcome to our service',
    from_name: 'Example Shop',
    from_email: 'hello@example.org',
    html_body: '<p>Hello!</p>',
    updated_at: '2024-01-02T00:00:00Z',
  },
  {
    id: 'mail-2',
    slug: 'followup-day3',
    subject: 'Follow-up email',
    from_name: '',
    from_email: '',
    html_body: '<p>How are you?</p>',
    updated_at: '2024-02-02T00:00:00Z',
  },
]

let wrapper

async function mountMails({ locale } = {}) {
  wrapper = mount(MailsView, {
    global: {
      plugins: [
        createTestingPinia({ createSpy: vi.fn, initialState: { tenant: { selectedSlug: 'acme' } } }),
        ...(locale ? [testI18n(locale)] : []),
      ],
      stubs: { RouterLink: RouterLinkStub, Teleport: true },
    },
    attachTo: document.body,
  })
  await flushPromises()
  return wrapper
}

const rows = () => wrapper.findAll('tbody tr')
const rowOf = (subject) => rows().find((r) => r.text().includes(subject))
const buttonLabelled = (label) => wrapper.find(`button[aria-label="${label}"]`)

describe('MailsView', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    listMails.mockResolvedValue(structuredClone(MAILS))
    mockConfirm.mockResolvedValue(true)
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
  })

  it('renders the page header with title, tenant context and the new-mail action', async () => {
    await mountMails()
    const header = wrapper.findComponent(PageHeader)
    expect(header.props('title')).toBe('Mails')
    expect(header.props('context')).toContain('acme')
    const create = header.findAll('button').find((b) => b.text() === 'New Mail')
    await create.trigger('click')
    expect(push).toHaveBeenCalledWith('/mails/new')
  })

  it('renders one row per mail with slug, subject, sender and date', async () => {
    await mountMails()
    expect(rows()).toHaveLength(2)
    const row = rowOf('Welcome to our service')
    expect(row.text()).toContain('welcome-day1')
    expect(row.text()).toContain('Example Shop <hello@example.org>')
    expect(rowOf('Follow-up email').text()).toContain('—')
    expect(wrapper.findComponent(AdminTable).props('columns').map((c) => c.label)).toEqual([
      'Subject', 'Slug', 'From', 'Updated', '',
    ])
  })

  it('links each row to the mail page', async () => {
    await mountMails()
    const link = rowOf('Welcome to our service').findAllComponents(RouterLinkStub).find((l) => l.text() === 'Welcome to our service')
    expect(link.props('to')).toBe('/mails/mail-1')
    const edit = rowOf('Welcome to our service').findAllComponents(RouterLinkStub).find((l) => l.attributes('aria-label') === 'Edit Welcome to our service')
    expect(edit.props('to')).toBe('/mails/mail-1')
  })

  it('marks the cells for the phone layout', async () => {
    await mountMails()
    const marks = rowOf('Welcome to our service').findAll('td').map((td) => td.attributes('data-phone') ?? null)
    expect(marks).toEqual(['title', 'meta', null, 'meta', 'actions'])
  })

  it('offers edit and delete in the row menu', async () => {
    deleteMail.mockResolvedValue()
    await mountMails()
    const menu = rowOf('Welcome to our service').findComponent(RowMenu)
    expect(menu.props('label')).toBe('Actions for Welcome to our service')
    const [edit, del] = menu.props('items')
    expect([edit.label, del.label, del.danger]).toEqual(['Edit', 'Delete', true])
    edit.onSelect()
    expect(push).toHaveBeenCalledWith('/mails/mail-1')
    await del.onSelect()
    await flushPromises()
    expect(deleteMail).toHaveBeenCalledWith('mail-1')
  })

  it('shows the skeleton while loading', async () => {
    listMails.mockReturnValue(new Promise(() => {}))
    await mountMails()
    expect(wrapper.find('.animate-pulse').exists()).toBe(true)
    expect(wrapper.findComponent(EmptyState).exists()).toBe(false)
  })

  it('shows the empty state with a create action when the tenant has no mails', async () => {
    listMails.mockResolvedValue([])
    await mountMails()
    const empty = wrapper.findComponent(EmptyState)
    expect(empty.props('title')).toBe('No mails yet')
    expect(wrapper.find('table').exists()).toBe(false)
    expect(wrapper.findComponent(PageHeader).find('[data-actions]').exists()).toBe(false)
    await empty.findAll('button').find((b) => b.text() === 'New Mail').trigger('click')
    expect(push).toHaveBeenCalledWith('/mails/new')
  })

  it('shows an error with a retry, not the empty state, when the list fails to load', async () => {
    listMails.mockRejectedValueOnce({ response: { status: 500 } })
    await mountMails()
    expect(wrapper.find('[role="alert"]').text()).toContain('Mails could not be loaded.')
    expect(wrapper.findComponent(EmptyState).exists()).toBe(false)
    expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to load mails')
    await wrapper.find('[role="alert"] button').trigger('click')
    await flushPromises()
    expect(rows()).toHaveLength(2)
  })

  it('deletes a mail after the confirm and removes its row', async () => {
    deleteMail.mockResolvedValue()
    await mountMails()
    await buttonLabelled('Delete Welcome to our service').trigger('click')
    await flushPromises()
    expect(mockConfirm).toHaveBeenCalledWith(expect.objectContaining({ title: 'Delete "Welcome to our service"?' }))
    expect(deleteMail).toHaveBeenCalledWith('mail-1')
    expect(useToastStore().add).toHaveBeenCalledWith('success', 'Mail deleted')
    expect(rowOf('Welcome to our service')).toBeUndefined()
  })

  it('keeps the row when the confirm is cancelled', async () => {
    mockConfirm.mockResolvedValue(false)
    await mountMails()
    await buttonLabelled('Delete Welcome to our service').trigger('click')
    await flushPromises()
    expect(deleteMail).not.toHaveBeenCalled()
    expect(rowOf('Welcome to our service')).toBeDefined()
  })

  it('a delete blocked by flows names the flow ids and keeps the row', async () => {
    deleteMail.mockRejectedValue({
      response: { status: 409, data: { error: 'conflict', error_description: 'mail referenced by active flows', flow_ids: ['flow-1', 'flow-2'] } },
    })
    await mountMails()
    await buttonLabelled('Delete Welcome to our service').trigger('click')
    await flushPromises()
    const [, message] = useToastStore().add.mock.calls.at(-1)
    expect(message).toContain('flow-1, flow-2')
    expect(rowOf('Welcome to our service')).toBeDefined()
  })

  it('any other delete failure toasts the backend text', async () => {
    deleteMail.mockRejectedValue({ response: { status: 500, data: { error: 'server_error', error_description: 'database locked' } } })
    await mountMails()
    await buttonLabelled('Delete Welcome to our service').trigger('click')
    await flushPromises()
    expect(useToastStore().add).toHaveBeenCalledWith('error', 'database locked')
  })

  it('reloads the list when the tenant changes', async () => {
    listMails.mockResolvedValueOnce(structuredClone(MAILS)).mockResolvedValueOnce([
      { id: 'mail-b1', slug: 'tenant-b-mail', subject: 'Tenant B Mail', updated_at: '2024-03-02T00:00:00Z' },
    ])
    await mountMails()
    useTenantStore().selectedSlug = 'tenant-b'
    await flushPromises()
    expect(listMails).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).toContain('Tenant B Mail')
    expect(wrapper.text()).not.toContain('Welcome to our service')
  })

  it('renders German', async () => {
    await mountMails({ locale: 'de' })
    expect(wrapper.findComponent(PageHeader).findAll('button').map((b) => b.text())).toContain('Neue Mail')
    expect(buttonLabelled('Welcome to our service löschen').exists()).toBe(true)
  })
})
