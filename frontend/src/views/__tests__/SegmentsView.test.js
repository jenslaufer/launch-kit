import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import SegmentsView from '../SegmentsView.vue'
import SidePanel from '../../components/SidePanel.vue'
import AdminTable from '../../components/AdminTable.vue'
import EmptyState from '../../components/EmptyState.vue'
import PageHeader from '../../components/PageHeader.vue'
import RowMenu from '../../components/RowMenu.vue'
import { useToastStore } from '../../stores/toast.js'
import { testI18n } from '../../test/i18n.js'

vi.mock('../../api/segments.js', () => ({
  listSegments: vi.fn(),
  getSegment: vi.fn(),
  createSegment: vi.fn(),
  updateSegment: vi.fn(),
  deleteSegment: vi.fn(),
  addContactToSegment: vi.fn(),
  removeContactFromSegment: vi.fn(),
}))

const mockConfirm = vi.fn().mockResolvedValue(true)

vi.mock('../../composables/useConfirm.js', () => ({
  useConfirm: () => ({
    confirm: mockConfirm,
  }),
}))

vi.mock('vue-router', async (importOriginal) => ({
  ...(await importOriginal()),
  useRoute: () => ({ path: '/segments', meta: { titleKey: 'nav.segments' } }),
}))

import {
  listSegments,
  getSegment,
  createSegment,
  updateSegment,
  deleteSegment,
  removeContactFromSegment,
} from '../../api/segments.js'

const SEGMENTS = [
  {
    id: 'seg-1',
    name: 'Newsletter',
    description: 'Monthly newsletter subscribers',
    contact_count: 42,
    created_at: '2024-01-01T00:00:00Z',
  },
  {
    id: 'seg-2',
    name: 'VIP',
    description: '',
    contact_count: 1,
    created_at: '2024-02-01T00:00:00Z',
  },
]

const MEMBERS = [
  { id: 'c-1', email: 'alice@example.org', name: 'Alice' },
  { id: 'c-2', email: 'bob@example.de', name: '' },
]

let wrapper

function mountSegments(locale) {
  wrapper = mount(SegmentsView, {
    global: {
      plugins: [
        createTestingPinia({ createSpy: vi.fn, initialState: { tenant: { selectedSlug: 'acme' } } }),
        ...(locale ? [testI18n(locale)] : []),
      ],
      stubs: { Teleport: true },
    },
    attachTo: document.body,
  })
  return wrapper
}

const panel = () => wrapper.findComponent(SidePanel)
const panelDialog = () => panel().find('[role="dialog"]')
const panelField = (i) => panelDialog().findAll('input, textarea')[i]
const submitPanel = async () => {
  await panelDialog().find('form').trigger('submit')
  await flushPromises()
}
const row = (name) => wrapper.findAll('tbody tr').find((tr) => tr.findAll('td')[0]?.text().includes(name))
const clickAdd = () => wrapper.find('[data-testid="add-segment-btn"]').trigger('click')

