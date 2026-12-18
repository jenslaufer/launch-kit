import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import ContactsView from '../ContactsView.vue'
import SidePanel from '../../components/SidePanel.vue'
import BaseModal from '../../components/BaseModal.vue'
import AdminTable from '../../components/AdminTable.vue'
import EmptyState from '../../components/EmptyState.vue'
import PageHeader from '../../components/PageHeader.vue'
import Chip from '../../components/Chip.vue'
import StatusBadge from '../../components/StatusBadge.vue'
import RowMenu from '../../components/RowMenu.vue'
import { useToastStore } from '../../stores/toast.js'
import { rowActionClasses } from '../../components/rowAction.js'
import { testI18n } from '../../test/i18n.js'

vi.mock('../../api/contacts.js', () => ({
  listContacts: vi.fn(),
  createContact: vi.fn(),
  updateContact: vi.fn(),
  deleteContact: vi.fn(),
  importContacts: vi.fn(),
}))

vi.mock('../../api/segments.js', () => ({
  listSegments: vi.fn(),
}))

const mockConfirm = vi.fn().mockResolvedValue(true)

vi.mock('../../composables/useConfirm.js', () => ({
  useConfirm: () => ({
    confirm: mockConfirm,
  }),
}))

vi.mock('vue-router', async (importOriginal) => ({
  ...(await importOriginal()),
  useRoute: () => ({ path: '/contacts', meta: { titleKey: 'nav.contacts' } }),
  useRouter: () => ({ push: vi.fn() }),
}))

import { listContacts, createContact, updateContact, deleteContact, importContacts } from '../../api/contacts.js'
import { listSegments } from '../../api/segments.js'

const SEGMENTS = [
  { id: 'seg-1', name: 'Newsletter', contact_count: 2, created_at: '2024-01-01T00:00:00Z' },
  { id: 'seg-2', name: 'VIP', contact_count: 1, created_at: '2024-02-01T00:00:00Z' },
]

const CONTACTS = [
  {
    id: 'c-1',
    email: 'alice@example.org',
    name: 'Alice',
    segments: [{ id: 'seg-1', name: 'Newsletter' }],
    unsubscribed: false,
    consent_source: 'signup',
    created_at: '2024-01-01T00:00:00Z',
  },
  {
    id: 'c-2',
    email: 'bob@example.org',
    name: 'Bob',
    segments: [],
    unsubscribed: true,
    consent_source: null,
    created_at: '2024-02-01T00:00:00Z',
  },
  {
    id: 'c-3',
    email: 'carol@example.de',
    name: 'Carol',
    segments: [{ id: 'seg-2', name: 'VIP' }],
    unsubscribed: false,
    consent_source: 'import',
    created_at: '2024-03-01T00:00:00Z',
  },
]

let wrapper

function mountContacts(locale) {
  wrapper = mount(ContactsView, {
    global: {
      plugins: [createTestingPinia({ createSpy: vi.fn }), ...(locale ? [testI18n(locale)] : [])],
      stubs: { Teleport: true },
    },
    attachTo: document.body,
  })
  return wrapper
}

const panel = () => wrapper.findComponent(SidePanel)
const panelDialog = () => panel().find('[role="dialog"]')
const panelInputs = () => panelDialog().findAll('input')
const importDialog = () => wrapper.findComponent(BaseModal)
const row = (email) => wrapper.findAll('tbody tr').find((tr) => tr.text().includes(email))
const clickAdd = () => wrapper.find('[data-testid="add-contact-btn"]').trigger('click')
const search = (q) => wrapper.find('input[type="search"]').setValue(q)

