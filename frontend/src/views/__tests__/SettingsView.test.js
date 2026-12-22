import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import SettingsView from '../SettingsView.vue'
import { i18n, setLocale, LOCALE_KEY } from '../../i18n.js'
import { setThemeChoice, THEME_KEY } from '../../theme.js'
import { changePassword } from '../../api/account.js'
import { authClient } from '../../api/client.js'
import router from '../../router/index.js'
import { useAuthStore } from '../../stores/auth.js'
import { useToastStore } from '../../stores/toast.js'

// Spies that keep the real behaviour, so the test sees stored choices too.
vi.mock('../../theme.js', async (importOriginal) => {
  const real = await importOriginal()
  return { ...real, setThemeChoice: vi.fn(real.setThemeChoice) }
})
vi.mock('../../i18n.js', async (importOriginal) => {
  const real = await importOriginal()
  return { ...real, setLocale: vi.fn(real.setLocale) }
})
vi.mock('vue-router', () => ({
  useRoute: () => ({ path: '/settings', meta: { titleKey: 'nav.settings' } }),
}))
// The real changePassword behind a spy: most tests stub its answer, the
// invalid_grant test lets it run through the real client and its interceptor.
vi.mock('../../api/account.js', async (importOriginal) => {
  const real = await importOriginal()
  return { changePassword: vi.fn(real.changePassword) }
})
vi.mock('../../router/index.js', () => ({ default: { push: vi.fn(() => Promise.resolve()) } }))

const html = document.documentElement

