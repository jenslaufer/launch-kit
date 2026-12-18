import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, RouterLinkStub } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import CampaignsView from '../CampaignsView.vue'
import AdminTable from '../../components/AdminTable.vue'
import EmptyState from '../../components/EmptyState.vue'
import PageHeader from '../../components/PageHeader.vue'
import StatusBadge from '../../components/StatusBadge.vue'
import RowMenu from '../../components/RowMenu.vue'
import { useToastStore } from '../../stores/toast.js'
import { testI18n } from '../../test/i18n.js'

vi.mock('../../api/campaigns.js', () => ({
  listCampaigns: vi.fn(),
  deleteCampaign: vi.fn(),
  sendCampaign: vi.fn(),
}))

const mockConfirm = vi.fn().mockResolvedValue(true)

vi.mock('../../composables/useConfirm.js', () => ({
  useConfirm: () => ({
    confirm: mockConfirm,
  }),
}))

const { push } = vi.hoisted(() => ({ push: vi.fn() }))

vi.mock('vue-router', async (importOriginal) => ({
  ...(await importOriginal()),
  useRoute: () => ({ path: '/campaigns', meta: { titleKey: 'nav.campaigns' } }),
  useRouter: () => ({ push }),
}))

import { listCampaigns, deleteCampaign, sendCampaign } from '../../api/campaigns.js'

const base = {
  from_name: 'Example Shop',
  from_email: 'hello@example.org',
  created_at: '2024-01-01T00:00:00Z',
}

const CAMPAIGNS = [
  { ...base, id: 'camp-1', mail_id: 'mail-1', subject: 'Welcome Email', status: 'draft', total: null, opened: null, sent_at: null },
  { ...base, id: 'camp-2', mail_id: 'mail-2', subject: 'Monthly Update', status: 'sending', total: 100, opened: 0, tracking_consented: 0, sent_at: null },
  { ...base, id: 'camp-3', mail_id: 'mail-1', subject: 'Spring News', status: 'sent', total: 100, opened: 42, tracking_consented: 60, sent_at: '2024-03-01T00:00:00Z' },
  { ...base, id: 'camp-4', mail_id: 'mail-2', subject: 'Broken Run', status: 'failed', total: 0, opened: 0, sent_at: null },
]

let wrapper

function mountCampaigns(locale) {
  wrapper = mount(CampaignsView, {
    global: {
      plugins: [createTestingPinia({ createSpy: vi.fn }), ...(locale ? [testI18n(locale)] : [])],
      stubs: { RouterLink: RouterLinkStub, Teleport: true },
    },
    attachTo: document.body,
  })
  return wrapper
}

const row = (subject) => wrapper.findAll('tbody tr').find((tr) => tr.text().includes(subject))
const button = (r, name) => r.find(`button[aria-label="${name}"]`)
const link = (r, name) => r.findAllComponents(RouterLinkStub).find((l) => l.attributes('aria-label') === name)

