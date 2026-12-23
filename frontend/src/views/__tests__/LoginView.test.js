import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import LoginView from '../LoginView.vue'
import { testI18n } from '../../test/i18n.js'
import { detectLocale } from '../../i18n.js'

const mockPush = vi.fn()

vi.mock('vue-router', () => ({
  useRouter: () => ({ push: mockPush }),
  useRoute: () => ({}),
  RouterLink: { template: '<a><slot /></a>' },
  createRouter: () => ({ beforeEach: vi.fn() }),
  createWebHistory: vi.fn(),
}))

const ERROR_BOX = '[role="alert"]'

function tenantInput(wrapper) {
  const label = wrapper.findAll('label').find((l) => l.text() === 'Tenant')
  return wrapper.find(`#${label.attributes('for')}`)
}

async function submitWithError(wrapper, err) {
  const { useAuthStore } = await import('../../stores/auth.js')
  useAuthStore().login.mockRejectedValue(err)
  await wrapper.find('form').trigger('submit.prevent')
  await flushPromises()
}

function mountLogin(i18n = testI18n()) {
  return mount(LoginView, {
    global: {
      plugins: [
        createTestingPinia({
          createSpy: vi.fn,
          initialState: { auth: { token: '', adminEmail: '' } },
        }),
        i18n,
      ],
    },
  })
}

// The language the app picks for a browser language when nothing is stored
// (main.js creates its i18n with locale: detectLocale()).
function browserI18n(language) {
  vi.stubGlobal('navigator', { language })
  return testI18n(detectLocale())
}

// A palette class (slate-50, red-700, …) or white/black; tokens only.
const PALETTE = /\b(?:bg|text|border|ring)-(?:[a-z]+-\d{2,3}|white|black)\b/