describe('SettingsView', () => {
  let wrapper

  // The app's own i18n instance: setLocale() switches it, the view re-renders.
  function mountView() {
    wrapper = mount(SettingsView, {
      attachTo: document.body,
      global: { plugins: [i18n, createTestingPinia({ createSpy: vi.fn })] },
    })
    return wrapper
  }

  const radio = (name, value) => wrapper.find(`input[type="radio"][name="${name}"][value="${value}"]`)
  const labelOf = (input) => input.element.closest('label').textContent.trim()

  beforeEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
    html.removeAttribute('data-theme')
    i18n.global.locale.value = 'en'
  })
  afterEach(() => {
    wrapper?.unmount()
    html.removeAttribute('data-theme')
    i18n.global.locale.value = 'en'
  })

  it('shows the page title from meta.titleKey in a PageHeader', () => {
    mountView()
    expect(wrapper.findAll('h1').map((h) => h.text())).toEqual(['Settings'])
  })

  describe('theme', () => {
    it('offers System, Light and Dark', () => {
      mountView()
      expect(['system', 'light', 'dark'].map((v) => labelOf(radio('theme', v)))).toEqual(['System', 'Light', 'Dark'])
    })

    it('labels the choices in German', async () => {
      i18n.global.locale.value = 'de'
      mountView()
      expect(['system', 'light', 'dark'].map((v) => labelOf(radio('theme', v)))).toEqual(['System', 'Hell', 'Dunkel'])
    })

    it('checks the stored choice', () => {
      localStorage.setItem(THEME_KEY, 'light')
      mountView()
      expect(radio('theme', 'light').element.checked).toBe(true)
    })

    it('checks System without a stored choice', () => {
      mountView()
      expect(radio('theme', 'system').element.checked).toBe(true)
    })

    it('choosing Dark calls setThemeChoice and applies it at once', async () => {
      mountView()
      await radio('theme', 'dark').setValue()
      expect(setThemeChoice).toHaveBeenCalledWith('dark')
      expect(html.getAttribute('data-theme')).toBe('dark')
      expect(localStorage.getItem(THEME_KEY)).toBe('dark')
    })

    it('choosing System removes the pinned theme', async () => {
      localStorage.setItem(THEME_KEY, 'dark')
      html.setAttribute('data-theme', 'dark')
      mountView()
      await radio('theme', 'system').setValue()
      expect(setThemeChoice).toHaveBeenCalledWith('system')
      expect(html.hasAttribute('data-theme')).toBe(false)
    })
  })

  describe('language', () => {
    it('offers Deutsch and English, each in its own language', () => {
      mountView()
      expect(['de', 'en'].map((v) => labelOf(radio('locale', v)))).toEqual(['Deutsch', 'English'])
    })

    it('checks the active language', () => {
      mountView()
      expect(radio('locale', 'en').element.checked).toBe(true)
    })

    it('choosing Deutsch calls setLocale and switches the page title at once', async () => {
      mountView()
      await radio('locale', 'de').setValue()
      await flushPromises()
      expect(setLocale).toHaveBeenCalledWith('de')
      expect(wrapper.find('h1').text()).toBe('Einstellungen')
      expect(localStorage.getItem(LOCALE_KEY)).toBe('de')
      expect(html.lang).toBe('de')
    })

    it('choosing English switches back', async () => {
      i18n.global.locale.value = 'de'
      mountView()
      expect(wrapper.find('h1').text()).toBe('Einstellungen')
      await radio('locale', 'en').setValue()
      await flushPromises()
      expect(setLocale).toHaveBeenCalledWith('en')
      expect(wrapper.find('h1').text()).toBe('Settings')
    })
  })

  describe('page', () => {
    it('groups appearance, language and password by hairlines, without a card', () => {
      mountView()
      const sections = wrapper.findAll('section')
      expect(sections.map((s) => s.find('h2').text())).toEqual(['Appearance', 'Language', 'Change Password'])
      for (const s of sections) {
        expect(s.classes()).toEqual(expect.arrayContaining(['border-t', 'border-border']))
        expect(s.attributes('aria-labelledby')).toBe(s.find('h2').attributes('id'))
      }
      // No card: the form sits directly in its section, and nothing draws a box shadow.
      expect(wrapper.get('form').element.parentElement).toBe(sections[2].element)
      const classes = wrapper.findAll('*').flatMap((el) => el.classes())
      expect(classes.filter((c) => /^(shadow|rounded-xl|bg-white)/.test(c))).toEqual([])
    })

    it('puts the language choice in a group named by its heading', () => {
      mountView()
      const group = radio('locale', 'de').element.closest('fieldset')
      expect(document.getElementById(group.getAttribute('aria-labelledby')).textContent.trim()).toBe('Language')
    })
  })

  describe('password form', () => {
    const fields = () => wrapper.findAll('input[type="password"]')
    const fill = async (current, next, confirm) => {
      const [a, b, c] = fields()
      await a.setValue(current)
      await b.setValue(next)
      await c.setValue(confirm)
    }
    const submit = () => wrapper.get('form').trigger('submit')
    const fieldLabels = () => wrapper.findAll('form label').map((l) => l.text().replace(/\s*\*$/, ''))

    it('keeps the three fields and the submit button', () => {
      mountView()
      expect(fields()).toHaveLength(3)
      expect(fieldLabels()).toEqual(['Current Password', 'New Password', 'Confirm New Password'])
      expect(wrapper.get('button[type="submit"]').text()).toBe('Change Password')
    })

    it('is worded in German', () => {
      i18n.global.locale.value = 'de'
      mountView()
      expect(fieldLabels()).toEqual(['Aktuelles Passwort', 'Neues Passwort', 'Neues Passwort bestätigen'])
      expect(wrapper.get('button[type="submit"]').text()).toBe('Passwort ändern')
    })

    it('follows the theme: no light scope around the form', () => {
      mountView()
      expect(wrapper.find('[data-theme]').exists()).toBe(false)
      expect(wrapper.get('form').element.closest('[data-theme]')).toBeNull()
    })

    it('requires the current password', async () => {
      mountView()
      await fill('', 'ValidNew-pw-1', 'ValidNew-pw-1')
      await submit()
      expect(wrapper.text()).toContain('Current password is required')
      expect(changePassword).not.toHaveBeenCalled()
    })

    it('rejects a new password shorter than 12 characters', async () => {
      mountView()
      await fill('changeme', 'elf-zeichen', 'elf-zeichen')
      await submit()
      expect(wrapper.text()).toContain('Password must be at least 12 characters')
      expect(changePassword).not.toHaveBeenCalled()
    })

    it('rejects a confirmation that does not match', async () => {
      mountView()
      await fill('changeme', 'ValidNew-pw-1', 'DifferentPw-2')
      await submit()
      expect(wrapper.text()).toContain('Passwords do not match')
      expect(changePassword).not.toHaveBeenCalled()
    })

    it('shows the validation errors in German', async () => {
      i18n.global.locale.value = 'de'
      mountView()
      await fill('', 'kurz', 'anders')
      await submit()
      expect(wrapper.text()).toContain('Bitte das aktuelle Passwort eingeben.')
      expect(wrapper.text()).toContain('Das Passwort braucht mindestens 12 Zeichen.')
      expect(wrapper.text()).toContain('Die Passwörter stimmen nicht überein.')
    })

    it('marks an invalid field for assistive technology', async () => {
      mountView()
      await fill('changeme', 'ValidNew-pw-1', 'DifferentPw-2')
      await submit()
      expect(fields()[2].attributes('aria-invalid')).toBe('true')
    })

    it('changes the password, confirms it and clears the fields', async () => {
      changePassword.mockResolvedValueOnce({})
      mountView()
      await fill('changeme', 'ValidNew-pw-1', 'ValidNew-pw-1')
      await submit()
      await flushPromises()
      expect(changePassword).toHaveBeenCalledWith('changeme', 'ValidNew-pw-1')
      expect(useToastStore().add).toHaveBeenCalledWith('success', 'Password changed successfully')
      expect(fields().map((f) => f.element.value)).toEqual(['', '', ''])
    })

    it('disables the form while the request runs', async () => {
      let finish
      changePassword.mockReturnValueOnce(new Promise((r) => (finish = r)))
      mountView()
      await fill('changeme', 'ValidNew-pw-1', 'ValidNew-pw-1')
      await submit()
      expect(wrapper.get('button[type="submit"]').attributes('disabled')).toBeDefined()
      expect(fields().every((f) => f.attributes('disabled') !== undefined)).toBe(true)
      finish({})
      await flushPromises()
      expect(wrapper.get('button[type="submit"]').attributes('disabled')).toBeUndefined()
    })

    it('shows the server\'s error text and keeps the input', async () => {
      changePassword.mockRejectedValueOnce({ response: { status: 400, data: { error_description: 'Password too long' } } })
      mountView()
      await fill('changeme', 'ValidNew-pw-1', 'ValidNew-pw-1')
      await submit()
      await flushPromises()
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Password too long')
      expect(fields()[0].element.value).toBe('changeme')
    })

    it('falls back to a translated message when the server gives none', async () => {
      i18n.global.locale.value = 'de'
      changePassword.mockRejectedValueOnce(new Error('Network Error'))
      mountView()
      await fill('changeme', 'ValidNew-pw-1', 'ValidNew-pw-1')
      await submit()
      await flushPromises()
      expect(useToastStore().add).toHaveBeenCalledWith('error', 'Das Passwort konnte nicht geändert werden.')
    })

    describe('through the real API client', () => {
      let adapter
      beforeEach(() => {
        adapter = authClient.defaults.adapter
      })
      afterEach(() => {
        authClient.defaults.adapter = adapter
      })

      const answer401 = (data) => (config) =>
        Promise.reject(Object.assign(new Error('Request failed with status code 401'), {
          config,
          response: { status: 401, data },
        }))

      it('shows the error for a wrong current password (401 invalid_grant) and keeps the admin signed in', async () => {
        authClient.defaults.adapter = answer401({ error: 'invalid_grant', error_description: 'Current password is incorrect' })
        mountView()
        await fill('definitely-wrong', 'ValidNew-pw-1', 'ValidNew-pw-1')
        await submit()
        await flushPromises()
        expect(useToastStore().add).toHaveBeenCalledWith('error', 'Current password is incorrect')
        expect(useAuthStore().logout).not.toHaveBeenCalled()
        expect(router.push).not.toHaveBeenCalled()
      })

      it('still signs the admin out on any other 401 from the password endpoint', async () => {
        authClient.defaults.adapter = answer401({ error: 'invalid_token' })
        mountView()
        await fill('changeme', 'ValidNew-pw-1', 'ValidNew-pw-1')
        await submit()
        await flushPromises()
        expect(useAuthStore().logout).toHaveBeenCalled()
        expect(router.push).toHaveBeenCalledWith('/login')
      })
    })
  })
})
