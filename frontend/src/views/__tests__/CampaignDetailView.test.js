import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, RouterLinkStub } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import CampaignDetailView from '../CampaignDetailView.vue'
import PageHeader from '../../components/PageHeader.vue'
import StatRow from '../../components/StatRow.vue'
import StatusBadge from '../../components/StatusBadge.vue'
import { useToastStore } from '../../stores/toast.js'
import { useTenantStore } from '../../stores/tenant.js'
import { testI18n } from '../../test/i18n.js'

vi.mock('../../api/campaigns.js', () => ({
  getCampaign: vi.fn(),
  createCampaign: vi.fn(),
  updateCampaign: vi.fn(),
  sendCampaign: vi.fn(),
}))
vi.mock('../../api/segments.js', () => ({ listSegments: vi.fn() }))
vi.mock('../../api/mails.js', () => ({ listMails: vi.fn() }))

const mockConfirm = vi.fn().mockResolvedValue(true)
vi.mock('../../composables/useConfirm.js', () => ({
  useConfirm: () => ({ confirm: mockConfirm }),
}))

// A reactive route, so the view sees an id change in place.
// `guards` collects the route-leave guards the page registers.
const { route, push, guards } = await vi.hoisted(async () => {
  const { reactive } = await import('vue')
  return { route: reactive({}), push: vi.fn(), guards: [] }
})
vi.mock('vue-router', async (importOriginal) => ({
  ...(await importOriginal()),
  useRoute: () => route,
  useRouter: () => ({ push }),
  onBeforeRouteLeave: (guard) => guards.push(guard),
}))

import { getCampaign, createCampaign, updateCampaign, sendCampaign } from '../../api/campaigns.js'
import { listSegments } from '../../api/segments.js'
import { listMails } from '../../api/mails.js'

const MAILS = [
  { id: 'mail-1', slug: 'welcome', subject: 'Welcome Email', html_body: '<p>Hello!</p>', from_name: 'Example Shop', from_email: 'hello@example.org' },
  { id: 'mail-2', slug: 'update', subject: 'Monthly Update', html_body: '<p>Update!</p>', from_name: 'Example Shop', from_email: 'news@example.org' },
]

const SEGMENTS = [
  { id: 'seg-1', name: 'Newsletter', contact_count: 100 },
  { id: 'seg-2', name: 'VIP', contact_count: 7 },
]

const DRAFT = {
  id: 'camp-1', mail_id: 'mail-2', mail: MAILS[1], status: 'draft', segment_ids: ['seg-2'],
  created_at: '2024-01-01T00:00:00Z',
}
const SNAPSHOT = { ...MAILS[0], subject: 'Snapshot Subject', html_body: '<p>Frozen</p>' }
const SENT = {
  id: 'camp-3', mail_id: 'mail-1', mail: MAILS[0], mail_snapshot: SNAPSHOT, status: 'sent',
  segment_ids: ['seg-1'], sent_at: '2024-03-01T00:00:00Z', created_at: '2024-03-01T00:00:00Z',
}
const STATS = { total: 100, queued: 0, sent: 100, opened: 42, failed: 0, tracking_consented: 60 }

const notFound = (status) => ({ response: { status, data: { error: 'not_found', error_description: 'campaign not found' } } })

let wrapper

function setRoute(id) {
  Object.assign(route, id
    ? { path: `/campaigns/${id}`, params: { id }, meta: { titleKey: 'campaigns.detail.title' } }
    : { path: '/campaigns/new', params: {}, meta: { titleKey: 'campaigns.new' } })
}

function mountDetail({ locale, slug = 'acme' } = {}) {
  wrapper = mount(CampaignDetailView, {
    global: {
      plugins: [
        createTestingPinia({ createSpy: vi.fn, initialState: { tenant: { selectedSlug: slug }, auth: { token: 'signed-in' } } }),
        ...(locale ? [testI18n(locale)] : []),
      ],
      stubs: { RouterLink: RouterLinkStub, Teleport: true },
    },
    attachTo: document.body,
  })
  return wrapper
}

async function open(id, opts) {
  setRoute(id)
  mountDetail(opts)
  await flushPromises()
  return wrapper
}

