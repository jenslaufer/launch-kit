import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, RouterLinkStub } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import MailEditorView from '../MailEditorView.vue'
import PageHeader from '../../components/PageHeader.vue'
import MailPreview from '../../components/MailPreview.vue'
import { useToastStore } from '../../stores/toast.js'
import { useTenantStore } from '../../stores/tenant.js'
import { useConfirm } from '../../composables/useConfirm.js'
import { testI18n } from '../../test/i18n.js'

vi.mock('../../api/mails.js', () => ({
  getMail: vi.fn(),
  createMail: vi.fn(),
  updateMail: vi.fn(),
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

import { getMail, createMail, updateMail } from '../../api/mails.js'

const MAIL = {
  id: 'mail-1',
  slug: 'welcome-day1',
  subject: 'Welcome to our service',
  from_name: 'Example Shop',
  from_email: 'hello@example.org',
  html_body: '<p>Hello!</p>',
  created_at: '2024-01-01T00:00:00Z',
  updated_at: '2024-01-02T00:00:00Z',
}

const SLUG_TAKEN = 'mail slug already exists'
const CONFIRM_MAIL = 'mail is the confirmation mail of segments; keep its slug and {{.ConfirmURL}}'
// The backend answers errors with { error, error_description }.
const failure = (status, description) => ({
  response: { status, data: { error: status === 409 ? 'conflict' : 'invalid_request', ...(description && { error_description: description }) } },
})

let wrapper

function setRoute(id) {
  for (const key of Object.keys(route)) delete route[key]
  Object.assign(route, id
    ? { path: `/mails/${id}`, params: { id }, meta: { titleKey: 'mails.edit' } }
    : { path: '/mails/new', params: {}, meta: { titleKey: 'mails.new' } })
}

async function open(id, { locale } = {}) {
  setRoute(id)
  wrapper = mount(MailEditorView, {
    global: {
      plugins: [
        createTestingPinia({ createSpy: vi.fn, initialState: { tenant: { selectedSlug: 'acme' }, auth: { token: 'signed-in' } } }),
        ...(locale ? [testI18n(locale)] : []),
      ],
      stubs: { RouterLink: RouterLinkStub },
    },
    attachTo: document.body,
  })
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
const errorOf = (input) => {
  const ids = (input.attributes('aria-describedby') || '').split(' ').filter(Boolean)
  return ids.map((id) => document.getElementById(id)?.textContent.trim()).join(' ')
}
const saveButton = () => wrapper.find('button[type="submit"]')
const frame = () => wrapper.find('iframe')
const title = () => wrapper.findComponent(PageHeader).find('h1').text()

async function fillNew({ subject = 'Hello World Test', html = '<p>Hello</p>' } = {}) {
  await field(['Subject', 'Betreff']).setValue(subject)
  await field(['HTML Body', 'HTML-Inhalt']).setValue(html)
}

async function save() {
  await wrapper.find('form').trigger('submit')
  await flushPromises()
}

describe('MailEditorView', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    guards.length = 0
    getMail.mockImplementation((id) =>
      id === 'mail-1' ? Promise.resolve(structuredClone(MAIL)) : Promise.reject(failure(404, 'mail not found')),
    )
    createMail.mockResolvedValue({ ...MAIL, id: 'mail-new' })
    updateMail.mockResolvedValue(MAIL)
  })

  afterEach(() => {
    useConfirm().cancelPending()
    wrapper?.unmount()
    wrapper = null
  })

  describe('/mails/new', () => {
    it('renders an empty form beside the preview and loads nothing', async () => {
      await open()
      expect(title()).toBe('New Mail')
      for (const name of ['Subject', 'Slug', 'From Name', 'From Email', 'HTML Body']) {
        expect(field(name).element.value).toBe('')
      }
      expect(getMail).not.toHaveBeenCalled()
      expect(wrapper.find('aside').attributes('aria-labelledby')).toBeTruthy()
      expect(wrapper.find('aside h2').text()).toBe('Preview')
      expect(wrapper.findComponent(MailPreview).exists()).toBe(true)
    })

    it('links back to the list', async () => {
      await open()
      expect(wrapper.findAllComponents(RouterLinkStub).map((l) => l.props('to'))).toContain('/mails')
    })

    it('updates the preview while typing, in an iframe with exactly sandbox=""', async () => {
      await open()
      expect(frame().attributes('sandbox')).toBe('')
      await field('HTML Body').setValue('<h1>Live</h1>')
      expect(frame().attributes('srcdoc')).toBe('<h1>Live</h1>')
      await field('Subject').setValue('Typed subject')
      await field('From Name').setValue('Example Shop')
      await field('From Email').setValue('hello@example.org')
      const preview = wrapper.findComponent(MailPreview)
      expect(preview.text()).toContain('Typed subject')
      expect(preview.text()).toContain('Example Shop <hello@example.org>')
    })

    it('puts the fields first, the preview below them and the save bar last; columns only from xl', async () => {
      await open()
      const form = wrapper.find('form')
      const order = [...form.element.querySelectorAll('[data-region]')].map((el) => el.dataset.region)
      expect(order).toEqual(['fields', 'preview', 'actions'])
      // One column by default (phone); the two-column grid is a breakpoint variant.
      expect(form.classes().some((c) => /^grid-cols-/.test(c))).toBe(false)
      expect(form.classes().some((c) => c.startsWith('xl:grid-cols-'))).toBe(true)
      // While stacked, the save bar sticks to the bottom of the screen.
      const actions = form.find('[data-region="actions"]')
      expect(actions.classes()).toEqual(expect.arrayContaining(['max-xl:sticky', 'max-xl:bottom-0', 'bg-bg']))
      expect(actions.find('button[type="submit"]').exists()).toBe(true)
    })

    it('fills the slug from the subject', async () => {
      await open()
      await field('Subject').setValue('Hello World Test')
      expect(field('Slug').element.value).toBe('hello-world-test')
      await field('Subject').setValue('Ärger & Co. 2026!')
      expect(field('Slug').element.value).toBe('rger-co-2026')
    })

    it('stops filling the slug once the admin edits it by hand', async () => {
      await open()
      await field('Subject').setValue('First')
      await field('Slug').setValue('my-custom-slug')
      await field('Subject').setValue('Something Else')
      expect(field('Slug').element.value).toBe('my-custom-slug')
    })

    it('marks an invalid slug and blocks the save', async () => {
      await open()
      await fillNew()
      await field('Slug').setValue('Invalid Slug!')
      expect(field('Slug').attributes('aria-invalid')).toBe('true')
      expect(errorOf(field('Slug'))).toBe('Slug must be lowercase-kebab (a-z, 0-9, hyphen)')
      expect(saveButton().element.disabled).toBe(true)
      await save()
      expect(createMail).not.toHaveBeenCalled()
    })

    it('cuts the filled slug to 64 characters, without a trailing hyphen (the backend limit)', async () => {
      await open()
      await field('Subject').setValue('a'.repeat(80))
      expect(field('Slug').element.value).toBe('a'.repeat(64))
      // Character 64 is a hyphen: the cut drops it.
      await field('Subject').setValue(`${'b'.repeat(63)} tail of the subject`)
      expect(field('Slug').element.value).toBe('b'.repeat(63))
      expect(field('Slug').attributes('aria-invalid')).not.toBe('true')
    })

    it('saves a mail with an 80-letter subject with a slug the backend accepts', async () => {
      await open()
      await fillNew({ subject: 'Welcome '.repeat(10) })
      await save()
      const { slug } = createMail.mock.calls[0][0]
      expect(slug.length).toBeLessThanOrEqual(64)
      expect(slug).toMatch(/^[a-z0-9]+(-[a-z0-9]+)*$/)
    })

    it('marks a typed slug over 64 characters before any request', async () => {
      await open()
      await fillNew()
      await field('Slug').setValue('a'.repeat(65))
      expect(errorOf(field('Slug'))).toBe('Slug can have at most 64 characters')
      expect(saveButton().element.disabled).toBe(true)
      await save()
      expect(createMail).not.toHaveBeenCalled()
      await field('Slug').setValue('a'.repeat(64))
      expect(errorOf(field('Slug'))).toBe('')
    })

    it('marks a typed slug over 64 characters in German', async () => {
      await open(undefined, { locale: 'de' })
      await field('Slug').setValue('a'.repeat(65))
      expect(errorOf(field('Slug'))).toBe('Der Slug darf höchstens 64 Zeichen lang sein')
    })

    it('shows no slug warning', async () => {
      await open()
      expect(wrapper.text()).not.toContain('Changing the slug can break flows')
    })

    it('enables save only with subject, slug and HTML body', async () => {
      await open()
      expect(saveButton().element.disabled).toBe(true)
      await field('Subject').setValue('Only Subject')
      expect(saveButton().element.disabled).toBe(true)
      await field('HTML Body').setValue('<p>Hello</p>')
      expect(saveButton().element.disabled).toBe(false)
      await field('HTML Body').setValue('')
      expect(saveButton().element.disabled).toBe(true)
    })

    it('creates the mail, toasts and returns to the list', async () => {
      await open()
      await fillNew()
      await field('From Name').setValue('Example Shop')
      await field('From Email').setValue('hello@example.org')
      await save()
      expect(createMail).toHaveBeenCalledWith({
        slug: 'hello-world-test',
        subject: 'Hello World Test',
        from_name: 'Example Shop',
        from_email: 'hello@example.org',
        html_body: '<p>Hello</p>',
      })
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Mail created')
      expect(push).toHaveBeenCalledWith('/mails')
    })

    it('has a cancel button that returns to the list', async () => {
      await open()
      await wrapper.findAll('button').find((b) => b.text() === 'Cancel').trigger('click')
      expect(push).toHaveBeenCalledWith('/mails')
      expect(createMail).not.toHaveBeenCalled()
    })

    it('renders German', async () => {
      await open(undefined, { locale: 'de' })
      expect(title()).toBe('Neue Mail')
      expect(wrapper.find('aside h2').text()).toBe('Vorschau')
      expect(wrapper.findAll('label').map((l) => l.text().replace('*', '').trim())).toEqual(
        expect.arrayContaining(['Betreff', 'Slug', 'Absendername', 'Absender-E-Mail', 'HTML-Inhalt']),
      )
    })
  })

  describe('/mails/:id', () => {
    it('loads the record by id (deep link or reload) and fills the form and preview', async () => {
      await open('mail-1')
      expect(getMail).toHaveBeenCalledWith('mail-1')
      expect(title()).toBe('Edit Mail')
      expect(field('Subject').element.value).toBe('Welcome to our service')
      expect(field('Slug').element.value).toBe('welcome-day1')
      expect(field('From Name').element.value).toBe('Example Shop')
      expect(field('From Email').element.value).toBe('hello@example.org')
      expect(field('HTML Body').element.value).toBe('<p>Hello!</p>')
      expect(frame().attributes('srcdoc')).toBe('<p>Hello!</p>')
      expect(frame().attributes('sandbox')).toBe('')
    })

    it('shows a loading state until the mail arrives', async () => {
      getMail.mockReturnValue(new Promise(() => {}))
      await open('mail-1')
      expect(wrapper.find('[role="status"]').text()).toBe('Loading…')
      expect(wrapper.find('form').exists()).toBe(false)
    })

    it('warns that a slug change can break flows', async () => {
      await open('mail-1')
      expect(errorOf(field('Slug'))).toBe('Changing the slug can break flows that refer to this mail.')
    })

    it('keeps the slug when the subject changes', async () => {
      await open('mail-1')
      await field('Subject').setValue('A new subject')
      expect(field('Slug').element.value).toBe('welcome-day1')
    })

    it('saves the changes, toasts and returns to the list', async () => {
      await open('mail-1')
      await field('Subject').setValue('Updated subject')
      await save()
      expect(updateMail).toHaveBeenCalledWith('mail-1', {
        slug: 'welcome-day1',
        subject: 'Updated subject',
        from_name: 'Example Shop',
        from_email: 'hello@example.org',
        html_body: '<p>Hello!</p>',
      })
      expect(createMail).not.toHaveBeenCalled()
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Mail saved')
      expect(push).toHaveBeenCalledWith('/mails')
    })

    it.each([
      ['an unknown id', '00000000-0000-4000-8000-000000000000', 404],
      ['an id that is not a UUID', 'not-a-mail', 400],
    ])('%s shows a not-found state with a link to the list', async (_, id, status) => {
      getMail.mockRejectedValue(failure(status, 'mail not found'))
      await open(id)
      expect(wrapper.find('form').exists()).toBe(false)
      expect(wrapper.find('h2').text()).toBe('Mail not found')
      const back = wrapper.findAllComponents(RouterLinkStub).find((l) => l.text() === 'Back to mails')
      expect(back.props('to')).toBe('/mails')
      expect(useToastStore().add).not.toHaveBeenCalled()
    })

    it('a failed load shows an error with a retry, not the not-found state', async () => {
      getMail.mockRejectedValueOnce({ response: { status: 500 } })
      await open('mail-1')
      expect(wrapper.find('[role="alert"]').text()).toContain('The mail could not be loaded.')
      expect(wrapper.text()).not.toContain('Mail not found')
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to load mail')
      await wrapper.find('[role="alert"] button').trigger('click')
      await flushPromises()
      expect(field('Subject').element.value).toBe('Welcome to our service')
    })

    it('loads the next mail when the id in the route changes', async () => {
      getMail.mockImplementation((id) => Promise.resolve({ ...MAIL, id, subject: `Subject ${id}` }))
      await open('mail-1')
      Object.assign(route, { path: '/mails/mail-2', params: { id: 'mail-2' } })
      await flushPromises()
      expect(getMail).toHaveBeenLastCalledWith('mail-2')
      expect(field('Subject').element.value).toBe('Subject mail-2')
    })

    it('opens an empty form when the router reuses the page for /mails/new', async () => {
      await open('mail-1')
      Object.assign(route, { path: '/mails/new', params: {}, meta: { titleKey: 'mails.new' } })
      await flushPromises()
      expect(title()).toBe('New Mail')
      expect(field('Subject').element.value).toBe('')
      expect(field('Slug').element.value).toBe('')
      await field('Subject').setValue('Fresh start')
      expect(field('Slug').element.value).toBe('fresh-start')
    })

    it('loads nothing when the route leaves for the list', async () => {
      await open('mail-1')
      Object.assign(route, { path: '/mails', params: {}, meta: { titleKey: 'nav.mails' } })
      await flushPromises()
      expect(getMail).toHaveBeenCalledTimes(1)
    })

    it('renders German', async () => {
      await open('mail-1', { locale: 'de' })
      expect(title()).toBe('Mail bearbeiten')
      expect(errorOf(field('Slug'))).toBe('Slug ändern kann Flows brechen, die auf diese Mail verweisen.')
    })
  })

  // #479: only a real slug problem belongs on the slug field.
  describe('save errors', () => {
    const cases = [
      ['create', undefined, createMail, () => fillNew()],
      ['update', 'mail-1', updateMail, () => {}],
    ]

    describe.each(cases)('on %s', (_, id, action, fill) => {
      async function saveWith(error, opts) {
        action.mockRejectedValue(error)
        await open(id, opts)
        await fill()
        await save()
      }

      it('a 400 slug error marks the slug field with the backend text', async () => {
        await saveWith(failure(400, 'slug must be lowercase-kebab'))
        expect(field('Slug').attributes('aria-invalid')).toBe('true')
        expect(errorOf(field('Slug'))).toBe('slug must be lowercase-kebab')
        expect(useToastStore().add).not.toHaveBeenCalled()
        expect(push).not.toHaveBeenCalled()
      })

      it('a 409 "mail slug already exists" marks the slug field', async () => {
        await saveWith(failure(409, SLUG_TAKEN))
        expect(field('Slug').attributes('aria-invalid')).toBe('true')
        expect(errorOf(field('Slug'))).toBe('This slug already exists')
        expect(useToastStore().add).not.toHaveBeenCalled()
        expect(push).not.toHaveBeenCalled()
      })

      it('a 409 "mail slug already exists" reads German in German', async () => {
        await saveWith(failure(409, SLUG_TAKEN), { locale: 'de' })
        expect(errorOf(field('Slug'))).toBe('Dieser Slug existiert bereits')
      })

      it('any other 409 toasts the backend text unchanged and leaves the slug field clean', async () => {
        await saveWith(failure(409, CONFIRM_MAIL), { locale: 'de' })
        expect(useToastStore().add).toHaveBeenCalledWith('error', CONFIRM_MAIL)
        expect(field('Slug').attributes('aria-invalid')).toBe('false')
        expect(wrapper.text()).not.toContain('Dieser Slug existiert bereits')
        expect(wrapper.find('form').exists()).toBe(true)
        expect(push).not.toHaveBeenCalled()
      })

      it('a 409 without error_description shows the generic save-failed toast', async () => {
        await saveWith(failure(409))
        expect(useToastStore().add).toHaveBeenCalledWith('error', 'Failed to save mail')
        expect(field('Slug').attributes('aria-invalid')).toBe('false')
        expect(wrapper.find('form').exists()).toBe(true)
        expect(push).not.toHaveBeenCalled()
      })
    })

    it('a slug error clears once the admin edits the slug', async () => {
      createMail.mockRejectedValue(failure(409, SLUG_TAKEN))
      await open()
      await fillNew()
      await save()
      await field('Slug').setValue('another-slug')
      expect(field('Slug').attributes('aria-invalid')).toBe('false')
      expect(saveButton().element.disabled).toBe(false)
    })

    it('disables the form while saving', async () => {
      createMail.mockReturnValue(new Promise(() => {}))
      await open()
      await fillNew()
      await wrapper.find('form').trigger('submit')
      await flushPromises()
      expect(field('Subject').element.disabled).toBe(true)
      expect(saveButton().element.disabled).toBe(true)
    })
  })

  describe('unsaved changes', () => {
    const leave = () => guards.at(-1)()
    const confirm = useConfirm()

    it('an untouched new mail leaves without a question', async () => {
      await open()
      expect(await leave()).toBe(true)
      expect(confirm.visible.value).toBe(false)
    })

    it('a typed subject asks before leaving; "stay" keeps the text', async () => {
      await open()
      await field('Subject').setValue('Half a subject')
      const answer = leave()
      expect(confirm.visible.value).toBe(true)
      expect(confirm.title.value).toBe('Discard unsaved changes?')
      confirm.onCancel()
      expect(await answer).toBe(false)
      expect(field('Subject').element.value).toBe('Half a subject')
    })

    it('"leave" lets the navigation through', async () => {
      await open('mail-1')
      await field('HTML Body').setValue('<p>Changed</p>')
      const answer = leave()
      confirm.onConfirm()
      expect(await answer).toBe(true)
    })

    it('a loaded mail is clean until edited, and clean again when edited back', async () => {
      await open('mail-1')
      expect(await leave()).toBe(true)
      await field('Subject').setValue('Other')
      await field('Subject').setValue(MAIL.subject)
      expect(await leave()).toBe(true)
    })

    it('a changed mail asks the browser before a reload', async () => {
      await open('mail-1')
      await field('From Name').setValue('Other Shop')
      const event = new Event('beforeunload', { cancelable: true })
      window.dispatchEvent(event)
      expect(event.defaultPrevented).toBe(true)
    })

    it('a successful save leaves without a question', async () => {
      await open()
      await fillNew()
      await save()
      expect(push).toHaveBeenCalledWith('/mails')
      expect(await leave()).toBe(true)
      expect(confirm.visible.value).toBe(false)
    })

    it('a failed save keeps asking', async () => {
      createMail.mockRejectedValue(failure(500))
      await open()
      await fillNew()
      await save()
      leave()
      expect(confirm.visible.value).toBe(true)
    })

    it('a tenant switch returns to the list without a question', async () => {
      await open()
      await fillNew()
      useTenantStore().selectedSlug = 'other'
      await flushPromises()
      expect(push).toHaveBeenCalledWith('/mails')
      expect(await leave()).toBe(true)
      expect(confirm.visible.value).toBe(false)
    })
  })

  describe('switching tenant', () => {
    it('returns to the list', async () => {
      await open('mail-1')
      useTenantStore().selectedSlug = 'other'
      await flushPromises()
      expect(push).toHaveBeenCalledWith('/mails')
    })

    it('drops the form, and a later save creates nothing in the other tenant', async () => {
      await open()
      await fillNew()
      const form = wrapper.find('form').element
      useTenantStore().selectedSlug = 'other'
      await flushPromises()
      expect(wrapper.find('form').exists()).toBe(false)
      // A submit that still reaches the old form (e.g. Enter pressed during the switch).
      form.dispatchEvent(new Event('submit'))
      await flushPromises()
      expect(createMail).not.toHaveBeenCalled()
      expect(updateMail).not.toHaveBeenCalled()
    })

    it('never renders a mail that answers after the switch', async () => {
      let resolve
      getMail.mockReturnValue(new Promise((r) => { resolve = r }))
      setRoute('mail-1')
      await open('mail-1')
      useTenantStore().selectedSlug = 'other'
      await flushPromises()
      resolve(structuredClone(MAIL))
      await flushPromises()
      expect(push).toHaveBeenCalledWith('/mails')
      expect(wrapper.find('form').exists()).toBe(false)
      expect(wrapper.find('iframe').exists()).toBe(false)
    })

    it('a save that returns after the switch does not navigate again', async () => {
      let resolve
      updateMail.mockReturnValue(new Promise((r) => { resolve = r }))
      await open('mail-1')
      await wrapper.find('form').trigger('submit')
      useTenantStore().selectedSlug = 'other'
      await flushPromises()
      expect(push).toHaveBeenCalledTimes(1)
      resolve(MAIL)
      await flushPromises()
      expect(push).toHaveBeenCalledTimes(1)
    })
  })
})
