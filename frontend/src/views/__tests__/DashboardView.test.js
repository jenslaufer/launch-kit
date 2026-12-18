import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import DashboardView from '../DashboardView.vue'
import StatRow from '../../components/StatRow.vue'
import { testI18n } from '../../test/i18n.js'

vi.mock('../../api/users.js', () => ({ getUsers: vi.fn() }))
vi.mock('../../api/clients.js', () => ({ getClients: vi.fn() }))
vi.mock('../../api/contacts.js', () => ({ listContacts: vi.fn() }))
vi.mock('../../api/segments.js', () => ({ listSegments: vi.fn() }))
vi.mock('../../api/campaigns.js', () => ({ listCampaigns: vi.fn() }))

vi.mock('vue-router', () => ({
  useRouter: () => ({ push: vi.fn() }),
  useRoute: () => ({ path: '/dashboard', meta: { titleKey: 'nav.dashboard' } }),
  RouterLink: { props: ['to'], template: '<a :href="to"><slot /></a>' },
  createRouter: () => ({ beforeEach: vi.fn() }),
  createWebHistory: vi.fn(),
}))

import { getUsers } from '../../api/users.js'
import { getClients } from '../../api/clients.js'
import { listContacts } from '../../api/contacts.js'
import { listSegments } from '../../api/segments.js'
import { listCampaigns } from '../../api/campaigns.js'

const USERS = [
  { id: '1', email: 'admin@example.de', role: 'admin' },
  { id: '2', email: 'user@example.de', role: 'user' },
  { id: '3', email: 'another@example.de', role: 'user' },
]
const CLIENTS = [{ client_id: 'c1' }, { client_id: 'c2' }]
const many = (n) => Array.from({ length: n }, (_, i) => ({ id: String(i) }))

const pending = () => new Promise(() => {})

function mountDashboard(locale = 'en') {
  return mount(DashboardView, {
    global: {
      plugins: [
        testI18n(locale),
        createTestingPinia({ createSpy: vi.fn, initialState: { tenant: { selectedSlug: 'acme' } } }),
      ],
    },
  })
}

const labels = (w) => w.findAll('dt').map((dt) => dt.text())
const values = (w) => w.findAll('dd').map((dd) => dd.text())