describe('CampaignsView', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    listCampaigns.mockImplementation(() => Promise.resolve(structuredClone(CAMPAIGNS)))
    mockConfirm.mockResolvedValue(true)
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
  })

  it('renders its own page header with the route title', async () => {
    mountCampaigns()
    await flushPromises()
    expect(wrapper.findComponent(PageHeader).find('h1').text()).toBe('Campaigns')
  })

  it('renders the campaign list from the API, sender name and address', async () => {
    mountCampaigns()
    await flushPromises()
    expect(wrapper.findAll('tbody tr')).toHaveLength(4)
    expect(row('Welcome Email').text()).toContain('Example Shop')
    expect(row('Welcome Email').text()).toContain('hello@example.org')
  })

  it('shows the status as a status badge with a tone per status', async () => {
    mountCampaigns()
    await flushPromises()
    const tone = (subject) => row(subject).findComponent(StatusBadge)
    expect([tone('Welcome Email'), tone('Monthly Update'), tone('Spring News'), tone('Broken Run')].map((b) => [b.text(), b.props('tone')])).toEqual([
      ['Draft', 'neutral'],
      ['Sending', 'warning'],
      ['Sent', 'success'],
      ['Failed', 'danger'],
    ])
  })

  it('marks the cells for the phone layout: subject as title, status and date as meta, actions', async () => {
    mountCampaigns()
    await flushPromises()
    const cells = row('Spring News').findAll('td')
    expect(cells.map((c) => c.attributes('data-phone') ?? null)).toEqual([
      'title', null, 'meta', null, null, 'meta', 'actions',
    ])
  })

  it('links every subject to the campaign page', async () => {
    mountCampaigns()
    await flushPromises()
    const subject = row('Spring News').find('[data-phone="title"]').findComponent(RouterLinkStub)
    expect(subject.props('to')).toBe('/campaigns/camp-3')
    expect(subject.text()).toBe('Spring News')
  })

  it('"New Campaign" opens /campaigns/new', async () => {
    mountCampaigns()
    await flushPromises()
    const add = wrapper.findComponent(PageHeader).find('[data-testid="new-campaign-btn"]')
    expect(add.text()).toBe('New Campaign')
    await add.trigger('click')
    expect(push).toHaveBeenCalledWith('/campaigns/new')
  })

  it('the Opened cell shows a dash when no recipient consented', async () => {
    mountCampaigns()
    await flushPromises()
    const cells = wrapper.findAll('tbody tr').map((r) => r.findAll('td')[4].text())
    // draft (no consent field), sending (consent 0), sent (consent 60), failed (no field)
    expect(cells).toEqual(['—', '—', '42', '—'])
  })

  describe('row actions', () => {
    it('a draft offers send, edit and delete inline, named after the campaign', async () => {
      mountCampaigns()
      await flushPromises()
      const r = row('Welcome Email')
      expect(button(r, 'Send Welcome Email').exists()).toBe(true)
      expect(link(r, 'Edit Welcome Email').props('to')).toBe('/campaigns/camp-1')
      expect(button(r, 'Delete Welcome Email').exists()).toBe(true)
      expect(link(r, 'Stats for Welcome Email')).toBeUndefined()
    })

    it.each(['Monthly Update', 'Spring News', 'Broken Run'])('%s (not a draft) offers only its stats', async (subject) => {
      mountCampaigns()
      await flushPromises()
      const r = row(subject)
      expect(link(r, `Stats for ${subject}`).props('to')).toMatch(/^\/campaigns\/camp-\d$/)
      expect(button(r, `Send ${subject}`).exists()).toBe(false)
      expect(button(r, `Delete ${subject}`).exists()).toBe(false)
      expect(link(r, `Edit ${subject}`)).toBeUndefined()
    })

    it('hides the inline buttons where the row menu shows', async () => {
      mountCampaigns()
      await flushPromises()
      const inline = button(row('Welcome Email'), 'Send Welcome Email').element.parentElement
      expect(inline.className).toContain('@max-3xl:hidden')
      expect(inline.className).toContain('[@media(hover:none)]:hidden')
    })

    it('the row menu of a draft offers send, edit and delete; of a sent campaign its stats', async () => {
      mountCampaigns()
      await flushPromises()
      const draft = row('Welcome Email').findComponent(RowMenu)
      expect(draft.props('label')).toBe('Actions for Welcome Email')
      expect(draft.props('items').map((i) => [i.label, Boolean(i.danger)])).toEqual([
        ['Send', false], ['Edit', false], ['Delete', true],
      ])
      draft.props('items')[1].onSelect()
      expect(push).toHaveBeenCalledWith('/campaigns/camp-1')

      const sent = row('Spring News').findComponent(RowMenu)
      expect(sent.props('items').map((i) => i.label)).toEqual(['Stats'])
      sent.props('items')[0].onSelect()
      expect(push).toHaveBeenCalledWith('/campaigns/camp-3')
    })
  })

  describe('send', () => {
    it('asks first, sends, and marks the row as sending', async () => {
      sendCampaign.mockResolvedValue({})
      mountCampaigns()
      await flushPromises()
      await button(row('Welcome Email'), 'Send Welcome Email').trigger('click')
      await flushPromises()

      expect(mockConfirm).toHaveBeenCalledWith({
        title: 'Send "Welcome Email"?',
        description: 'This will send to contacts in: selected segments. This cannot be undone.',
        confirmLabel: 'Send',
        variant: 'primary',
      })
      expect(sendCampaign).toHaveBeenCalledWith('camp-1')
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Campaign queued for sending')
      expect(row('Welcome Email').findComponent(StatusBadge).text()).toBe('Sending')
    })

    it('sends nothing when the confirm is dismissed', async () => {
      mockConfirm.mockResolvedValue(false)
      mountCampaigns()
      await flushPromises()
      await button(row('Welcome Email'), 'Send Welcome Email').trigger('click')
      await flushPromises()
      expect(sendCampaign).not.toHaveBeenCalled()
      expect(row('Welcome Email').findComponent(StatusBadge).text()).toBe('Draft')
    })

    it('shows the backend message of a 409 in a toast and keeps the row', async () => {
      sendCampaign.mockRejectedValue({
        response: { status: 409, data: { error: 'conflict', error_description: 'can only send draft campaigns' } },
      })
      mountCampaigns()
      await flushPromises()
      await row('Welcome Email').findComponent(RowMenu).props('items')[0].onSelect()
      await flushPromises()
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'can only send draft campaigns')
      expect(row('Welcome Email').findComponent(StatusBadge).text()).toBe('Draft')
    })
  })

  describe('delete', () => {
    it('asks first, deletes and removes the row', async () => {
      deleteCampaign.mockResolvedValue()
      mountCampaigns()
      await flushPromises()
      await button(row('Welcome Email'), 'Delete Welcome Email').trigger('click')
      await flushPromises()

      expect(mockConfirm).toHaveBeenCalledWith({
        title: 'Delete "Welcome Email"?',
        description: 'This action cannot be undone.',
      })
      expect(deleteCampaign).toHaveBeenCalledWith('camp-1')
      expect(row('Welcome Email')).toBeUndefined()
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Campaign deleted')
    })

    it('keeps the row when deleting fails', async () => {
      deleteCampaign.mockRejectedValue(new Error('boom'))
      mountCampaigns()
      await flushPromises()
      await row('Welcome Email').findComponent(RowMenu).props('items')[2].onSelect()
      await flushPromises()
      expect(row('Welcome Email')).toBeTruthy()
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to delete campaign')
    })
  })

  describe('states', () => {
    it('shows the skeleton while loading', () => {
      listCampaigns.mockReturnValue(new Promise(() => {}))
      mountCampaigns()
      expect(wrapper.find('.animate-pulse').exists()).toBe(true)
    })

    it('shows an empty state with the create action, and no table, without campaigns', async () => {
      listCampaigns.mockResolvedValue([])
      mountCampaigns()
      await flushPromises()
      const empty = wrapper.findComponent(EmptyState)
      expect(empty.props('title')).toBe('No campaigns yet')
      expect(wrapper.findComponent(AdminTable).exists()).toBe(false)
      await empty.find('[data-testid="new-campaign-btn"]').trigger('click')
      expect(push).toHaveBeenCalledWith('/campaigns/new')
    })

    it('shows an error with a retry, not the empty state, when the list fails to load', async () => {
      listCampaigns.mockRejectedValueOnce(new Error('down'))
      mountCampaigns()
      await flushPromises()
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to load campaigns')
      expect(wrapper.findComponent(EmptyState).exists()).toBe(false)
      const alert = wrapper.find('[role="alert"]')
      expect(alert.text()).toContain('Campaigns could not be loaded.')

      await alert.find('button').trigger('click')
      await flushPromises()
      expect(listCampaigns).toHaveBeenCalledTimes(2)
      expect(wrapper.find('[role="alert"]').exists()).toBe(false)
      expect(wrapper.findAll('tbody tr')).toHaveLength(4)
    })
  })

  it('speaks German', async () => {
    mountCampaigns('de')
    await flushPromises()
    expect(wrapper.findComponent(PageHeader).find('h1').text()).toBe('Kampagnen')
    expect(wrapper.find('[data-testid="new-campaign-btn"]').text()).toBe('Neue Kampagne')
    expect(wrapper.findAll('thead th').map((th) => th.text())).toEqual([
      'Betreff', 'Absender', 'Status', 'Empfänger', 'Geöffnet', 'Versendet am', '',
    ])
    expect(row('Welcome Email').findComponent(StatusBadge).text()).toBe('Entwurf')
  })
})