const select = () => wrapper.find('select')
const checkbox = (name) => wrapper.findAll('label').find((l) => l.text().includes(name)).find('input[type="checkbox"]')
const buttonNamed = (name) => wrapper.findAll('button').find((b) => b.text() === name)
const previewFrame = () => wrapper.find('iframe')
const statValues = () => wrapper.findComponent(StatRow).props('items').map((i) => [i.label, i.value])

describe('CampaignDetailView', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    guards.length = 0
    for (const key of Object.keys(route)) delete route[key]
    listMails.mockResolvedValue(structuredClone(MAILS))
    listSegments.mockResolvedValue(structuredClone(SEGMENTS))
    getCampaign.mockImplementation((id) => {
      if (id === 'camp-1') return Promise.resolve({ campaign: structuredClone(DRAFT), stats: { total: 0, sent: 0, opened: 0, failed: 0 } })
      if (id === 'camp-3') return Promise.resolve({ campaign: structuredClone(SENT), stats: { ...STATS } })
      return Promise.reject(notFound(404))
    })
    mockConfirm.mockResolvedValue(true)
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
  })

  describe('/campaigns/new', () => {
    it('renders the editor: title, mail select, segment checklist, create button, no send', async () => {
      await open()
      expect(wrapper.findComponent(PageHeader).find('h1').text()).toBe('New Campaign')
      expect(select().element.disabled).toBe(false)
      expect(select().findAll('option').map((o) => o.text())).toEqual([
        'Select a mail...', 'welcome — Welcome Email', 'update — Monthly Update',
      ])
      expect(checkbox('Newsletter').element.checked).toBe(false)
      expect(wrapper.text()).toContain('100 contacts')
      expect(buttonNamed('Create Campaign').attributes('type')).toBe('submit')
      expect(buttonNamed('Send')).toBeUndefined()
      expect(getCampaign).not.toHaveBeenCalled()
    })

    it('links back to the list and to the mails', async () => {
      await open()
      const targets = wrapper.findAllComponents(RouterLinkStub).map((l) => l.props('to'))
      expect(targets).toContain('/campaigns')
      expect(targets).toContain('/mails')
    })

    it('previews the picked mail in a fully sandboxed iframe', async () => {
      await open()
      expect(previewFrame().exists()).toBe(false)
      await select().setValue('mail-1')
      expect(previewFrame().attributes('sandbox')).toBe('')
      expect(previewFrame().attributes('srcdoc')).toBe('<p>Hello!</p>')
      expect(wrapper.text()).toContain('Example Shop <hello@example.org>')
    })

    it('creates the campaign with mail and segments, then returns to the list', async () => {
      createCampaign.mockResolvedValue({ id: 'camp-new' })
      await open()
      await select().setValue('mail-1')
      await checkbox('VIP').setValue(true)
      await wrapper.find('form').trigger('submit')
      await flushPromises()

      expect(createCampaign).toHaveBeenCalledWith({ mail_id: 'mail-1', segment_ids: ['seg-2'] })
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Campaign created')
      expect(push).toHaveBeenCalledWith('/campaigns')
    })

    it('without a mail it marks the select and creates nothing', async () => {
      await open()
      await wrapper.find('form').trigger('submit')
      await flushPromises()
      expect(createCampaign).not.toHaveBeenCalled()
      expect(select().attributes('aria-invalid')).toBe('true')
      expect(wrapper.text()).toContain('Please select a mail')
    })

    it('a "mail not found" answer marks the select and stays on the page', async () => {
      createCampaign.mockRejectedValue({ response: { status: 400, data: { error_description: 'mail not found' } } })
      await open()
      await select().setValue('mail-1')
      await wrapper.find('form').trigger('submit')
      await flushPromises()
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Mail not found')
      expect(select().attributes('aria-invalid')).toBe('true')
      expect(push).not.toHaveBeenCalled()
    })

    it('shows "No segments available" when the tenant has none', async () => {
      listSegments.mockResolvedValue([])
      await open()
      expect(wrapper.text()).toContain('No segments available')
    })
  })

  describe('a draft at /campaigns/:id', () => {
    it('opens as the editor with the stored mail and segments (deep link or reload)', async () => {
      await open('camp-1')
      expect(getCampaign).toHaveBeenCalledWith('camp-1')
      expect(wrapper.findComponent(PageHeader).find('h1').text()).toBe('Monthly Update')
      expect(select().element.value).toBe('mail-2')
      expect(checkbox('VIP').element.checked).toBe(true)
      expect(checkbox('Newsletter').element.checked).toBe(false)
      expect(previewFrame().attributes('srcdoc')).toBe('<p>Update!</p>')
      expect(previewFrame().attributes('sandbox')).toBe('')
      expect(wrapper.findComponent(StatRow).exists()).toBe(false)
    })

    it('keeps the mail fixed: only segments can change', async () => {
      await open('camp-1')
      expect(select().element.disabled).toBe(true)
    })

    it('shows the draft status', async () => {
      await open('camp-1')
      const badge = wrapper.findComponent(StatusBadge)
      expect([badge.text(), badge.props('tone')]).toEqual(['Draft', 'neutral'])
    })

    it('saves changed segments and returns to the list', async () => {
      updateCampaign.mockResolvedValue({ ...DRAFT, segment_ids: ['seg-2', 'seg-1'] })
      await open('camp-1')
      await checkbox('Newsletter').setValue(true)
      await buttonNamed('Save Changes').trigger('click')
      await flushPromises()
      expect(updateCampaign).toHaveBeenCalledWith('camp-1', { segment_ids: ['seg-2', 'seg-1'] })
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Campaign updated')
      expect(push).toHaveBeenCalledWith('/campaigns')
    })

    it('stays on the page when saving fails', async () => {
      updateCampaign.mockRejectedValue(new Error('down'))
      await open('camp-1')
      await wrapper.find('form').trigger('submit')
      await flushPromises()
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to save campaign')
      expect(push).not.toHaveBeenCalled()
    })

    it('send asks first, names the chosen segments, sends and then shows the campaign read-only', async () => {
      sendCampaign.mockResolvedValue({})
      await open('camp-1')
      getCampaign.mockResolvedValueOnce({ campaign: { ...structuredClone(DRAFT), status: 'sending' }, stats: { total: 7, sent: 0, opened: 0, failed: 0 } })

      await buttonNamed('Send').trigger('click')
      await flushPromises()

      expect(mockConfirm).toHaveBeenCalledWith({
        title: 'Send "Monthly Update"?',
        description: 'This will send to contacts in: VIP. This cannot be undone.',
        confirmLabel: 'Send',
        variant: 'primary',
      })
      expect(updateCampaign).not.toHaveBeenCalled()
      expect(sendCampaign).toHaveBeenCalledWith('camp-1')
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Campaign queued for sending')
      expect(wrapper.findComponent(StatRow).exists()).toBe(true)
      expect(buttonNamed('Send')).toBeUndefined()
    })

    it('send saves changed segments first', async () => {
      updateCampaign.mockResolvedValue({})
      sendCampaign.mockResolvedValue({})
      await open('camp-1')
      await checkbox('Newsletter').setValue(true)
      await buttonNamed('Send').trigger('click')
      await flushPromises()
      expect(mockConfirm.mock.calls[0][0].description).toContain('Newsletter, VIP')
      expect(updateCampaign).toHaveBeenCalledWith('camp-1', { segment_ids: ['seg-2', 'seg-1'] })
      expect(updateCampaign.mock.invocationCallOrder[0]).toBeLessThan(sendCampaign.mock.invocationCallOrder[0])
    })

    it('sends nothing when the confirm is dismissed', async () => {
      mockConfirm.mockResolvedValue(false)
      await open('camp-1')
      await buttonNamed('Send').trigger('click')
      await flushPromises()
      expect(sendCampaign).not.toHaveBeenCalled()
      expect(buttonNamed('Send')).toBeTruthy()
    })

    it('a second send answered with 409 shows the backend message in a toast', async () => {
      sendCampaign.mockRejectedValue({
        response: { status: 409, data: { error: 'conflict', error_description: 'can only send draft campaigns' } },
      })
      await open('camp-1')
      await buttonNamed('Send').trigger('click')
      await flushPromises()
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'can only send draft campaigns')
    })
  })

  describe('a campaign that is sending or sent', () => {
    it.each(['sending', 'sent', 'failed'])('opens read-only when %s: stats, mail, no save or send', async (status) => {
      getCampaign.mockResolvedValue({ campaign: { ...structuredClone(SENT), status }, stats: { ...STATS } })
      await open('camp-3')
      expect(wrapper.findComponent(StatRow).exists()).toBe(true)
      expect(wrapper.find('form').exists()).toBe(false)
      expect(wrapper.find('select').exists()).toBe(false)
      expect(wrapper.find('input[type="checkbox"]').exists()).toBe(false)
      for (const name of ['Save Changes', 'Create Campaign', 'Send']) expect(buttonNamed(name)).toBeUndefined()
      expect(previewFrame().attributes('sandbox')).toBe('')
    })

    it('shows the stats of today\'s detail dialog as a stat row', async () => {
      await open('camp-3')
      expect(statValues()).toEqual([['Total', 100], ['Sent', 100], ['Opened', 42], ['Failed', 0]])
    })

    it('shows the mail snapshot of a sent campaign and says so', async () => {
      await open('camp-3')
      expect(wrapper.findComponent(PageHeader).find('h1').text()).toBe('Snapshot Subject')
      expect(previewFrame().attributes('srcdoc')).toBe('<p>Frozen</p>')
      expect(wrapper.text()).toContain('Showing snapshot at time of send')
      const badge = wrapper.findComponent(StatusBadge)
      expect([badge.text(), badge.props('tone')]).toEqual(['Sent', 'success'])
    })

    it('a sending campaign shows its live mail without the snapshot note', async () => {
      getCampaign.mockResolvedValue({ campaign: { ...structuredClone(SENT), status: 'sending' }, stats: { ...STATS } })
      await open('camp-3')
      expect(previewFrame().attributes('srcdoc')).toBe('<p>Hello!</p>')
      expect(wrapper.text()).not.toContain('Showing snapshot')
    })

    it('computes the open rate over consenting recipients', async () => {
      await open('camp-3')
      // 42 opened of 60 consented, not of 100 sent
      expect(wrapper.text()).toContain('Open rate: 70.0%')
      expect(wrapper.text()).toContain('Tracking consent: 60 of 100 recipients')
      expect(wrapper.text()).not.toContain('Open tracking is off')
    })

    it('shows a partial consent rate', async () => {
      getCampaign.mockResolvedValue({ campaign: structuredClone(SENT), stats: { total: 4000, sent: 4000, opened: 1000, failed: 0, tracking_consented: 2000 } })
      await open('camp-3')
      expect(wrapper.text()).toContain('Open rate: 50.0%')
      expect(wrapper.text()).toContain('Tracking consent: 2,000 of 4,000 recipients')
    })

    it('without consent shows a dash and the hint instead of 0%', async () => {
      getCampaign.mockResolvedValue({ campaign: structuredClone(SENT), stats: { total: 26, sent: 26, opened: 0, failed: 0, tracking_consented: 0 } })
      await open('camp-3')
      expect(wrapper.text()).toContain('Open rate: —')
      expect(wrapper.text()).not.toContain('0.0%')
      expect(wrapper.text()).toContain('Tracking consent: 0 of 26 recipients')
      expect(wrapper.text()).toContain('Open tracking is off: no recipient has given tracking consent')
      expect(statValues()[2]).toEqual(['Opened', '—'])
    })

    it('opens recorded without consent (before #330) still show a dash', async () => {
      getCampaign.mockResolvedValue({ campaign: structuredClone(SENT), stats: { total: 5, sent: 5, opened: 2, failed: 0, tracking_consented: 0 } })
      await open('camp-3')
      expect(wrapper.text()).toContain('Open rate: —')
      expect(statValues()[2]).toEqual(['Opened', '—'])
    })

    it('hides the consent line and hint while nothing is sent', async () => {
      getCampaign.mockResolvedValue({ campaign: structuredClone(SENT), stats: { total: 3, sent: 0, opened: 0, failed: 0, queued: 3, tracking_consented: 0 } })
      await open('camp-3')
      expect(wrapper.text()).not.toContain('Tracking consent:')
      expect(wrapper.text()).not.toContain('Open tracking is off')
    })

    it('treats missing tracking_consented as no consent', async () => {
      getCampaign.mockResolvedValue({ campaign: structuredClone(SENT), stats: { total: 5, sent: 5, opened: 3, failed: 0 } })
      await open('camp-3')
      expect(wrapper.text()).toContain('Open rate: —')
      expect(wrapper.text()).toContain('Tracking consent: 0 of 5 recipients')
    })

    it('shows zeros when the backend sends no stats', async () => {
      getCampaign.mockResolvedValue({ campaign: structuredClone(SENT), stats: null })
      await open('camp-3')
      expect(statValues()).toEqual([['Total', 0], ['Sent', 0], ['Opened', '—'], ['Failed', 0]])
    })
  })

  describe('not found and errors', () => {
    it.each([404, 400])('an unknown id (%i) shows a not-found state with a link to the list', async (status) => {
      getCampaign.mockRejectedValue(notFound(status))
      await open('nope')
      expect(wrapper.text()).toContain('Campaign not found')
      const back = wrapper.findAllComponents(RouterLinkStub).filter((l) => l.props('to') === '/campaigns')
      expect(back.map((l) => l.text())).toContain('Back to campaigns')
      expect(wrapper.find('form').exists()).toBe(false)
      expect(wrapper.findComponent(StatRow).exists()).toBe(false)
      expect(useToastStore().add).not.toHaveBeenCalled()
    })

    it('another failure shows an error with a retry, not the not-found state', async () => {
      getCampaign.mockRejectedValueOnce({ response: { status: 500 } })
      await open('camp-1')
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to load campaign details')
      expect(wrapper.text()).not.toContain('Campaign not found')
      const alert = wrapper.find('[role="alert"]')
      expect(alert.text()).toContain('The campaign could not be loaded.')

      await alert.find('button').trigger('click')
      await flushPromises()
      expect(select().element.value).toBe('mail-2')
    })

    it('shows a loading line, not the editor, until the campaign is there', async () => {
      getCampaign.mockReturnValue(new Promise(() => {}))
      setRoute('camp-1')
      mountDetail()
      await flushPromises()
      expect(wrapper.find('[role="status"]').text()).toBe('Loading…')
      expect(wrapper.find('form').exists()).toBe(false)
    })
  })

  describe('unsaved changes', () => {
    const leave = () => guards.at(-1)()
    const asked = () => mockConfirm.mock.calls.some(([opts]) => opts.title === 'Discard unsaved changes?')

    it('an untouched new campaign or draft leaves without a question', async () => {
      await open()
      expect(await leave()).toBe(true)
      wrapper.unmount()
      await open('camp-1')
      expect(await leave()).toBe(true)
      expect(asked()).toBe(false)
    })

    it('a picked mail asks before leaving; "stay" keeps the choice', async () => {
      mockConfirm.mockResolvedValue(false)
      await open()
      await select().setValue('mail-1')
      expect(await leave()).toBe(false)
      expect(asked()).toBe(true)
      expect(select().element.value).toBe('mail-1')
    })

    it('a changed segment of a draft asks; "leave" lets the navigation through', async () => {
      await open('camp-1')
      await checkbox('Newsletter').setValue(true)
      expect(await leave()).toBe(true)
      expect(asked()).toBe(true)
    })

    it('segments checked back to the stored set are clean, in any order', async () => {
      await open('camp-1')
      await checkbox('VIP').setValue(false)
      await checkbox('VIP').setValue(true)
      expect(await leave()).toBe(true)
      expect(asked()).toBe(false)
    })

    it('a changed draft asks the browser before a reload', async () => {
      await open('camp-1')
      await checkbox('Newsletter').setValue(true)
      const event = new Event('beforeunload', { cancelable: true })
      window.dispatchEvent(event)
      expect(event.defaultPrevented).toBe(true)
    })

    it('a successful save leaves without a question', async () => {
      createCampaign.mockResolvedValue({ id: 'camp-new' })
      await open()
      await select().setValue('mail-1')
      await wrapper.find('form').trigger('submit')
      await flushPromises()
      expect(push).toHaveBeenCalledWith('/campaigns')
      expect(await leave()).toBe(true)
      expect(asked()).toBe(false)
    })

    it('a sent campaign is read-only and never asks', async () => {
      await open('camp-3')
      expect(await leave()).toBe(true)
      expect(asked()).toBe(false)
    })

    it('a tenant switch returns to the list without a question', async () => {
      await open('camp-1')
      await checkbox('Newsletter').setValue(true)
      useTenantStore().selectedSlug = 'other'
      await flushPromises()
      expect(push).toHaveBeenCalledWith('/campaigns')
      expect(await leave()).toBe(true)
      expect(asked()).toBe(false)
    })
  })

  describe('switching tenant', () => {
    it('returns to the list', async () => {
      await open('camp-1')
      useTenantStore().selectedSlug = 'other'
      await flushPromises()
      expect(push).toHaveBeenCalledWith('/campaigns')
    })

    it('never renders a campaign that answers after the switch', async () => {
      let resolve
      getCampaign.mockReturnValue(new Promise((r) => { resolve = r }))
      setRoute('camp-1')
      mountDetail()
      useTenantStore().selectedSlug = 'other'
      await flushPromises()
      resolve({ campaign: structuredClone(DRAFT), stats: {} })
      await flushPromises()
      expect(push).toHaveBeenCalledWith('/campaigns')
      expect(wrapper.find('form').exists()).toBe(false)
      expect(wrapper.find('iframe').exists()).toBe(false)
    })

    it('a save that returns after the switch does not navigate again', async () => {
      let resolve
      updateCampaign.mockReturnValue(new Promise((r) => { resolve = r }))
      await open('camp-1')
      await wrapper.find('form').trigger('submit')
      useTenantStore().selectedSlug = 'other'
      await flushPromises()
      expect(push).toHaveBeenCalledTimes(1)
      resolve({})
      await flushPromises()
      expect(push).toHaveBeenCalledTimes(1)
    })
  })

  it('loads the next campaign when the id in the route changes', async () => {
    await open('camp-1')
    route.params = { id: 'camp-3' }
    route.path = '/campaigns/camp-3'
    await flushPromises()
    expect(getCampaign).toHaveBeenLastCalledWith('camp-3')
  })

  it('opens an empty editor when the router reuses the page for /campaigns/new', async () => {
    await open('camp-1')
    Object.assign(route, { path: '/campaigns/new', params: {}, meta: { titleKey: 'campaigns.new' } })
    await flushPromises()
    expect(wrapper.findComponent(PageHeader).find('h1').text()).toBe('New Campaign')
    expect(select().element.value).toBe('')
    expect(select().element.disabled).toBe(false)
    expect(checkbox('VIP').element.checked).toBe(false)
  })

  it('loads nothing when the route leaves for the list', async () => {
    await open('camp-1')
    Object.assign(route, { path: '/campaigns', params: {}, meta: { titleKey: 'nav.campaigns' } })
    await flushPromises()
    expect(listMails).toHaveBeenCalledTimes(1)
  })

  it('shows the send button busy only after the confirm', async () => {
    let answer
    mockConfirm.mockReturnValue(new Promise((r) => { answer = r }))
    sendCampaign.mockReturnValue(new Promise(() => {}))
    await open('camp-1')
    await buttonNamed('Send').trigger('click')
    await flushPromises()
    expect(buttonNamed('Send').attributes('aria-busy')).toBeUndefined()
    answer(true)
    await flushPromises()
    expect(buttonNamed('Send').attributes('aria-busy')).toBe('true')
    expect(buttonNamed('Save Changes').element.disabled).toBe(true)
  })

  it('speaks German', async () => {
    await open('camp-3', { locale: 'de' })
    expect(statValues().map(([label]) => label)).toEqual(['Gesamt', 'Versendet', 'Geöffnet', 'Fehlgeschlagen'])
    expect(wrapper.text().replace(/\u00a0/g, ' ')).toContain('Öffnungsrate: 70,0 %')
    expect(wrapper.text()).toContain('Tracking-Einwilligung: 60 von 100 Empfängern')
    expect(wrapper.findComponent(StatusBadge).text()).toBe('Versendet')
  })
})