describe('SegmentsView', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    listSegments.mockResolvedValue(structuredClone(SEGMENTS))
    getSegment.mockResolvedValue({ ...SEGMENTS[0], contacts: structuredClone(MEMBERS) })
    mockConfirm.mockResolvedValue(true)
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
  })

  it('renders its own page header with the route title, the tenant and the create action', async () => {
    mountSegments()
    await flushPromises()
    const header = wrapper.findComponent(PageHeader)
    expect(header.find('h1').text()).toBe('Segments')
    expect(header.props('context')).toContain('acme')
    expect(header.find('[data-testid="add-segment-btn"]').text()).toBe('New Segment')
  })

  it('renders segment list from API', async () => {
    mountSegments()
    await flushPromises()
    expect(wrapper.text()).toContain('Newsletter')
    expect(wrapper.text()).toContain('VIP')
    expect(row('Newsletter').text()).toContain('Monthly newsletter subscribers')
    expect(row('VIP').findAll('td')[1].text()).toBe('—')
  })

  it('shows the contact count, worded for the phone line', async () => {
    mountSegments()
    await flushPromises()
    const count = (name) => row(name).find('[data-testid="contact-count"]')
    expect(count('Newsletter').text()).toContain('42')
    expect(count('Newsletter').text()).toContain('42 contacts')
    expect(count('VIP').text()).toContain('1 contact')
  })

  it('marks the cells for the phone layout: name as title, description and count as meta, actions', async () => {
    mountSegments()
    await flushPromises()
    const cells = row('Newsletter').findAll('td')
    expect(cells[0].attributes('data-phone')).toBe('title')
    expect(cells[1].attributes('data-phone')).toBe('meta')
    expect(cells[2].attributes('data-phone')).toBe('meta')
    expect(cells[3].attributes('data-phone')).toBeUndefined()
    expect(cells.at(-1).attributes('data-phone')).toBe('actions')
  })

  describe('contacts of a segment', () => {
    const toggle = (name) => row(name).find('[data-testid="expand-btn"]')
    const members = () => wrapper.find('[data-testid="segment-contacts"]')

    it('the name button expands the row and loads its contacts', async () => {
      mountSegments()
      await flushPromises()
      expect(toggle('Newsletter').attributes('aria-expanded')).toBe('false')
      await toggle('Newsletter').trigger('click')
      await flushPromises()

      expect(getSegment).toHaveBeenCalledWith('seg-1')
      expect(toggle('Newsletter').attributes('aria-expanded')).toBe('true')
      expect(members().attributes('id')).toBe(toggle('Newsletter').attributes('aria-controls'))
      expect(members().text()).toContain('alice@example.org')
      expect(members().text()).toContain('bob@example.de')
    })

    it('a click anywhere on the row toggles it, as before', async () => {
      mountSegments()
      await flushPromises()
      await row('Newsletter').findAll('td')[2].trigger('click')
      await flushPromises()
      expect(members().exists()).toBe(true)
      await row('Newsletter').findAll('td')[2].trigger('click')
      expect(members().exists()).toBe(false)
      expect(getSegment).toHaveBeenCalledTimes(1)
    })

    it('clicks on the row actions do not toggle the row', async () => {
      mountSegments()
      await flushPromises()
      await row('Newsletter').find('[data-testid="edit-btn"]').trigger('click')
      expect(getSegment).not.toHaveBeenCalled()
    })

    it('says so when the segment has no contacts', async () => {
      getSegment.mockResolvedValue({ ...SEGMENTS[1], contacts: [] })
      mountSegments()
      await flushPromises()
      await toggle('VIP').trigger('click')
      await flushPromises()
      expect(members().text()).toContain('No contacts in this segment')
    })

    it('toasts when the contacts fail to load', async () => {
      getSegment.mockRejectedValue(new Error('boom'))
      mountSegments()
      await flushPromises()
      await toggle('Newsletter').trigger('click')
      await flushPromises()
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to load segment contacts')
    })

    describe('answers that arrive late', () => {
      function deferred() {
        let resolve
        let reject
        const promise = new Promise((res, rej) => {
          resolve = res
          reject = rej
        })
        return { promise, resolve, reject }
      }
      const B_MEMBERS = [{ id: 'c-9', email: 'vip@example.de', name: 'Vera' }]
      let answers

      beforeEach(async () => {
        answers = { 'seg-1': deferred(), 'seg-2': deferred() }
        getSegment.mockImplementation((id) => answers[id].promise)
        mountSegments()
        await flushPromises()
      })

      it("segment A's late answer does not fill segment B's row", async () => {
        await toggle('Newsletter').trigger('click')
        await toggle('VIP').trigger('click')
        answers['seg-2'].resolve({ ...SEGMENTS[1], contacts: B_MEMBERS })
        await flushPromises()
        answers['seg-1'].resolve({ ...SEGMENTS[0], contacts: structuredClone(MEMBERS) })
        await flushPromises()

        expect(toggle('VIP').attributes('aria-expanded')).toBe('true')
        expect(members().text()).toContain('vip@example.de')
        expect(members().text()).not.toContain('alice@example.org')
      })

      it("segment A's late answer neither fills B's row nor ends B's loading state", async () => {
        await toggle('Newsletter').trigger('click')
        await toggle('VIP').trigger('click')
        answers['seg-1'].resolve({ ...SEGMENTS[0], contacts: structuredClone(MEMBERS) })
        await flushPromises()
        expect(members().text()).not.toContain('alice@example.org')
        expect(members().text()).not.toContain('No contacts in this segment')

        answers['seg-2'].resolve({ ...SEGMENTS[1], contacts: B_MEMBERS })
        await flushPromises()
        expect(members().text()).toContain('vip@example.de')
      })

      it("segment A's late failure shows no toast while B is open", async () => {
        await toggle('Newsletter').trigger('click')
        await toggle('VIP').trigger('click')
        answers['seg-1'].reject(new Error('boom'))
        await flushPromises()
        expect(useToastStore().add).not.toHaveBeenCalled()
      })

      it('a failure for a row that was closed shows no toast', async () => {
        await toggle('Newsletter').trigger('click')
        await toggle('Newsletter').trigger('click')
        answers['seg-1'].reject(new Error('boom'))
        await flushPromises()
        expect(useToastStore().add).not.toHaveBeenCalled()
        expect(members().exists()).toBe(false)
      })
    })

    it('removes a contact from the segment after confirmation and lowers the count', async () => {
      removeContactFromSegment.mockResolvedValue()
      mountSegments()
      await flushPromises()
      await toggle('Newsletter').trigger('click')
      await flushPromises()

      const remove = members().find('[data-testid="remove-contact-btn"]')
      expect(remove.text()).toBe('Remove')
      expect(remove.attributes('aria-label')).toBe('Remove alice@example.org from segment')
      await remove.trigger('click')
      await flushPromises()

      expect(mockConfirm).toHaveBeenCalledWith({
        title: 'Remove alice@example.org from segment?',
        description: 'The contact will not be deleted.',
      })
      expect(removeContactFromSegment).toHaveBeenCalledWith('seg-1', 'c-1')
      expect(members().text()).not.toContain('alice@example.org')
      expect(row('Newsletter').find('[data-testid="contact-count"]').text()).toContain('41')
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Contact removed from segment')
    })

    it('keeps the contact when removing fails or is cancelled', async () => {
      mountSegments()
      await flushPromises()
      await toggle('Newsletter').trigger('click')
      await flushPromises()

      mockConfirm.mockResolvedValueOnce(false)
      await members().find('[data-testid="remove-contact-btn"]').trigger('click')
      await flushPromises()
      expect(removeContactFromSegment).not.toHaveBeenCalled()

      removeContactFromSegment.mockRejectedValue(new Error('boom'))
      await members().find('[data-testid="remove-contact-btn"]').trigger('click')
      await flushPromises()
      expect(members().text()).toContain('alice@example.org')
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to remove contact')
    })
  })

  describe('side panel', () => {
    it('"New Segment" opens the panel empty while the list stays visible', async () => {
      mountSegments()
      await flushPromises()
      await clickAdd()

      expect(panel().props('show')).toBe(true)
      expect(panel().props('title')).toBe('New Segment')
      expect(panel().props('submitLabel')).toBe('Create Segment')
      expect([panelField(0), panelField(1)].map((f) => f.element.value)).toEqual(['', ''])
      expect(panelField(0).attributes('placeholder')).toBe('Newsletter subscribers')
      expect(panelField(1).attributes('placeholder')).toBe('Optional description')
      expect(wrapper.find('table').text()).toContain('Newsletter')
    })

    it('creating a segment calls the API, adds it to the list and closes the panel', async () => {
      createSegment.mockResolvedValue({
        id: 'seg-3',
        name: 'Early Adopters',
        description: '',
        contact_count: 0,
        created_at: '2024-03-01T00:00:00Z',
      })
      mountSegments()
      await flushPromises()
      await clickAdd()
      await panelField(0).setValue('Early Adopters')
      await submitPanel()

      expect(createSegment).toHaveBeenCalledWith({ name: 'Early Adopters', description: '' })
      expect(wrapper.find('table').text()).toContain('Early Adopters')
      expect(panel().props('show')).toBe(false)
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Segment created')
    })

    it('keeps the panel open when creating fails', async () => {
      createSegment.mockRejectedValue({ response: { data: { error_description: 'segment already exists' } } })
      mountSegments()
      await flushPromises()
      await clickAdd()
      await panelField(0).setValue('Newsletter')
      await submitPanel()

      expect(panel().props('show')).toBe(true)
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'segment already exists')
    })

    it('edit opens the panel pre-filled and saving updates the row', async () => {
      updateSegment.mockResolvedValue({ ...SEGMENTS[0], name: 'Newsletter Updated' })
      mountSegments()
      await flushPromises()
      await row('Newsletter').find('[data-testid="edit-btn"]').trigger('click')

      expect(panel().props('title')).toBe('Edit Segment')
      expect(panel().props('submitLabel')).toBe('Save Changes')
      expect([panelField(0), panelField(1)].map((f) => f.element.value)).toEqual([
        'Newsletter',
        'Monthly newsletter subscribers',
      ])
      await panelField(0).setValue('Newsletter Updated')
      await submitPanel()

      expect(updateSegment).toHaveBeenCalledWith('seg-1', {
        name: 'Newsletter Updated',
        description: 'Monthly newsletter subscribers',
      })
      expect(row('Newsletter Updated').text()).toContain('42')
      expect(panel().props('show')).toBe(false)
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Segment updated')
    })

    it('"New Segment" opens an empty form after an edit was cancelled', async () => {
      mountSegments()
      await flushPromises()
      await row('Newsletter').find('[data-testid="edit-btn"]').trigger('click')
      await panelDialog().findAll('button').find((b) => b.text() === 'Cancel').trigger('click')
      expect(panel().props('show')).toBe(false)

      await clickAdd()
      expect(panel().props('title')).toBe('New Segment')
      expect([panelField(0), panelField(1)].map((f) => f.element.value)).toEqual(['', ''])
    })

    it('keeps the panel open while a save runs, so a late answer cannot hit another record', async () => {
      let finish
      updateSegment.mockReturnValue(new Promise((res) => (finish = res)))
      mountSegments()
      await flushPromises()
      await row('Newsletter').find('[data-testid="edit-btn"]').trigger('click')
      panelDialog().find('form').trigger('submit')
      await flushPromises()

      panel().vm.$emit('update:show', false)
      await flushPromises()
      expect(panel().props('show')).toBe(true)

      finish({ ...SEGMENTS[0], name: 'Renamed' })
      await flushPromises()
      expect(panel().props('show')).toBe(false)
      expect(row('Renamed')).toBeDefined()
    })

    it('keeps the panel open and the row unchanged when saving fails', async () => {
      updateSegment.mockRejectedValue(new Error('boom'))
      mountSegments()
      await flushPromises()
      await row('Newsletter').find('[data-testid="edit-btn"]').trigger('click')
      await panelField(0).setValue('Changed')
      await submitPanel()

      expect(panel().props('show')).toBe(true)
      expect(row('Changed')).toBeUndefined()
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to update segment')
    })
  })

  describe('row actions', () => {
    it('offers edit and delete in a row menu for phones, named after the segment', async () => {
      mountSegments()
      await flushPromises()
      const menu = row('Newsletter').findComponent(RowMenu)
      expect(menu.props('label')).toBe('Actions for Newsletter')
      expect(menu.props('items').map((i) => [i.label, Boolean(i.danger)])).toEqual([
        ['Edit', false],
        ['Delete', true],
      ])
    })

    it('hides the inline buttons where the row menu shows and names them', async () => {
      mountSegments()
      await flushPromises()
      const edit = row('Newsletter').find('[data-testid="edit-btn"]')
      expect(edit.element.parentElement.className).toContain('@max-3xl:hidden')
      expect(edit.element.parentElement.className).toContain('[@media(hover:none)]:hidden')
      expect(edit.attributes('aria-label')).toBe('Edit Newsletter')
      expect(row('Newsletter').find('[data-testid="delete-btn"]').attributes('aria-label')).toBe('Delete Newsletter')
    })

    it('the row menu edit item opens the panel pre-filled', async () => {
      mountSegments()
      await flushPromises()
      row('VIP').findComponent(RowMenu).props('items')[0].onSelect()
      await flushPromises()
      expect(panel().props('show')).toBe(true)
      expect(panelField(0).element.value).toBe('VIP')
    })

    it('delete asks for confirmation and removes the segment', async () => {
      deleteSegment.mockResolvedValue()
      mountSegments()
      await flushPromises()
      await row('VIP').find('[data-testid="delete-btn"]').trigger('click')
      await flushPromises()

      expect(mockConfirm).toHaveBeenCalledWith({
        title: 'Delete "VIP"?',
        description:
          'This segment has 1 contact(s). Deleting it will remove them from the segment but not delete the contacts.',
      })
      expect(deleteSegment).toHaveBeenCalledWith('seg-2')
      expect(row('VIP')).toBeUndefined()
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Segment deleted')
    })

    it('an empty segment gets the plain warning', async () => {
      listSegments.mockResolvedValue([{ ...SEGMENTS[1], contact_count: 0 }])
      mountSegments()
      await flushPromises()
      row('VIP').findComponent(RowMenu).props('items')[1].onSelect()
      await flushPromises()
      expect(mockConfirm).toHaveBeenCalledWith({ title: 'Delete "VIP"?', description: 'This action cannot be undone.' })
    })

    it('keeps the segment when deleting fails', async () => {
      deleteSegment.mockRejectedValue(new Error('boom'))
      mountSegments()
      await flushPromises()
      await row('VIP').find('[data-testid="delete-btn"]').trigger('click')
      await flushPromises()
      expect(row('VIP')).toBeDefined()
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to delete segment')
    })
  })

  describe('loading, empty and error', () => {
    it('shows skeleton loading state', () => {
      listSegments.mockReturnValue(new Promise(() => {}))
      mountSegments()
      expect(wrapper.findComponent(AdminTable).props('loading')).toBe(true)
      expect(wrapper.find('.animate-pulse').exists()).toBe(true)
    })

    it('shows an empty state with the create action and no table when there are no segments', async () => {
      listSegments.mockResolvedValue([])
      mountSegments()
      await flushPromises()

      const empty = wrapper.findComponent(EmptyState)
      expect(empty.find('h2').text()).toBe('No segments yet')
      expect(empty.find('[data-testid="add-segment-btn"]').exists()).toBe(true)
      expect(wrapper.find('table').exists()).toBe(false)
      expect(wrapper.findAll('[data-testid="add-segment-btn"]')).toHaveLength(1)

      await clickAdd()
      expect(panel().props('show')).toBe(true)
    })

    it('shows an error with a retry, not the empty state, when the list fails to load', async () => {
      listSegments.mockRejectedValueOnce(new Error('Network error'))
      mountSegments()
      await flushPromises()

      const alert = wrapper.find('[role="alert"]')
      expect(alert.text()).toContain('Segments could not be loaded.')
      expect(wrapper.findComponent(EmptyState).exists()).toBe(false)
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to load segments')

      await alert.find('button').trigger('click')
      await flushPromises()
      expect(wrapper.find('[role="alert"]').exists()).toBe(false)
      expect(wrapper.text()).toContain('Newsletter')
    })
  })

  it('speaks German', async () => {
    mountSegments('de')
    await flushPromises()
    expect(wrapper.find('h1').text()).toBe('Segmente')
    expect(wrapper.find('[data-testid="add-segment-btn"]').text()).toBe('Segment anlegen')
    expect(row('Newsletter').find('[data-testid="contact-count"]').text()).toContain('42 Kontakte')
    await row('Newsletter').find('[data-testid="edit-btn"]').trigger('click')
    expect(panel().props('title')).toBe('Segment bearbeiten')
  })
})