describe('DashboardView', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    getUsers.mockResolvedValue(USERS)
    getClients.mockResolvedValue(CLIENTS)
    listContacts.mockResolvedValue(many(4))
    listSegments.mockResolvedValue(many(5))
    listCampaigns.mockResolvedValue(many(6))
  })

  it('shows the page title from meta.titleKey in a PageHeader, with the tenant as context', async () => {
    const wrapper = mountDashboard()
    await flushPromises()
    expect(wrapper.findAll('h1').map((h) => h.text())).toEqual(['Dashboard'])
    expect(wrapper.find('header').text()).toContain('acme')
  })

  describe('numbers', () => {
    it('shows the six numbers in one StatRow, in today\'s order', async () => {
      const wrapper = mountDashboard()
      await flushPromises()
      const rows = wrapper.findAllComponents(StatRow)
      expect(rows).toHaveLength(1)
      expect(labels(wrapper)).toEqual([
        'Total Users', 'Admins', 'OAuth2 Clients', 'Contacts', 'Segments', 'Campaigns',
      ])
    })

    it('counts users, admins, clients, contacts, segments and campaigns', async () => {
      const wrapper = mountDashboard()
      await flushPromises()
      expect(values(wrapper)).toEqual(['3', '1', '2', '4', '5', '6'])
    })

    it('counts an empty answer as 0', async () => {
      getUsers.mockResolvedValue(null)
      listCampaigns.mockResolvedValue([])
      const wrapper = mountDashboard()
      await flushPromises()
      expect(values(wrapper)).toEqual(['0', '0', '2', '4', '5', '0'])
    })

    it('labels the numbers in German', async () => {
      const wrapper = mountDashboard('de')
      await flushPromises()
      expect(labels(wrapper)).toEqual([
        'Benutzer gesamt', 'Admins', 'OAuth2-Clients', 'Kontakte', 'Segmente', 'Kampagnen',
      ])
    })

    it('shows "—" for each number while data loads', () => {
      getUsers.mockReturnValue(pending())
      const wrapper = mountDashboard()
      expect(values(wrapper)).toEqual(['—', '—', '—', '—', '—', '—'])
      expect(labels(wrapper)).toHaveLength(6)
    })

    it('keeps the same cells and classes when the numbers arrive, so nothing shifts', async () => {
      let resolve
      getUsers.mockReturnValue(new Promise((r) => (resolve = r)))
      const wrapper = mountDashboard()
      await flushPromises()
      const before = wrapper.findAll('dd').map((dd) => dd.element)
      const classesBefore = before.map((el) => el.className)

      resolve(USERS)
      await flushPromises()
      const after = wrapper.findAll('dd').map((dd) => dd.element)
      expect(after).toHaveLength(6)
      after.forEach((el, i) => {
        expect(el).toBe(before[i]) // same node, patched in place
        expect(el.className).toBe(classesBefore[i])
      })
      expect(values(wrapper)[0]).toBe('3')
    })

    it('draws its figures through the shared StatRow only', async () => {
      const wrapper = mountDashboard()
      await flushPromises()
      const statRow = wrapper.findComponent(StatRow).element
      expect(wrapper.findAll('dd')).toHaveLength(6)
      expect(wrapper.findAll('dd').every((dd) => statRow.contains(dd.element))).toBe(true)
    })
  })

  describe('quick links', () => {
    const links = (w) => w.findAll('ul a')

    it('keeps the four links with today\'s targets as a plain list', async () => {
      const wrapper = mountDashboard()
      await flushPromises()
      expect(wrapper.findAll('ul > li')).toHaveLength(4)
      expect(links(wrapper).map((a) => a.attributes('href'))).toEqual(['/users', '/clients', '/contacts', '/campaigns'])
    })

    it('names each link with its title and one line of description', async () => {
      const wrapper = mountDashboard()
      await flushPromises()
      const texts = links(wrapper).map((a) => a.text())
      expect(texts[0]).toContain('Manage Users')
      expect(texts[0]).toContain('View, edit roles, and remove users')
      expect(texts[1]).toContain('OAuth2 Clients')
      expect(texts[2]).toContain('Contacts')
      expect(texts[3]).toContain('Create and send email campaigns')
    })

    it('translates the links into German', async () => {
      const wrapper = mountDashboard('de')
      await flushPromises()
      expect(links(wrapper)[0].text()).toContain('Benutzer verwalten')
      expect(links(wrapper)[3].text()).toContain('Kampagnen')
    })

    it('hides the decorative arrow from assistive technology', async () => {
      const wrapper = mountDashboard()
      await flushPromises()
      for (const svg of wrapper.findAll('ul a svg')) expect(svg.attributes('aria-hidden')).toBe('true')
    })

    it('is a list without cards: no shadow, no white ground', async () => {
      const wrapper = mountDashboard()
      await flushPromises()
      for (const a of links(wrapper)) {
        expect(a.classes().some((c) => c.startsWith('shadow') || c.startsWith('bg-'))).toBe(false)
      }
    })
  })

  describe('error banner', () => {
    it('shows no banner when loading succeeds', async () => {
      const wrapper = mountDashboard()
      await flushPromises()
      expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    })

    it('shows the error as an alert on danger tokens', async () => {
      getUsers.mockRejectedValue({ response: { data: { error: 'forbidden' } } })
      const wrapper = mountDashboard()
      await flushPromises()
      const alert = wrapper.get('[role="alert"]')
      expect(alert.text()).toContain('Could not load the numbers.')
      expect(alert.text()).toContain('forbidden')
      expect(alert.classes()).toEqual(expect.arrayContaining(['text-danger', 'border-danger/35', 'bg-danger/8']))
    })

    it('words the banner in German', async () => {
      getUsers.mockRejectedValue(new Error('Network Error'))
      const wrapper = mountDashboard('de')
      await flushPromises()
      expect(wrapper.get('[role="alert"]').text()).toContain('Die Zahlen konnten nicht geladen werden.')
    })
  })
})
