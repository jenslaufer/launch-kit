import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, RouterLinkStub } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import FlowsView from '../FlowsView.vue'
import AdminTable from '../../components/AdminTable.vue'
import EmptyState from '../../components/EmptyState.vue'
import PageHeader from '../../components/PageHeader.vue'
import StatusBadge from '../../components/StatusBadge.vue'
import RowMenu from '../../components/RowMenu.vue'
import { useToastStore } from '../../stores/toast.js'
import { testI18n } from '../../test/i18n.js'

vi.mock('../../api/flows.js', () => ({
  listFlows: vi.fn(),
  deleteFlow: vi.fn(),
  activateFlow: vi.fn(),
  pauseFlow: vi.fn(),
}))

const mockConfirm = vi.fn().mockResolvedValue(true)

vi.mock('../../composables/useConfirm.js', () => ({
  useConfirm: () => ({ confirm: mockConfirm }),
}))

const { push } = vi.hoisted(() => ({ push: vi.fn() }))

vi.mock('vue-router', async (importOriginal) => ({
  ...(await importOriginal()),
  useRoute: () => ({ path: '/flows', meta: { titleKey: 'nav.flows' } }),
  useRouter: () => ({ push }),
}))

import { listFlows, deleteFlow, activateFlow, pauseFlow } from '../../api/flows.js'

const FLOWS = [
  {
    id: 'flow-1',
    name: 'welcome',
    description: 'Onboarding sequence',
    trigger_event: 'segment_added:newsletter',
    status: 'draft',
    enrollment_count: 0,
    created_at: '2024-01-01T00:00:00Z',
  },
  {
    id: 'flow-2',
    name: 'nurture',
    description: '',
    trigger_event: 'signup',
    status: 'active',
    enrollment_count: 12,
    created_at: '2024-02-01T00:00:00Z',
  },
  {
    id: 'flow-3',
    name: 'winback',
    description: '',
    trigger_event: 'custom:churn',
    status: 'paused',
    enrollment_count: 3,
    created_at: '2024-03-01T00:00:00Z',
  },
]

let wrapper

function mountFlows(locale) {
  wrapper = mount(FlowsView, {
    global: {
      plugins: [
        createTestingPinia({ createSpy: vi.fn, initialState: { tenant: { selectedSlug: 'acme' } } }),
        ...(locale ? [testI18n(locale)] : []),
      ],
      stubs: { RouterLink: RouterLinkStub, Teleport: true },
    },
    attachTo: document.body,
  })
  return wrapper
}

async function loaded(locale) {
  mountFlows(locale)
  await flushPromises()
  return wrapper
}

const row = (name) => wrapper.findAll('tbody tr').find((tr) => tr.find('[data-phone="title"]').text().includes(name))
const button = (r, name) => r.find(`button[aria-label="${name}"]`)
const link = (r, name) => r.findAllComponents(RouterLinkStub).find((l) => l.attributes('aria-label') === name)
const inlineLabels = (r) =>
  r.findAll('[data-phone="actions"] [aria-label]').filter((el) => !el.attributes('aria-haspopup')).map((el) => el.attributes('aria-label'))
const menuOf = (name) => row(name).findComponent(RowMenu)
const toasted = (type, message) => expect(useToastStore().add).toHaveBeenCalledWith(type, message)