describe('ContactsView', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    listContacts.mockResolvedValue(structuredClone(CONTACTS))
    listSegments.mockResolvedValue(SEGMENTS)
    mockConfirm.mockResolvedValue(true)
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
  })

  it('renders its own page header with the route title', async () => {
    mountContacts()
    await flushPromises()
    expect(wrapper.findComponent(PageHeader).find('h1').text()).toBe('Contacts')
  })

  it('renders contact list from API', async () => {
    mountContacts()
    await flushPromises()

    expect(wrapper.text()).toContain('alice@example.org')
    expect(wrapper.text()).toContain('bob@example.org')
    expect(wrapper.text()).toContain('carol@example.de')
  })

  it('marks the cells for the phone layout: e-mail as title, name and status as meta, actions', async () => {
    mountContacts()
    await flushPromises()
    const cells = row('alice@example.org').findAll('td')
    expect(cells[0].attributes('data-phone')).toBe('title')
    expect(cells[0].text()).toBe('alice@example.org')
    expect(row('alice@example.org').findAll('[data-phone="meta"]').map((c) => c.text())).toEqual(['Alice', 'Subscribed'])
    expect(cells.at(-1).attributes('data-phone')).toBe('actions')
  })

  it('shows segments as chips and status as a status badge', async () => {
    mountContacts()
    await flushPromises()

    const chips = wrapper.findAllComponents(Chip)
    expect(chips.map((c) => c.text())).toEqual(['Newsletter', 'VIP'])
    expect(chips[0].attributes('title')).toBe('Newsletter')

    const badges = wrapper.findAllComponents(StatusBadge)
    expect(badges.map((b) => [b.text(), b.props('tone')])).toEqual([
      ['Subscribed', 'success'],
      ['Unsubscribed', 'neutral'],
      ['Subscribed', 'success'],
    ])
  })

  describe('long lists', () => {
    const many = (n) =>
      Array.from({ length: n }, (_, i) => ({
        id: `m-${i}`,
        email: `user${i}@example.org`,
        name: '',
        segments: [],
        unsubscribed: false,
        consent_source: 'import',
        created_at: '2024-01-01T00:00:00Z',
      }))
    const showMore = () => wrapper.find('[data-testid="show-more"]')

    it('renders the first 100 rows and offers the rest', async () => {
      listContacts.mockResolvedValue(many(250))
      mountContacts()
      await flushPromises()

      expect(wrapper.findAll('tbody tr')).toHaveLength(100)
      expect(wrapper.find('[data-testid="shown-count"]').text()).toBe('Showing 100 of 250 contacts')
      await showMore().trigger('click')
      expect(wrapper.findAll('tbody tr')).toHaveLength(200)
      await showMore().trigger('click')
      expect(wrapper.findAll('tbody tr')).toHaveLength(250)
      expect(showMore().exists()).toBe(false)
      expect(wrapper.find('[data-testid="shown-count"]').exists()).toBe(false)
    })

    it('searches all contacts, not only the rendered rows', async () => {
      listContacts.mockResolvedValue(many(250))
      mountContacts()
      await flushPromises()

      await search('user249@')
      expect(wrapper.findAll('tbody tr')).toHaveLength(1)
      expect(row('user249@example.org')).toBeTruthy()
    })

    it('starts at 100 rows again when the search changes', async () => {
      listContacts.mockResolvedValue(many(250))
      mountContacts()
      await flushPromises()

      await showMore().trigger('click')
      await search('user')
      expect(wrapper.findAll('tbody tr')).toHaveLength(100)
    })

    it('shows a newly created contact on top, inside the first page', async () => {
      listContacts.mockResolvedValue(many(150))
      createContact.mockResolvedValue({ id: 'c-new', email: 'new@example.org', segments: [] })
      mountContacts()
      await flushPromises()
      await clickAdd()
      await panelInputs()[0].setValue('new@example.org')
      await panelDialog().find('form').trigger('submit')
      await flushPromises()

      expect(wrapper.find('tbody tr').text()).toContain('new@example.org')
    })

    it('shows no button for short lists', async () => {
      mountContacts()
      await flushPromises()
      expect(showMore().exists()).toBe(false)
    })

    it('labels the button in German', async () => {
      listContacts.mockResolvedValue(many(150))
      mountContacts('de')
      await flushPromises()
      expect(showMore().text()).toBe('Weitere 50 anzeigen')
      expect(wrapper.find('[data-testid="shown-count"]').text()).toBe('100 von 150 Kontakten')
    })
  })

  describe('search', () => {
    it('filters contacts by email', async () => {
      mountContacts()
      await flushPromises()
      await search('alice')

      expect(wrapper.text()).toContain('alice@example.org')
      expect(wrapper.text()).not.toContain('bob@example.org')
      expect(wrapper.text()).not.toContain('carol@example.de')
    })

    it('filters contacts by name', async () => {
      mountContacts()
      await flushPromises()
      await search('Carol')

      expect(wrapper.text()).toContain('carol@example.de')
      expect(wrapper.text()).not.toContain('alice@example.org')
    })

    it('has an accessible name', async () => {
      mountContacts()
      await flushPromises()
      expect(wrapper.find('input[type="search"]').attributes('aria-label')).toBe('Search contacts')
    })

    it('shows one "no results" line without a hit, not the empty state and no table', async () => {
      mountContacts()
      await flushPromises()
      await search('nobody-here')

      const line = wrapper.find('[data-testid="no-results"]')
      expect(line.exists()).toBe(true)
      expect(line.text()).toContain('nobody-here')
      expect(wrapper.findComponent(EmptyState).exists()).toBe(false)
      expect(wrapper.find('table').exists()).toBe(false)
      // The page actions stay available while searching.
      expect(wrapper.find('[data-testid="add-contact-btn"]').exists()).toBe(true)
    })
  })

  describe('side panel', () => {
    it('"Add Contact" opens the panel empty while the list stays visible', async () => {
      mountContacts()
      await flushPromises()
      await clickAdd()

      expect(panel().props('show')).toBe(true)
      expect(panel().props('title')).toBe('Add Contact')
      expect(panelInputs().map((i) => i.element.value)).toEqual(['', ''])
      expect(wrapper.find('table').text()).toContain('alice@example.org')
    })

    it('"Add Contact" opens an empty form after an edit was cancelled', async () => {
      mountContacts()
      await flushPromises()
      await row('alice@example.org').find('[data-testid="edit-btn"]').trigger('click')
      expect(panelInputs()[0].element.value).toBe('alice@example.org')

      await panelDialog().findAll('button').find((b) => b.text() === 'Cancel').trigger('click')
      expect(panel().props('show')).toBe(false)

      await clickAdd()
      expect(panel().props('title')).toBe('Add Contact')
      expect(panelInputs().map((i) => i.element.value)).toEqual(['', ''])
    })

    it('creating a contact calls the API, adds it to the list and closes the panel', async () => {
      createContact.mockResolvedValue({
        id: 'c-new',
        email: 'new@example.org',
        name: 'New Person',
        segments: [],
        unsubscribed: false,
        consent_source: null,
        created_at: '2024-04-01T00:00:00Z',
      })
      mountContacts()
      await flushPromises()
      await clickAdd()
      await panelInputs()[0].setValue('new@example.org')
      await panelInputs()[1].setValue('New Person')
      await panelDialog().find('form').trigger('submit')
      await flushPromises()

      expect(createContact).toHaveBeenCalledWith({ email: 'new@example.org', name: 'New Person' })
      expect(wrapper.find('table').text()).toContain('new@example.org')
      expect(panel().props('show')).toBe(false)
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Contact added')
    })

    it('sends no name when the name stays empty', async () => {
      createContact.mockResolvedValue({ id: 'c-x', email: 'x@example.org', segments: [] })
      mountContacts()
      await flushPromises()
      await clickAdd()
      await panelInputs()[0].setValue('x@example.org')
      await panelDialog().find('form').trigger('submit')
      await flushPromises()
      expect(createContact).toHaveBeenCalledWith({ email: 'x@example.org', name: undefined })
    })

    it('keeps the panel open when creating fails', async () => {
      createContact.mockRejectedValue({ response: { data: { error_description: 'Duplicate email' } } })
      mountContacts()
      await flushPromises()
      await clickAdd()
      await panelDialog().find('form').trigger('submit')
      await flushPromises()

      expect(createContact).toHaveBeenCalled()
      expect(panel().props('show')).toBe(true)
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Duplicate email')
    })

    it('edit opens the panel pre-filled and saving updates the row', async () => {
      updateContact.mockResolvedValue({ id: 'c-2', email: 'bob@example.org', name: 'Robert' })
      mountContacts()
      await flushPromises()
      await row('bob@example.org').find('[data-testid="edit-btn"]').trigger('click')

      expect(panel().props('title')).toBe('Edit Contact')
      expect(panel().props('submitLabel')).toBe('Save')
      expect(panelInputs().map((i) => i.element.value)).toEqual(['bob@example.org', 'Bob'])

      await panelInputs()[1].setValue('Robert')
      await panelDialog().find('form').trigger('submit')
      await flushPromises()

      expect(updateContact).toHaveBeenCalledWith('c-2', { email: 'bob@example.org', name: 'Robert' })
      expect(row('bob@example.org').text()).toContain('Robert')
      // Fields the API did not send back stay as they were.
      expect(row('bob@example.org').text()).toContain('Unsubscribed')
      expect(panel().props('show')).toBe(false)
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Contact updated')
    })

    it('keeps the panel open and the row unchanged when saving fails', async () => {
      updateContact.mockRejectedValue(new Error('boom'))
      mountContacts()
      await flushPromises()
      await row('bob@example.org').find('[data-testid="edit-btn"]').trigger('click')
      await panelInputs()[1].setValue('Robert')
      await panelDialog().find('form').trigger('submit')
      await flushPromises()

      expect(panel().props('show')).toBe(true)
      expect(row('bob@example.org').text()).not.toContain('Robert')
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to update contact')
    })
  })

  describe('row actions', () => {
    it('offers edit and delete in a row menu for phones, named after the contact', async () => {
      mountContacts()
      await flushPromises()
      const menu = row('alice@example.org').findComponent(RowMenu)
      expect(menu.props('label')).toBe('Actions for alice@example.org')
      expect(menu.props('items').map((i) => [i.label, Boolean(i.danger)])).toEqual([
        ['Edit', false],
        ['Delete', true],
      ])
    })

    it('hides the inline buttons where the row menu shows', async () => {
      mountContacts()
      await flushPromises()
      const inline = row('alice@example.org').find('[data-testid="edit-btn"]').element.parentElement
      expect(inline.className).toContain('@max-3xl:hidden')
      expect(inline.className).toContain('[@media(hover:none)]:hidden')
    })

    it('draws the inline buttons with the shared row-button classes', async () => {
      mountContacts()
      await flushPromises()
      const classes = (danger) => rowActionClasses(danger).join(' ').split(/\s+/).sort()
      expect(row('alice@example.org').find('[data-testid="edit-btn"]').classes().sort()).toEqual(classes(false))
      expect(row('alice@example.org').find('[data-testid="delete-btn"]').classes().sort()).toEqual(classes(true))
    })

    it('names the inline buttons after the contact', async () => {
      mountContacts()
      await flushPromises()
      expect(row('alice@example.org').find('[data-testid="edit-btn"]').attributes('aria-label')).toBe('Edit alice@example.org')
      expect(row('alice@example.org').find('[data-testid="delete-btn"]').attributes('aria-label')).toBe(
        'Delete alice@example.org',
      )
    })

    it('the row menu edit item opens the panel pre-filled', async () => {
      mountContacts()
      await flushPromises()
      row('carol@example.de').findComponent(RowMenu).props('items')[0].onSelect()
      await flushPromises()
      expect(panel().props('show')).toBe(true)
      expect(panelInputs()[0].element.value).toBe('carol@example.de')
    })

    it('the row menu delete item deletes after confirmation', async () => {
      deleteContact.mockResolvedValue()
      mountContacts()
      await flushPromises()
      row('carol@example.de').findComponent(RowMenu).props('items')[1].onSelect()
      await flushPromises()
      expect(deleteContact).toHaveBeenCalledWith('c-3')
      expect(wrapper.text()).not.toContain('carol@example.de')
    })

    it('delete button shows confirm dialog and removes contact', async () => {
      deleteContact.mockResolvedValue()
      mountContacts()
      await flushPromises()
      await row('alice@example.org').find('[data-testid="delete-btn"]').trigger('click')
      await flushPromises()

      expect(mockConfirm).toHaveBeenCalledWith({
        title: 'Delete alice@example.org?',
        description: 'This action cannot be undone.',
      })
      expect(wrapper.text()).not.toContain('alice@example.org')
      expect(wrapper.text()).toContain('bob@example.org')
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Contact deleted')
    })

    it('keeps the contact when deleting fails', async () => {
      deleteContact.mockRejectedValue(new Error('Server error'))
      mountContacts()
      await flushPromises()
      await row('alice@example.org').find('[data-testid="delete-btn"]').trigger('click')
      await flushPromises()

      expect(deleteContact).toHaveBeenCalled()
      expect(wrapper.text()).toContain('alice@example.org')
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to delete contact')
    })

    it('does not delete contact when confirm is cancelled', async () => {
      mockConfirm.mockResolvedValue(false)
      mountContacts()
      await flushPromises()
      await row('alice@example.org').find('[data-testid="delete-btn"]').trigger('click')
      await flushPromises()

      expect(mockConfirm).toHaveBeenCalled()
      expect(deleteContact).not.toHaveBeenCalled()
      expect(wrapper.text()).toContain('alice@example.org')
    })
  })

  describe('import', () => {
    async function openImport(text, segment) {
      mountContacts()
      await flushPromises()
      await wrapper.find('[data-testid="import-btn"]').trigger('click')
      await wrapper.find('[data-testid="import-textarea"] textarea').setValue(text)
      if (segment) await importDialog().find('select').setValue(segment)
      await wrapper.find('[data-testid="import-form"]').trigger('submit')
      await flushPromises()
    }

    it('opens a dialog, not the side panel', async () => {
      mountContacts()
      await flushPromises()
      await wrapper.find('[data-testid="import-btn"]').trigger('click')

      expect(importDialog().props('show')).toBe(true)
      expect(importDialog().props('title')).toBe('Import Contacts')
      expect(panel().props('show')).toBe(false)
    })

    it('sends a wrapped payload with the contacts key and reloads the list', async () => {
      importContacts.mockResolvedValue({ imported: 1, skipped: 0 })
      await openImport('test@example.org,Test User')

      expect(importContacts).toHaveBeenCalledWith({ contacts: [{ email: 'test@example.org', name: 'Test User' }] })
      expect(listContacts).toHaveBeenCalledTimes(2)
      expect(importDialog().props('show')).toBe(false)
      expect(useToastStore().add).toHaveBeenCalledWith('success', '1 imported, 0 skipped')
    })

    it('CSV import adds the chosen segment exactly once per row', async () => {
      importContacts.mockResolvedValue({ imported: 2, skipped: 0 })
      await openImport('alice@example.org,Alice\nbob@example.org,Bob', 'seg-1')

      const payload = importContacts.mock.calls[0][0]
      expect(payload.contacts).toHaveLength(2)
      // Exactly one membership — not [seg-1, seg-1] from a double add.
      for (const entry of payload.contacts) expect(entry.segments).toEqual(['seg-1'])
    })

    it('JSON import with a chosen segment still adds it exactly once', async () => {
      importContacts.mockResolvedValue({ imported: 1, skipped: 0 })
      await openImport(JSON.stringify([{ email: 'jane@example.org' }]), 'seg-2')

      expect(importContacts.mock.calls[0][0].contacts[0].segments).toEqual(['seg-2'])
    })

    it('keeps the dialog open when the import fails', async () => {
      importContacts.mockRejectedValue({ response: { data: { error_description: 'Bad CSV' } } })
      await openImport('bad@example.org')

      expect(importContacts).toHaveBeenCalled()
      expect(importDialog().props('show')).toBe(true)
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Bad CSV')
    })
  })

  describe('loading and empty', () => {
    it('shows skeleton loading state', () => {
      listContacts.mockReturnValue(new Promise(() => {}))
      mountContacts()

      expect(wrapper.findComponent(AdminTable).props('loading')).toBe(true)
      expect(wrapper.find('.animate-pulse').exists()).toBe(true)
      expect(wrapper.findComponent(EmptyState).exists()).toBe(false)
    })

    it('shows an empty state with import and create, and no table, when the tenant has no contacts', async () => {
      listContacts.mockResolvedValue([])
      mountContacts()
      await flushPromises()

      const empty = wrapper.findComponent(EmptyState)
      expect(empty.find('h2').text()).toBe('Your recipients appear here')
      expect(empty.find('p').text()).not.toBe('')
      expect(empty.find('[data-testid="import-btn"]').exists()).toBe(true)
      expect(empty.find('[data-testid="add-contact-btn"]').exists()).toBe(true)
      expect(wrapper.find('table').exists()).toBe(false)
      expect(wrapper.find('input[type="search"]').exists()).toBe(false)
      // One set of actions: the header's give way to the empty state's.
      expect(wrapper.findAll('[data-testid="add-contact-btn"]')).toHaveLength(1)
    })

    it('the empty state create button opens the panel and its import button the dialog', async () => {
      listContacts.mockResolvedValue([])
      mountContacts()
      await flushPromises()

      await clickAdd()
      expect(panel().props('show')).toBe(true)
      await panelDialog().findAll('button').find((b) => b.text() === 'Cancel').trigger('click')
      await wrapper.find('[data-testid="import-btn"]').trigger('click')
      expect(importDialog().props('show')).toBe(true)
    })

    it('shows an error toast and a load error with retry, not the empty state, when the list fails to load', async () => {
      listContacts.mockRejectedValueOnce(new Error('Network error'))
      mountContacts()
      await flushPromises()

      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to load contacts')
      const alert = wrapper.find('[role="alert"]')
      expect(alert.text()).toContain('Contacts could not be loaded.')
      expect(wrapper.findComponent(EmptyState).exists()).toBe(false)
      expect(wrapper.find('table').exists()).toBe(false)
      expect(wrapper.findComponent(PageHeader).find('[data-testid="add-contact-btn"]').exists()).toBe(false)

      await alert.find('button').trigger('click')
      await flushPromises()
      expect(listContacts).toHaveBeenCalledTimes(2)
      expect(wrapper.find('[role="alert"]').exists()).toBe(false)
      expect(wrapper.findComponent(AdminTable).exists()).toBe(true)
      expect(row('bob@example.org').exists()).toBe(true)
    })

    it('says in German that the contacts could not be loaded', async () => {
      listContacts.mockRejectedValueOnce(new Error('Network error'))
      mountContacts('de')
      await flushPromises()

      const alert = wrapper.find('[role="alert"]')
      expect(alert.text()).toContain('Die Kontakte konnten nicht geladen werden.')
      expect(alert.find('button').text()).toBe('Erneut versuchen')
    })
  })

  it('speaks German', async () => {
    mountContacts('de')
    await flushPromises()

    expect(wrapper.find('h1').text()).toBe('Kontakte')
    expect(wrapper.find('[data-testid="add-contact-btn"]').text()).toBe('Kontakt anlegen')
    expect(wrapper.find('th').text()).toBe('E-Mail')
    expect(row('bob@example.org').text()).toContain('abgemeldet')
    await row('bob@example.org').find('[data-testid="edit-btn"]').trigger('click')
    expect(panel().props('title')).toBe('Kontakt bearbeiten')
  })
})