describe('LoginView', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('renders email and password inputs', () => {
    const wrapper = mountLogin()
    const inputs = wrapper.findAll('input')
    const types = inputs.map((i) => i.attributes('type'))
    expect(types).toContain('email')
    expect(types).toContain('password')
  })

  it('renders English labels and submit button', () => {
    const wrapper = mountLogin()
    const labels = wrapper.findAll('label').map((l) => l.text())
    expect(labels).toContain('Tenant')
    expect(labels.some((t) => t.includes('Email'))).toBe(true)
    expect(labels.some((t) => t.includes('Password'))).toBe(true)
    expect(wrapper.find('h1').text()).toBe('Sign in')
    expect(wrapper.find('button[type="submit"]').text()).toBe('Sign in')
    expect(wrapper.find('input[type="email"]').attributes('placeholder')).toBe('admin@example.com')
  })

  it('shows a visible help text linked to the Tenant field', () => {
    const wrapper = mountLogin()
    const hintId = tenantInput(wrapper).attributes('aria-describedby')
    expect(hintId).toBeTruthy()
    expect(wrapper.find(`#${hintId}`).text()).toBe('Leave empty for platform admin')
  })

  it('fills the dynamic viewport height so phones do not scroll', () => {
    const root = mountLogin().find('div')
    expect(root.classes()).toContain('min-h-dvh')
    expect(root.classes()).not.toContain('min-h-screen')
  })

  describe('composition of the hosted login', () => {
    it('has no card: no shadow, no rounded-xl container, no palette class', () => {
      const wrapper = mountLogin()
      const classes = [wrapper, ...wrapper.findAll('*')].flatMap((el) => el.classes())
      expect(classes.filter((c) => /^(?:[\w-]+:)*shadow(?:-|$)/.test(c))).toEqual([])
      expect(classes).not.toContain('rounded-xl')
      expect(classes.filter((c) => PALETTE.test(c))).toEqual([])
    })

    it('paints ground and text from the tokens on its own root', () => {
      const root = mountLogin().find('div')
      expect(root.classes()).toEqual(expect.arrayContaining(['bg-bg', 'text-text']))
    })

    it('puts mark and product name in a header above the form', () => {
      const wrapper = mountLogin()
      const header = wrapper.find('header')
      expect(header.exists()).toBe(true)
      expect(header.text()).toContain('launch-kit')
      expect(header.find('[aria-hidden="true"]').exists()).toBe(true)
      expect(header.find('form').exists()).toBe(false)
    })

    it('centres the form in a main landmark with one h1', () => {
      const main = mountLogin().find('main')
      expect(main.classes()).toEqual(expect.arrayContaining(['mx-auto', 'max-w-md', 'justify-center']))
      expect(main.find('form').exists()).toBe(true)
      expect(main.findAll('h1')).toHaveLength(1)
    })
  })

  describe('language follows the browser before login', () => {
    beforeEach(() => localStorage.clear())
    afterEach(() => vi.unstubAllGlobals())

    it('shows German labels and errors for a German browser', async () => {
      const wrapper = mountLogin(browserI18n('de-DE'))
      const labels = wrapper.findAll('label').map((l) => l.text())
      expect(labels.some((t) => t.includes('E-Mail'))).toBe(true)
      expect(labels.some((t) => t.includes('Passwort'))).toBe(true)
      expect(wrapper.text()).toContain('Leer lassen für Plattform-Admin')
      expect(wrapper.find('button[type="submit"]').text()).toBe('Anmelden')
      await submitWithError(wrapper, { response: { status: 401, data: { error: 'invalid_grant' } } })
      expect(wrapper.find(ERROR_BOX).text()).toBe('E-Mail oder Passwort ist falsch.')
    })

    it('shows English labels and errors for an English browser', async () => {
      const wrapper = mountLogin(browserI18n('en-GB'))
      const labels = wrapper.findAll('label').map((l) => l.text())
      expect(labels.some((t) => t.includes('Email'))).toBe(true)
      expect(wrapper.find('button[type="submit"]').text()).toBe('Sign in')
      await submitWithError(wrapper, { response: { status: 401, data: { error: 'invalid_grant' } } })
      expect(wrapper.find(ERROR_BOX).text()).toBe('Email or password is wrong.')
    })
  })

  describe('error box', () => {
    it('is absent until a login fails', () => {
      expect(mountLogin().find(ERROR_BOX).exists()).toBe(false)
    })

    it('uses the danger token, not a palette colour', async () => {
      const wrapper = mountLogin()
      await submitWithError(wrapper, { response: { status: 401 } })
      const box = wrapper.find(ERROR_BOX)
      expect(box.classes()).toContain('text-danger')
      expect(box.html()).not.toMatch(PALETTE)
    })

    it('clears on the next submit', async () => {
      const wrapper = mountLogin()
      await submitWithError(wrapper, { response: { status: 401 } })
      const { useAuthStore } = await import('../../stores/auth.js')
      useAuthStore().login.mockReturnValue(new Promise(() => {}))
      await wrapper.find('form').trigger('submit.prevent')
      expect(wrapper.find(ERROR_BOX).exists()).toBe(false)
    })
  })

  describe('Google button', () => {
    afterEach(() => vi.unstubAllEnvs())
    const google = (wrapper) => wrapper.findAll('a').find((a) => a.text() === 'Sign in with Google')

    it('is hidden unless VITE_GOOGLE_LOGIN_ENABLED is true', () => {
      vi.stubEnv('VITE_GOOGLE_LOGIN_ENABLED', 'false')
      const wrapper = mountLogin()
      expect(google(wrapper)).toBeUndefined()
      expect(wrapper.text()).not.toMatch(/\bor\b/)
    })

    it('links to the Google start of the entered tenant when enabled', async () => {
      vi.stubEnv('VITE_GOOGLE_LOGIN_ENABLED', 'true')
      vi.stubEnv('VITE_DEFAULT_TENANT', '')
      const wrapper = mountLogin()
      expect(google(wrapper).attributes('href')).toBe('/t/default/auth/google/start')
      await tenantInput(wrapper).setValue(' Acme')
      expect(google(wrapper).attributes('href')).toBe('/t/acme/auth/google/start')
      expect(google(wrapper).classes()).toContain('min-h-12')
    })
  })

  it('scales the root font only while the login page is shown', () => {
    const wrapper = mountLogin()
    expect(document.documentElement.classList.contains('login-scale')).toBe(true)
    wrapper.unmount()
    expect(document.documentElement.classList.contains('login-scale')).toBe(false)
  })

  it('uses the large input and button size', () => {
    const wrapper = mountLogin()
    wrapper.findAll('input').forEach((i) => expect(i.classes()).toContain('text-base'))
    expect(wrapper.find('button[type="submit"]').classes()).toContain('text-base')
  })

  it('contains no German UI strings in English', () => {
    const text = mountLogin().text()
    for (const german of ['Anmelden', 'E-Mail', 'Passwort', 'Identitäts', 'Leer lassen']) {
      expect(text).not.toContain(german)
    }
  })

  it('sends the tenant slug trimmed and lowercased', async () => {
    const wrapper = mountLogin()
    const { useAuthStore } = await import('../../stores/auth.js')
    const auth = useAuthStore()
    auth.login.mockResolvedValue()

    await tenantInput(wrapper).setValue('  Acme ')
    await wrapper.find('input[type="email"]').setValue('a@b.com')
    await wrapper.find('input[type="password"]').setValue('secret')
    await wrapper.find('form').trigger('submit.prevent')
    await flushPromises()

    expect(auth.login).toHaveBeenCalledWith('a@b.com', 'secret', 'acme')
  })

  it('maps the real 429 body to the rate-limit message', async () => {
    const wrapper = mountLogin()
    await submitWithError(wrapper, {
      response: { status: 429, data: { error: 'too_many_requests', error_description: 'rate limit exceeded' } },
    })
    expect(wrapper.find(ERROR_BOX).text()).toBe('Too many attempts. Please try again in a minute.')
  })

  it('maps a network error to the server-unreachable message, not the axios text', async () => {
    const wrapper = mountLogin()
    await submitWithError(wrapper, Object.assign(new Error('Network Error'), { request: {} }))
    expect(wrapper.find(ERROR_BOX).text()).toBe('Server unreachable. Please try again later.')
  })

  it('logs a failure without a response, but neither password nor code', async () => {
    const log = vi.spyOn(console, 'error').mockImplementation(() => {})
    const wrapper = mountLogin()
    await submitWithError(
      wrapper,
      Object.assign(new Error('Network Error'), {
        code: 'ERR_NETWORK',
        request: {},
        config: { data: JSON.stringify({ email: 'a@b.com', password: 'secret-pw', otp: '123456' }) },
      }),
    )
    expect(log.mock.calls).toEqual([['Sign-in failed', 'ERR_NETWORK']])
    log.mockRestore()
  })

  it('calls auth.login on form submit', async () => {
    const wrapper = mountLogin()
    const { useAuthStore } = await import('../../stores/auth.js')
    const auth = useAuthStore()
    auth.login.mockResolvedValue()

    await wrapper.find('input[type="email"]').setValue('admin@example.com')
    await wrapper.find('input[type="password"]').setValue('secret')
    await wrapper.find('form').trigger('submit.prevent')
    await flushPromises()

    expect(auth.login).toHaveBeenCalledWith('admin@example.com', 'secret', '')
  })

  it('redirects to /dashboard on successful login', async () => {
    const wrapper = mountLogin()
    const { useAuthStore } = await import('../../stores/auth.js')
    const auth = useAuthStore()
    auth.login.mockResolvedValue()

    await wrapper.find('input[type="email"]').setValue('admin@example.com')
    await wrapper.find('input[type="password"]').setValue('secret')
    await wrapper.find('form').trigger('submit.prevent')
    await flushPromises()

    expect(mockPush).toHaveBeenCalledWith('/dashboard')
  })

  it('shows the admin-rights message when the role check fails', async () => {
    const wrapper = mountLogin()
    const { useAuthStore } = await import('../../stores/auth.js')
    const auth = useAuthStore()
    auth.login.mockRejectedValue(Object.assign(new Error('not_admin'), { code: 'not_admin' }))

    await wrapper.find('form').trigger('submit.prevent')
    await flushPromises()

    expect(wrapper.find(ERROR_BOX).text()).toBe('This account has no admin rights.')
  })

  it('maps a 401 API error to the wrong-credentials message, not the raw string', async () => {
    const wrapper = mountLogin()
    const { useAuthStore } = await import('../../stores/auth.js')
    const auth = useAuthStore()
    const err = { response: { status: 401, data: { error: 'invalid_grant', error_description: 'invalid credentials' } } }
    auth.login.mockRejectedValue(err)

    await wrapper.find('form').trigger('submit.prevent')
    await flushPromises()

    expect(wrapper.find(ERROR_BOX).text()).toBe('Email or password is wrong.')
  })

  it('names the entered slug in the unknown-tenant message', async () => {
    const wrapper = mountLogin()
    const { useAuthStore } = await import('../../stores/auth.js')
    const auth = useAuthStore()
    auth.login.mockRejectedValue({ response: { status: 404, data: { error: 'unknown_tenant' } } })

    await wrapper.find('input[type="email"]').setValue('a@b.com')
    await tenantInput(wrapper).setValue('doesnotexist')
    await wrapper.find('form').trigger('submit.prevent')
    await flushPromises()

    expect(wrapper.find(ERROR_BOX).text()).toBe('Tenant “doesnotexist” not found.')
  })

  describe('"Forgot password?" link', () => {
    const forgotLink = (wrapper) => wrapper.findAll('a').find((a) => a.text() === 'Forgot password?')

    afterEach(() => vi.unstubAllEnvs())

    it.each([
      ['', '/t/default/auth/forgot-password'],
      ['acme', '/t/acme/auth/forgot-password'],
      ['  Acme ', '/t/acme/auth/forgot-password'],
      ['../x?y', '/t/..%2Fx%3Fy/auth/forgot-password'],
    ])('tenant %j links to %s', async (tenant, href) => {
      vi.stubEnv('VITE_DEFAULT_TENANT', '')
      const wrapper = mountLogin()
      await tenantInput(wrapper).setValue(tenant)
      expect(forgotLink(wrapper).attributes('href')).toBe(href)
    })

    it('falls back to VITE_DEFAULT_TENANT for an empty tenant', () => {
      vi.stubEnv('VITE_DEFAULT_TENANT', 'platform')
      expect(forgotLink(mountLogin()).attributes('href')).toBe('/t/platform/auth/forgot-password')
    })
  })

  describe('two-factor code step', () => {
    const MFA = { response: { status: 401, data: { error: 'mfa_required' } } }
    const refusal = (status, error) => ({ response: { status, data: { error } } })
    const codeInput = (wrapper) => wrapper.find('input[autocomplete="one-time-code"]')
    const button = (wrapper, name) => wrapper.findAll('button').find((b) => b.text() === name)

    async function toCodeStep(i18n) {
      const wrapper = mount(LoginView, {
        attachTo: document.body,
        global: { plugins: [createTestingPinia({ createSpy: vi.fn }), i18n ?? testI18n()] },
      })
      await tenantInput(wrapper).setValue('acme')
      await wrapper.find('input[type="email"]').setValue('a@b.com')
      await wrapper.find('input[type="password"]').setValue('secret')
      await submitWithError(wrapper, MFA)
      return wrapper
    }

    let wrapper
    afterEach(() => wrapper?.unmount())

    it('asks for the code in place of the password form, without an error', async () => {
      wrapper = await toCodeStep()
      expect(codeInput(wrapper).exists()).toBe(true)
      expect(wrapper.findAll('input')).toHaveLength(1)
      expect(wrapper.find('h1').text()).toBe('Two-factor authentication')
      expect(wrapper.text()).toContain('recovery code')
      expect(wrapper.find(ERROR_BOX).exists()).toBe(false)
      expect(document.activeElement).toBe(codeInput(wrapper).element)
    })

    it('sends email, password and code together and opens the dashboard', async () => {
      wrapper = await toCodeStep()
      const { useAuthStore } = await import('../../stores/auth.js')
      const auth = useAuthStore()
      auth.login.mockResolvedValue()
      await codeInput(wrapper).setValue(' 123456 ')
      await wrapper.find('form').trigger('submit.prevent')
      await flushPromises()
      expect(auth.login).toHaveBeenLastCalledWith('a@b.com', 'secret', 'acme', '123456')
      expect(mockPush).toHaveBeenCalledWith('/dashboard')
    })

    it.each([
      [401, 'invalid_otp', 'The code is wrong or already used.'],
      [401, 'mfa_required', 'The code is wrong or already used.'],
      [429, 'mfa_blocked', 'Too many wrong codes. Please try again in 15 minutes.'],
      [429, 'too_many_requests', 'Too many attempts. Please try again in a minute.'],
    ])('after %i %s keeps the emptied, focused code field and says why', async (status, error, message) => {
      wrapper = await toCodeStep()
      await codeInput(wrapper).setValue('000000')
      await submitWithError(wrapper, refusal(status, error))
      expect(wrapper.find(ERROR_BOX).text()).toBe(message)
      expect(codeInput(wrapper).element.value).toBe('')
      expect(document.activeElement).toBe(codeInput(wrapper).element)
    })

    it('returns to the emptied password field when the password no longer fits', async () => {
      wrapper = await toCodeStep()
      await codeInput(wrapper).setValue('123456')
      await submitWithError(wrapper, refusal(401, 'invalid_grant'))
      expect(wrapper.find(ERROR_BOX).text()).toBe('Email or password is wrong.')
      expect(wrapper.find('input[type="password"]').element.value).toBe('')
    })

    it('returns to the password form for a user without admin rights', async () => {
      wrapper = await toCodeStep()
      await codeInput(wrapper).setValue('123456')
      await submitWithError(wrapper, Object.assign(new Error('not_admin'), { code: 'not_admin' }))
      expect(wrapper.find(ERROR_BOX).text()).toBe('This account has no admin rights.')
      expect(wrapper.find('input[type="email"]').exists()).toBe(true)
    })

    it('Back clears code, password and error, and keeps tenant and email', async () => {
      wrapper = await toCodeStep()
      await codeInput(wrapper).setValue('000000')
      await submitWithError(wrapper, refusal(401, 'invalid_otp'))
      await button(wrapper, 'Back').trigger('click')
      expect(wrapper.find(ERROR_BOX).exists()).toBe(false)
      expect(wrapper.find('input[type="password"]').element.value).toBe('')
      expect(wrapper.find('input[type="email"]').element.value).toBe('a@b.com')
      expect(tenantInput(wrapper).element.value).toBe('acme')
      await submitWithError(wrapper, MFA)
      expect(codeInput(wrapper).element.value).toBe('')
    })

    it('speaks German in a German browser', async () => {
      wrapper = mountLogin(testI18n('de'))
      await submitWithError(wrapper, MFA)
      expect(wrapper.find('h1').text()).toBe('Zwei-Faktor-Anmeldung')
      await submitWithError(wrapper, refusal(401, 'invalid_otp'))
      expect(wrapper.find(ERROR_BOX).text()).toBe('Der Code ist falsch oder schon benutzt.')
      expect(button(wrapper, 'Zurück')).toBeDefined()
    })
  })

  it('disables inputs during loading', async () => {
    const wrapper = mountLogin()
    const { useAuthStore } = await import('../../stores/auth.js')
    const auth = useAuthStore()

    // Never resolves — stays in loading state
    auth.login.mockReturnValue(new Promise(() => {}))

    await wrapper.find('form').trigger('submit.prevent')
    await flushPromises()

    const inputs = wrapper.findAll('input')
    inputs.forEach((input) => {
      expect(input.attributes('disabled')).toBeDefined()
    })
  })
})