describe('FlowsView', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    listFlows.mockImplementation(() => Promise.resolve(structuredClone(FLOWS)))
    mockConfirm.mockResolvedValue(true)
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
  })

  it('renders its own page header with the route title and the tenant as context', async () => {
    await loaded()
    const header = wrapper.findComponent(PageHeader)
    expect(header.find('h1').text()).toBe('Flows')
    expect(header.props('context')).toContain('acme')
  })

  it('renders the flow list: name, description, trigger, enrollments', async () => {
    await loaded()
    expect(wrapper.findAll('tbody tr')).toHaveLength(3)
    expect(row('welcome').text()).toContain('Onboarding sequence')
    expect(row('welcome').text()).toContain('segment_added:newsletter')
    expect(row('nurture').text()).toContain('12')
  })

  it('shows the column headers', async () => {
    await loaded()
    expect(wrapper.findAll('thead th').map((th) => th.text())).toEqual([
      'Name', 'Trigger', 'Status', 'Enrollments', 'Created', '',
    ])
  })

  it('shows the status as a status badge with a tone per status', async () => {
    await loaded()
    const badge = (name) => row(name).findComponent(StatusBadge)
    expect(['welcome', 'nurture', 'winback'].map((n) => [badge(n).text(), badge(n).props('tone')])).toEqual([
      ['Draft', 'neutral'],
      ['Active', 'success'],
      ['Paused', 'warning'],
    ])
  })

  it('falls back to the draft badge for an unknown status', async () => {
    listFlows.mockResolvedValue([{ ...FLOWS[0], status: 'something-new' }])
    await loaded()
    expect(row('welcome').findComponent(StatusBadge).text()).toBe('Draft')
    expect(wrapper.text()).not.toContain('something-new')
  })

  // A long trigger must not break inside a word (segment_joined:newsle / tter):
  // it stays on one line and truncates, with the full value in the title.
  it('keeps a long trigger on one line, truncated, with the full value in the title', async () => {
    const trigger = 'segment_joined:newsletter-weekly-digest-subscribers'
    listFlows.mockResolvedValue([{ ...FLOWS[0], trigger_event: trigger }])
    await loaded()
    const cell = row('welcome').findAll('td')[1]
    expect(cell.classes()).not.toEqual(expect.arrayContaining(['wrap-anywhere']))
    expect(cell.classes().filter((c) => /^(wrap-|break-)/.test(c))).toEqual([])
    const value = cell.find('[title]')
    expect(value.attributes('title')).toBe(trigger)
    expect(value.text()).toBe(trigger)
    expect(value.classes()).toEqual(expect.arrayContaining(['block', 'truncate']))
    expect(value.classes().some((c) => /^max-w-/.test(c))).toBe(true)
  })

  it('marks the cells for the phone layout: name as title, trigger and status as meta, actions', async () => {
    await loaded()
    expect(row('nurture').findAll('td').map((c) => c.attributes('data-phone') ?? null)).toEqual([
      'title', 'meta', 'meta', null, null, 'actions',
    ])
  })

  it.each(['welcome', 'nurture', 'winback'])('links the name of %s to its page, whatever the status', async (name) => {
    await loaded()
    const title = row(name).find('[data-phone="title"]').findComponent(RouterLinkStub)
    expect(title.text()).toBe(name)
    expect(title.props('to')).toBe(`/flows/${FLOWS.find((f) => f.name === name).id}`)
  })

  it('"New Flow" opens /flows/new', async () => {
    await loaded()
    const add = wrapper.findComponent(PageHeader).find('[data-testid="new-flow-btn"]')
    expect(add.text()).toBe('New Flow')
    await add.trigger('click')
    expect(push).toHaveBeenCalledWith('/flows/new')
  })

  it('a long name wraps instead of widening the table', async () => {
    await loaded()
    expect(row('welcome').find('[data-phone="title"]').classes()).toContain('wrap-anywhere')
  })

  it('carries no palette class', async () => {
    await loaded()
    expect(wrapper.html()).not.toMatch(/\b(?:bg|text|border)-(?:slate|gray|green|amber|red|blue)-\d/)
  })

  describe('row actions', () => {
    it.each(['welcome', 'winback'])('%s (draft or paused) offers activate, edit and delete inline', async (name) => {
      await loaded()
      const r = row(name)
      expect(inlineLabels(r)).toEqual([`Activate ${name}`, `Edit ${name}`, `Delete ${name}`])
      expect(link(r, `Edit ${name}`).props('to')).toMatch(/^\/flows\/flow-\d$/)
      expect(button(r, `Pause ${name}`).exists()).toBe(false)
    })

    it('an active flow offers only pause inline', async () => {
      await loaded()
      expect(inlineLabels(row('nurture'))).toEqual(['Pause nurture'])
    })

    it('hides the inline buttons where the row menu shows', async () => {
      await loaded()
      const inline = button(row('welcome'), 'Activate welcome').element.parentElement
      expect(inline.className).toContain('@max-3xl:hidden')
      expect(inline.className).toContain('[@media(hover:none)]:hidden')
    })

    it.each(['welcome', 'winback'])('the row menu of %s offers activate, edit and delete', async (name) => {
      await loaded()
      const menu = menuOf(name)
      expect(menu.props('label')).toBe(`Actions for ${name}`)
      expect(menu.props('items').map((i) => [i.label, Boolean(i.danger)])).toEqual([
        ['Activate', false], ['Edit', false], ['Delete', true],
      ])
      menu.props('items')[1].onSelect()
      expect(push).toHaveBeenCalledWith(`/flows/${FLOWS.find((f) => f.name === name).id}`)
    })

    it('the row menu of an active flow offers only pause', async () => {
      await loaded()
      expect(menuOf('nurture').props('items').map((i) => i.label)).toEqual(['Pause'])
    })
  })

  describe('activate and pause', () => {
    it('activating calls activateFlow, flips the row to Active and offers pause', async () => {
      activateFlow.mockResolvedValue({})
      await loaded()
      await button(row('welcome'), 'Activate welcome').trigger('click')
      await flushPromises()
      expect(activateFlow).toHaveBeenCalledWith('flow-1')
      expect(row('welcome').findComponent(StatusBadge).text()).toBe('Active')
      expect(inlineLabels(row('welcome'))).toEqual(['Pause welcome'])
      toasted('success', 'Flow activated')
    })

    it('leaves the row Draft and toasts when activating fails', async () => {
      activateFlow.mockRejectedValue(new Error('nope'))
      await loaded()
      await menuOf('welcome').props('items')[0].onSelect()
      await flushPromises()
      toasted('error', 'Failed to activate flow')
      expect(row('welcome').findComponent(StatusBadge).text()).toBe('Draft')
    })

    it('pausing calls pauseFlow, flips the row to Paused and offers activate, edit and delete again', async () => {
      pauseFlow.mockResolvedValue({})
      await loaded()
      await button(row('nurture'), 'Pause nurture').trigger('click')
      await flushPromises()
      expect(pauseFlow).toHaveBeenCalledWith('flow-2')
      expect(row('nurture').findComponent(StatusBadge).text()).toBe('Paused')
      expect(inlineLabels(row('nurture'))).toEqual(['Activate nurture', 'Edit nurture', 'Delete nurture'])
      toasted('success', 'Flow paused')
    })

    it('leaves the row Active and toasts when pausing fails', async () => {
      pauseFlow.mockRejectedValue(new Error('nope'))
      await loaded()
      await menuOf('nurture').props('items')[0].onSelect()
      await flushPromises()
      toasted('error', 'Failed to pause flow')
      expect(row('nurture').findComponent(StatusBadge).text()).toBe('Active')
    })
  })

  describe('delete', () => {
    it('asks first, deletes and removes the row', async () => {
      deleteFlow.mockResolvedValue()
      await loaded()
      await button(row('welcome'), 'Delete welcome').trigger('click')
      await flushPromises()
      expect(mockConfirm).toHaveBeenCalledWith({
        title: 'Delete "welcome"?',
        description: 'This action cannot be undone.',
      })
      expect(deleteFlow).toHaveBeenCalledWith('flow-1')
      expect(row('welcome')).toBeUndefined()
      toasted('success', 'Flow deleted')
    })

    it('keeps the row when the confirm is dismissed', async () => {
      mockConfirm.mockResolvedValue(false)
      await loaded()
      await menuOf('welcome').props('items')[2].onSelect()
      await flushPromises()
      expect(deleteFlow).not.toHaveBeenCalled()
      expect(row('welcome')).toBeTruthy()
    })

    it('keeps the row and shows the backend text when deleting fails', async () => {
      deleteFlow.mockRejectedValue({ response: { status: 409, data: { error: 'conflict', error_description: 'cannot delete active flow' } } })
      await loaded()
      await menuOf('winback').props('items')[2].onSelect()
      await flushPromises()
      toasted('error', 'cannot delete active flow')
      expect(row('winback')).toBeTruthy()
    })
  })

  describe('states', () => {
    it('shows the skeleton while loading', () => {
      listFlows.mockReturnValue(new Promise(() => {}))
      mountFlows()
      expect(wrapper.find('.animate-pulse').exists()).toBe(true)
    })

    it.each([[[]], [null]])('shows an empty state with the create action, and no table, for %j', async (answer) => {
      listFlows.mockResolvedValue(answer)
      await loaded()
      const empty = wrapper.findComponent(EmptyState)
      expect(empty.props('title')).toBe('No flows yet')
      expect(wrapper.findComponent(AdminTable).exists()).toBe(false)
      expect(wrapper.findComponent(PageHeader).find('[data-testid="new-flow-btn"]').exists()).toBe(false)
      await empty.find('[data-testid="new-flow-btn"]').trigger('click')
      expect(push).toHaveBeenCalledWith('/flows/new')
    })

    it('shows an error with a retry, not the empty state, when the list fails to load', async () => {
      listFlows.mockRejectedValueOnce(new Error('down'))
      await loaded()
      toasted('error', 'Failed to load flows')
      expect(wrapper.findComponent(EmptyState).exists()).toBe(false)
      const alert = wrapper.find('[role="alert"]')
      expect(alert.text()).toContain('Flows could not be loaded.')

      await alert.find('button').trigger('click')
      await flushPromises()
      expect(listFlows).toHaveBeenCalledTimes(2)
      expect(wrapper.find('[role="alert"]').exists()).toBe(false)
      expect(wrapper.findAll('tbody tr')).toHaveLength(3)
    })
  })

  it('speaks German', async () => {
    await loaded('de')
    expect(wrapper.find('[data-testid="new-flow-btn"]').text()).toBe('Neuer Flow')
    expect(wrapper.findAll('thead th').map((th) => th.text())).toEqual([
      'Name', 'Trigger', 'Status', 'Einschreibungen', 'Erstellt', '',
    ])
    expect(row('welcome').findComponent(StatusBadge).text()).toBe('Entwurf')
    expect(row('nurture').findComponent(StatusBadge).text()).toBe('Aktiv')
    expect(row('winback').findComponent(StatusBadge).text()).toBe('Pausiert')
    expect(menuOf('welcome').props('items').map((i) => i.label)).toEqual(['Aktivieren', 'Bearbeiten', 'Löschen'])
    expect(menuOf('nurture').props('items').map((i) => i.label)).toEqual(['Pausieren'])
  })
})
