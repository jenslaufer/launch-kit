import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, RouterLinkStub } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import FlowDetailView from '../FlowDetailView.vue'
import PageHeader from '../../components/PageHeader.vue'
import StatusBadge from '../../components/StatusBadge.vue'
import AdminTable from '../../components/AdminTable.vue'
import { useToastStore } from '../../stores/toast.js'
import { useTenantStore } from '../../stores/tenant.js'
import { useConfirm } from '../../composables/useConfirm.js'
import { testI18n } from '../../test/i18n.js'

vi.mock('../../api/flows.js', () => ({
  getFlow: vi.fn(),
  createFlow: vi.fn(),
  updateFlow: vi.fn(),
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

import { getFlow, createFlow, updateFlow } from '../../api/flows.js'

const WELCOME_YAML = [
  'flow: welcome',
  'trigger: segment.added(newsletter)',
  'steps:',
  '  - send: welcome-email',
  '  - wait: 3d',
  '  - move_to: customers',
  '  - stop',
].join('\n')

const base = {
  description: 'Onboarding sequence',
  trigger_event: 'segment_added:newsletter',
  created_at: '2024-01-01T00:00:00Z',
}
const FLOWS = {
  'flow-1': { ...base, id: 'flow-1', name: 'welcome', status: 'draft', yaml_definition: WELCOME_YAML },
  'flow-2': {
    ...base,
    id: 'flow-2',
    name: 'nurture',
    description: 'Keeps new users warm',
    trigger_event: 'signup',
    status: 'active',
    yaml_definition: 'flow: nurture\ntrigger: event(signup)\nsteps:\n  - send: tips-email\n  - stop',
  },
  'flow-3': {
    ...base,
    id: 'flow-3',
    name: 'winback',
    description: '',
    trigger_event: 'custom:churn',
    status: 'paused',
    yaml_definition: 'flow: winback\ntrigger: event(churn)\nsteps:\n  - stop',
  },
}
const ENROLLMENTS = [
  { id: 'enr-1', contact_id: 'abcdef12-0000-4000-8000-000000000001', current_step: 2, status: 'active', enrolled_at: '2024-01-02T00:00:00Z' },
  { id: 'enr-2', contact_id: '12345678-0000-4000-8000-000000000002', current_step: 4, status: 'completed', enrolled_at: '2024-01-03T00:00:00Z' },
  { id: 'enr-3', contact_id: 'feedc0de-0000-4000-8000-000000000003', current_step: 1, status: 'failed', enrolled_at: '2024-01-04T00:00:00Z' },
]

// The backend answers errors with { error, error_description }.
const failure = (status, description) => ({
  response: { status, data: { error: status === 409 ? 'conflict' : 'invalid_request', ...(description && { error_description: description }) } },
})

let wrapper

function setRoute(id) {
  for (const key of Object.keys(route)) delete route[key]
  Object.assign(route, id
    ? { path: `/flows/${id}`, params: { id }, meta: { titleKey: 'flows.detail.title' } }
    : { path: '/flows/new', params: {}, meta: { titleKey: 'flows.new' } })
}

function mountDetail({ locale } = {}) {
  wrapper = mount(FlowDetailView, {
    global: {
      plugins: [
        createTestingPinia({ createSpy: vi.fn, initialState: { tenant: { selectedSlug: 'acme' }, auth: { token: 'signed-in' } } }),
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

/** The input or textarea labelled `name` (or any of several names, e.g. English and German). */
function field(name) {
  const names = [name].flat()
  const label = wrapper.findAll('label').find((l) => names.includes(l.text().replace('*', '').trim()))
  if (!label) throw new Error(`no field "${name}"`)
  return wrapper.find(`#${CSS.escape(label.attributes('for'))}`)
}
const hasField = (name) => wrapper.findAll('label').some((l) => l.text().replace('*', '').trim() === name)
const errorOf = (input) => {
  const ids = (input.attributes('aria-describedby') || '').split(' ').filter(Boolean)
  return ids.map((id) => document.getElementById(id)?.textContent.trim()).join(' ')
}
const yaml = () => field('YAML Definition')
const description = () => field('Description')
const saveButton = () => wrapper.find('button[type="submit"]')
const title = () => wrapper.findComponent(PageHeader).find('h1').text()
const section = (name) => wrapper.findAll('section').find((s) => s.find('h2').exists() && s.find('h2').text().startsWith(name))
const steps = (heading = 'Steps') => section(heading).findAll('ol > li').map((li) => li.text().replace(/\s+/g, ' ').trim())
const enrollmentRows = () => section('Enrollments').findAll('tbody tr')
const detail = (term) => {
  const dt = wrapper.findAll('dt').find((d) => d.text() === term)
  return dt && dt.element.nextElementSibling.textContent.trim()
}

async function save() {
  await wrapper.find('form').trigger('submit')
  await flushPromises()
}

describe('FlowDetailView', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    guards.length = 0
    getFlow.mockImplementation((id) =>
      FLOWS[id]
        ? Promise.resolve({ flow: structuredClone(FLOWS[id]), enrollments: structuredClone(ENROLLMENTS) })
        : Promise.reject(failure(404, 'flow not found')),
    )
    createFlow.mockResolvedValue({ ...FLOWS['flow-1'], id: 'flow-new' })
    updateFlow.mockResolvedValue(FLOWS['flow-1'])
  })

  afterEach(() => {
    useConfirm().cancelPending()
    wrapper?.unmount()
    wrapper = null
  })

  describe('/flows/new', () => {
    it('shows only the editor: empty description and YAML, a create button, nothing else', async () => {
      await open()
      expect(title()).toBe('New Flow')
      expect(description().element.value).toBe('')
      expect(yaml().element.value).toBe('')
      expect(yaml().classes()).toContain('font-mono')
      expect(saveButton().text()).toBe('Create Flow')
      expect(getFlow).not.toHaveBeenCalled()
      expect(section('Steps')).toBeUndefined()
      expect(section('Enrollments')).toBeUndefined()
      expect(wrapper.findAll('dt')).toHaveLength(0)
      expect(wrapper.findComponent(StatusBadge).exists()).toBe(false)
    })

    it('says that name, trigger and steps come from the YAML', async () => {
      await open()
      expect(wrapper.findComponent(PageHeader).props('context')).toBe('Name, trigger and steps come from the YAML definition.')
    })

    it('links back to the list', async () => {
      await open()
      expect(wrapper.findAllComponents(RouterLinkStub).map((l) => l.props('to'))).toContain('/flows')
    })

    it('shows an example definition as placeholder', async () => {
      await open()
      expect(yaml().attributes('placeholder')).toContain('trigger: segment.added(newsletter)')
    })

    it('creates the flow, toasts and returns to the list', async () => {
      await open()
      await description().setValue('Brand new')
      await yaml().setValue('flow: brand-new\ntrigger: event(signup)\nsteps:\n  - stop')
      await save()
      expect(createFlow).toHaveBeenCalledWith({
        description: 'Brand new',
        yaml_definition: 'flow: brand-new\ntrigger: event(signup)\nsteps:\n  - stop',
      })
      expect(updateFlow).not.toHaveBeenCalled()
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Flow created')
      expect(push).toHaveBeenCalledWith('/flows')
    })

    it('a blank YAML marks the field and sends nothing (the backend requires it)', async () => {
      await open()
      await yaml().setValue('   \n  ')
      await save()
      expect(createFlow).not.toHaveBeenCalled()
      expect(errorOf(yaml())).toBe('Enter a YAML definition.')
      expect(yaml().attributes('aria-invalid')).toBe('true')

      await yaml().setValue('flow: x')
      expect(errorOf(yaml())).toBe('')
    })

    it('has a cancel button that returns to the list', async () => {
      await open()
      await wrapper.findAll('button').find((b) => b.text() === 'Cancel').trigger('click')
      expect(push).toHaveBeenCalledWith('/flows')
    })
  })

  describe.each([
    ['a draft', 'flow-1'],
    ['a paused flow', 'flow-3'],
  ])('%s at /flows/:id', (_, id) => {
    it('loads the record by id (deep link or reload) and shows name, trigger, steps and enrollments read-only', async () => {
      await open(id)
      const flow = FLOWS[id]
      expect(getFlow).toHaveBeenCalledWith(id)
      expect(title()).toBe(flow.name)
      expect(detail('Trigger')).toBe(flow.trigger_event)
      expect(section('Steps').exists()).toBe(true)
      expect(enrollmentRows()).toHaveLength(3)
    })

    it('shows the editor with today\'s two fields, prefilled', async () => {
      await open(id)
      expect(description().element.value).toBe(FLOWS[id].description)
      expect(yaml().element.value).toBe(FLOWS[id].yaml_definition)
      expect(saveButton().text()).toBe('Save Changes')
      expect(wrapper.findAll('input, textarea')).toHaveLength(2)
    })

    it('saves the changes, toasts and returns to the list', async () => {
      await open(id)
      await description().setValue('Edited description')
      await yaml().setValue(`${FLOWS[id].yaml_definition}\n`)
      await save()
      expect(updateFlow).toHaveBeenCalledWith(id, {
        description: 'Edited description',
        yaml_definition: `${FLOWS[id].yaml_definition}\n`,
      })
      expect(createFlow).not.toHaveBeenCalled()
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Flow updated')
      expect(push).toHaveBeenCalledWith('/flows')
    })
  })

  it('shows the draft and paused status', async () => {
    await open('flow-1')
    expect(wrapper.findComponent(StatusBadge).text()).toBe('Draft')
    wrapper.unmount()
    await open('flow-3')
    expect(wrapper.findComponent(StatusBadge).text()).toBe('Paused')
    expect(wrapper.findComponent(StatusBadge).props('tone')).toBe('warning')
  })

  it('falls back to empty fields when the flow has no YAML or description', async () => {
    getFlow.mockResolvedValue({ flow: { ...FLOWS['flow-1'], yaml_definition: null, description: null }, enrollments: [] })
    await open('flow-1')
    expect(yaml().element.value).toBe('')
    expect(description().element.value).toBe('')
  })

  describe('an active flow', () => {
    it('shows its steps and enrollments read-only, with no editor and no save button', async () => {
      await open('flow-2')
      expect(title()).toBe('nurture')
      expect(detail('Trigger')).toBe('signup')
      expect(steps()).toEqual(['1 Send tips-email', '2 Stop'])
      expect(enrollmentRows()).toHaveLength(3)
      expect(wrapper.find('form').exists()).toBe(false)
      expect(wrapper.find('textarea').exists()).toBe(false)
      expect(wrapper.find('input').exists()).toBe(false)
      expect(wrapper.find('button[type="submit"]').exists()).toBe(false)
      expect(wrapper.findAll('button').map((b) => b.text())).not.toContain('Save Changes')
    })

    it('shows its description read-only and says how to edit it', async () => {
      await open('flow-2')
      expect(detail('Description')).toBe('Keeps new users warm')
      expect(wrapper.findComponent(StatusBadge).text()).toBe('Active')
      expect(wrapper.findComponent(StatusBadge).props('tone')).toBe('success')
      expect(wrapper.text()).toContain('Pause the flow in the list to edit it.')
    })
  })

  describe('steps (parsed from the YAML as today)', () => {
    async function withYaml(text) {
      getFlow.mockResolvedValue({ flow: { ...FLOWS['flow-2'], yaml_definition: text }, enrollments: [] })
      await open('flow-2')
    }

    it('parses send, wait, move_to and stop in order, numbered from 1', async () => {
      await open('flow-1')
      expect(steps()).toEqual(['1 Send welcome-email', '2 Wait 3d', '3 Move to customers', '4 Stop'])
    })

    it('shows the other one-line steps the backend runs (set, move, add, remove, notify, goto)', async () => {
      await withYaml([
        'steps:',
        '  - set: tag.vip',
        '  - move: segment.customers',
        '  - add: segment.newsletter',
        '  - remove: segment.leads',
        '  - notify: sales',
        '  - goto: journey.onboarding',
        '  - stop',
      ].join('\n'))
      expect(steps()).toEqual([
        '1 Set tag.vip',
        '2 Move segment.customers',
        '3 Add to segment.newsletter',
        '4 Remove from segment.leads',
        '5 Notify sales',
        '6 Go to journey.onboarding',
        '7 Stop',
      ])
    })

    it('ignores lines that are not recognised steps', async () => {
      await withYaml([
        'flow: welcome',
        'trigger: event(signup)',
        'description: not a step',
        'steps:',
        '  - send: welcome-email',
        '  - unknown_verb: whatever',
        '  # a comment',
        '',
        '  - stop',
      ].join('\n'))
      expect(steps()).toEqual(['1 Send welcome-email', '2 Stop'])
      expect(wrapper.text()).not.toContain('unknown_verb')
      expect(wrapper.text()).not.toContain('not a step')
    })

    it('parses steps regardless of indentation', async () => {
      await withYaml(['steps:', '- send: a-mail', '        - wait: 1h', '- stop'].join('\n'))
      expect(steps()).toEqual(['1 Send a-mail', '2 Wait 1h', '3 Stop'])
    })

    it.each([[''], [null]])('renders no steps section for the definition %j, but keeps the trigger', async (text) => {
      await withYaml(text)
      expect(section('Steps')).toBeUndefined()
      expect(detail('Trigger')).toBe('signup')
    })

    describe('a flow that branches', () => {
      const BRANCH_YAML = [
        'flow: welcome',
        'trigger: event(signup)',
        'steps:',
        '  - send: welcome-email',
        '  - if: tag(vip)',
        '    then:',
        '      - send: vip-email',
        '    else:',
        '      - wait: 1d',
        '  - stop',
      ].join('\n')
      const NOTE = 'This flow branches, so its steps carry no numbers.'
      const items = () => section('Steps').findAll('li').map((li) => li.text().replace(/\s+/g, ' ').trim())

      it('lists the steps without numbers and says why', async () => {
        await withYaml(BRANCH_YAML)
        expect(section('Steps').find('ol').exists()).toBe(false)
        expect(items()).toEqual(['Send welcome-email', 'Send vip-email', 'Wait 1d', 'Stop'])
        const note = section('Steps').find('[data-testid="branch-note"]')
        expect(note.text()).toContain(NOTE)
        expect(note.text()).toContain('The “Step” column of the enrollments counts the engine’s internal steps')
      })

      it('treats a webhook step like a branch', async () => {
        await withYaml(['steps:', '  - webhook:', '      url: https://hooks.example.org/x', '  - send: a-mail'].join('\n'))
        expect(section('Steps').find('ol').exists()).toBe(false)
        expect(items()).toEqual(['Send a-mail'])
        expect(section('Steps').text()).toContain(NOTE)
      })

      it('a linear flow keeps the numbers 1 to n and shows no note', async () => {
        await open('flow-1')
        expect(steps()).toEqual(['1 Send welcome-email', '2 Wait 3d', '3 Move to customers', '4 Stop'])
        expect(section('Steps').find('[data-testid="branch-note"]').exists()).toBe(false)
      })

      it('a word "if" inside a value is no branch', async () => {
        await withYaml(['steps:', '  - send: if-you-like-it', '  - stop'].join('\n'))
        expect(steps()).toEqual(['1 Send if-you-like-it', '2 Stop'])
      })

      it('says it in German', async () => {
        getFlow.mockResolvedValue({ flow: { ...FLOWS['flow-2'], yaml_definition: BRANCH_YAML }, enrollments: [] })
        await open('flow-2', { locale: 'de' })
        expect(section('Schritte').find('[data-testid="branch-note"]').text()).toContain('Dieser Flow verzweigt sich')
      })
    })

    it('shows the saved steps, not the YAML being typed', async () => {
      await open('flow-1')
      await yaml().setValue('flow: welcome\ntrigger: event(x)\nsteps:\n  - stop')
      expect(steps()).toHaveLength(4)
    })
  })

  describe('enrollments', () => {
    it('lists contact, step, status and enrolment date with a count in the heading', async () => {
      await open('flow-2')
      expect(section('Enrollments').find('h2').text()).toBe('Enrollments (3)')
      expect(section('Enrollments').findAll('thead th').map((th) => th.text())).toEqual(['Contact', 'Step', 'Status', 'Enrolled'])
      const first = enrollmentRows()[0]
      expect(first.text()).toContain('abcdef12…')
      expect(first.find('[title]').attributes('title')).toBe(ENROLLMENTS[0].contact_id)
      expect(first.text()).toContain('2')
    })

    it('shows each enrolment status as a badge', async () => {
      await open('flow-2')
      const badges = enrollmentRows().map((r) => r.findComponent(StatusBadge))
      expect(badges.map((b) => [b.text(), b.props('tone')])).toEqual([
        ['Active', 'success'],
        ['Completed', 'neutral'],
        ['Failed', 'danger'],
      ])
    })

    it('shows an unknown enrolment status as it comes', async () => {
      getFlow.mockResolvedValue({ flow: FLOWS['flow-2'], enrollments: [{ ...ENROLLMENTS[0], status: 'mystery' }] })
      await open('flow-2')
      expect(enrollmentRows()[0].findComponent(StatusBadge).text()).toBe('mystery')
    })

    it('marks the cells for the phone layout', async () => {
      await open('flow-2')
      expect(enrollmentRows()[0].findAll('td').map((c) => c.attributes('data-phone') ?? null)).toEqual([
        'title', 'meta', 'meta', 'meta',
      ])
    })

    it('shows the empty enrolment state', async () => {
      getFlow.mockResolvedValue({ flow: FLOWS['flow-2'], enrollments: [] })
      await open('flow-2')
      expect(section('Enrollments').find('h2').text()).toBe('Enrollments (0)')
      expect(section('Enrollments').text()).toContain('No enrollments yet')
      expect(section('Enrollments').findComponent(AdminTable).exists()).toBe(false)
    })

    it('tolerates a response without an enrollments array', async () => {
      getFlow.mockResolvedValue({ flow: FLOWS['flow-2'] })
      await open('flow-2')
      expect(section('Enrollments').find('h2').text()).toBe('Enrollments (0)')
    })
  })

  describe('save errors', () => {
    const cases = [
      ['create', undefined, createFlow],
      ['update of a paused flow', 'flow-3', updateFlow],
    ]
    describe.each(cases)('on %s', (_, id, action) => {
      async function openAndType() {
        await open(id)
        await yaml().setValue('flow: welcome\ntrigger: event(churn)\nsteps:\n  - stop')
        await description().setValue('Typed by hand')
      }

      it('a 409 shows the backend message in a toast and the form keeps its content', async () => {
        action.mockRejectedValue(failure(409, 'flow name already exists'))
        await openAndType()
        await save()
        expect(useToastStore().add).toHaveBeenCalledWith('error', 'flow name already exists')
        expect(yaml().element.value).toBe('flow: welcome\ntrigger: event(churn)\nsteps:\n  - stop')
        expect(description().element.value).toBe('Typed by hand')
        expect(push).not.toHaveBeenCalled()
        expect(errorOf(yaml())).toBe('')
      })

      it('another backend error shows its text in a toast and stays', async () => {
        action.mockRejectedValue(failure(400, 'unknown mail slugs'))
        await openAndType()
        await save()
        expect(useToastStore().add).toHaveBeenCalledWith('error', 'unknown mail slugs')
        expect(push).not.toHaveBeenCalled()
      })

      it('an error without text shows the generic save-failed toast', async () => {
        action.mockRejectedValue(new Error('network'))
        await openAndType()
        await save()
        expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to save flow')
      })
    })

    it('disables the form while saving', async () => {
      updateFlow.mockReturnValue(new Promise(() => {}))
      await open('flow-1')
      await wrapper.find('form').trigger('submit')
      await flushPromises()
      expect(yaml().element.disabled).toBe(true)
      expect(description().element.disabled).toBe(true)
      expect(saveButton().attributes('aria-busy')).toBe('true')
    })
  })

  describe('not found and errors', () => {
    it.each([404, 400])('an unknown id (%i) shows a not-found state with a link to the list', async (status) => {
      getFlow.mockRejectedValue(failure(status, 'flow not found'))
      await open('nope')
      expect(wrapper.text()).toContain('Flow not found')
      const back = wrapper.findAllComponents(RouterLinkStub).filter((l) => l.props('to') === '/flows')
      expect(back.map((l) => l.text())).toContain('Back to flows')
      expect(wrapper.find('form').exists()).toBe(false)
      expect(section('Enrollments')).toBeUndefined()
      expect(useToastStore().add).not.toHaveBeenCalled()
    })

    it('another failure shows an error with a retry, not the not-found state', async () => {
      getFlow.mockRejectedValueOnce({ response: { status: 500 } })
      await open('flow-1')
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to load flow details')
      expect(wrapper.text()).not.toContain('Flow not found')
      const alert = wrapper.find('[role="alert"]')
      expect(alert.text()).toContain('The flow could not be loaded.')

      await alert.find('button').trigger('click')
      await flushPromises()
      expect(yaml().element.value).toBe(WELCOME_YAML)
    })

    it('shows a loading line, not the editor, until the flow is there', async () => {
      getFlow.mockReturnValue(new Promise(() => {}))
      await open('flow-1')
      expect(wrapper.find('[role="status"]').text()).toBe('Loading…')
      expect(wrapper.find('form').exists()).toBe(false)
    })
  })

  describe('unsaved changes', () => {
    const leave = () => guards.at(-1)()
    const confirm = useConfirm()

    it('an untouched new flow or draft leaves without a question', async () => {
      await open()
      expect(await leave()).toBe(true)
      wrapper.unmount()
      await open('flow-1')
      expect(await leave()).toBe(true)
      expect(confirm.visible.value).toBe(false)
    })

    it('a changed YAML asks before leaving; "stay" keeps the text', async () => {
      await open('flow-1')
      await yaml().setValue('flow: welcome\ntrigger: event(x)\nsteps:\n  - stop')
      const answer = leave()
      expect(confirm.title.value).toBe('Discard unsaved changes?')
      confirm.onCancel()
      expect(await answer).toBe(false)
      expect(yaml().element.value).toContain('event(x)')
    })

    it('a changed description asks; "leave" lets the navigation through', async () => {
      await open('flow-3')
      await description().setValue('Win them back')
      const answer = leave()
      confirm.onConfirm()
      expect(await answer).toBe(true)
    })

    it('a changed flow asks the browser before a reload', async () => {
      await open()
      await yaml().setValue('flow: x')
      const event = new Event('beforeunload', { cancelable: true })
      window.dispatchEvent(event)
      expect(event.defaultPrevented).toBe(true)
    })

    it('a successful save leaves without a question', async () => {
      await open('flow-1')
      await description().setValue('Changed')
      await save()
      expect(push).toHaveBeenCalledWith('/flows')
      expect(await leave()).toBe(true)
      expect(confirm.visible.value).toBe(false)
    })

    it('an active flow is read-only and never asks', async () => {
      await open('flow-2')
      expect(await leave()).toBe(true)
      expect(confirm.visible.value).toBe(false)
    })

    it('a tenant switch returns to the list without a question', async () => {
      await open()
      await yaml().setValue('flow: x')
      useTenantStore().selectedSlug = 'other'
      await flushPromises()
      expect(push).toHaveBeenCalledWith('/flows')
      expect(await leave()).toBe(true)
      expect(confirm.visible.value).toBe(false)
    })
  })

  describe('switching tenant', () => {
    it('returns to the list', async () => {
      await open('flow-1')
      useTenantStore().selectedSlug = 'other'
      await flushPromises()
      expect(push).toHaveBeenCalledWith('/flows')
    })

    it('drops the form, and a later save creates nothing in the other tenant', async () => {
      await open()
      await yaml().setValue('flow: x\ntrigger: event(y)\nsteps:\n  - stop')
      const form = wrapper.find('form').element
      useTenantStore().selectedSlug = 'other'
      await flushPromises()
      expect(wrapper.find('form').exists()).toBe(false)
      // A submit that still reaches the old form (e.g. Enter pressed during the switch).
      form.dispatchEvent(new Event('submit'))
      await flushPromises()
      expect(createFlow).not.toHaveBeenCalled()
      expect(updateFlow).not.toHaveBeenCalled()
    })

    it('never renders a flow that answers after the switch', async () => {
      let resolve
      getFlow.mockReturnValue(new Promise((r) => { resolve = r }))
      await open('flow-1')
      useTenantStore().selectedSlug = 'other'
      await flushPromises()
      resolve({ flow: structuredClone(FLOWS['flow-1']), enrollments: [] })
      await flushPromises()
      expect(push).toHaveBeenCalledWith('/flows')
      expect(wrapper.find('form').exists()).toBe(false)
      expect(section('Enrollments')).toBeUndefined()
    })

    it('a save that returns after the switch does not navigate again', async () => {
      let resolve
      updateFlow.mockReturnValue(new Promise((r) => { resolve = r }))
      await open('flow-1')
      await wrapper.find('form').trigger('submit')
      useTenantStore().selectedSlug = 'other'
      await flushPromises()
      expect(push).toHaveBeenCalledTimes(1)
      resolve(FLOWS['flow-1'])
      await flushPromises()
      expect(push).toHaveBeenCalledTimes(1)
    })
  })

  it('loads the next flow when the id in the route changes', async () => {
    await open('flow-1')
    route.params = { id: 'flow-2' }
    route.path = '/flows/flow-2'
    await flushPromises()
    expect(getFlow).toHaveBeenLastCalledWith('flow-2')
    expect(title()).toBe('nurture')
    expect(wrapper.find('form').exists()).toBe(false)
  })

  it('opens an empty editor when the router reuses the page for /flows/new', async () => {
    await open('flow-1')
    Object.assign(route, { path: '/flows/new', params: {}, meta: { titleKey: 'flows.new' } })
    await flushPromises()
    expect(title()).toBe('New Flow')
    expect(yaml().element.value).toBe('')
    expect(description().element.value).toBe('')
    expect(section('Enrollments')).toBeUndefined()
  })

  it('loads nothing when the route leaves for the list', async () => {
    await open('flow-1')
    Object.assign(route, { path: '/flows', params: {}, meta: { titleKey: 'nav.flows' } })
    await flushPromises()
    expect(getFlow).toHaveBeenCalledTimes(1)
  })

  it('a long name or trigger wraps instead of widening the page', async () => {
    await open('flow-1')
    const dd = wrapper.findAll('dt').find((d) => d.text() === 'Trigger').element.nextElementSibling
    expect(dd.className).toContain('wrap-anywhere')
  })

  it('speaks German', async () => {
    await open('flow-1', { locale: 'de' })
    expect(hasField('Beschreibung')).toBe(true)
    expect(hasField('YAML-Definition')).toBe(true)
    expect(saveButton().text()).toBe('Änderungen speichern')
    expect(wrapper.findComponent(StatusBadge).text()).toBe('Entwurf')
    expect(steps('Schritte')).toEqual(['1 Senden welcome-email', '2 Warten 3d', '3 Verschieben nach customers', '4 Stopp'])
    expect(section('Einschreibungen').find('h2').text()).toBe('Einschreibungen (3)')
    expect(detail('Trigger')).toBe('segment_added:newsletter')
  })

  it('speaks German on a new flow', async () => {
    await open(undefined, { locale: 'de' })
    expect(title()).toBe('Neuer Flow')
    expect(saveButton().text()).toBe('Flow erstellen')
  })
})
