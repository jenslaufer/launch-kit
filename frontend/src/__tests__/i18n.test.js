import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { LOCALE_KEY, LOCALES, detectLocale, i18n, setLocale } from '../i18n.js'
import { testI18n } from '../test/i18n.js'

const throwingStorage = {
  getItem: () => { throw new Error('SecurityError') },
  setItem: () => { throw new Error('SecurityError') },
}
const browserLanguage = (language) => vi.stubGlobal('navigator', { language })

beforeEach(() => {
  localStorage.clear()
  i18n.global.locale.value = 'en'
  document.documentElement.lang = 'en'
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('detectLocale', () => {
  it('uses the storage key lk-locale and offers de and en', () => {
    expect(LOCALE_KEY).toBe('lk-locale')
    expect(LOCALES).toEqual(['de', 'en'])
  })

  it.each([
    ['de-AT', 'de'],
    ['de', 'de'],
    ['DE-de', 'de'],
    ['fr-FR', 'en'],
    ['en-US', 'en'],
    ['', 'en'],
    [undefined, 'en'],
  ])('maps browser language %s to %s', (language, expected) => {
    browserLanguage(language)
    expect(detectLocale()).toBe(expected)
  })

  it('prefers a stored en over a German browser', () => {
    browserLanguage('de-DE')
    localStorage.setItem(LOCALE_KEY, 'en')
    expect(detectLocale()).toBe('en')
  })

  it('prefers a stored de over an English browser', () => {
    browserLanguage('en-US')
    localStorage.setItem(LOCALE_KEY, 'de')
    expect(detectLocale()).toBe('de')
  })

  it('ignores a stored fr and uses the browser language', () => {
    browserLanguage('de-CH')
    localStorage.setItem(LOCALE_KEY, 'fr')
    expect(detectLocale()).toBe('de')
  })

  it('falls back to the browser language when localStorage throws', () => {
    browserLanguage('de-DE')
    vi.stubGlobal('localStorage', throwingStorage)
    expect(detectLocale()).toBe('de')
  })
})

describe('i18n', () => {
  it('runs in Composition API mode with English as fallback', () => {
    expect(i18n.mode).toBe('composition')
    expect(i18n.global.fallbackLocale.value).toBe('en')
  })

  it('translates common keys in both languages', () => {
    expect(i18n.global.t('common.save', {}, { locale: 'en' })).toBe('Save')
    expect(i18n.global.t('common.save', {}, { locale: 'de' })).toBe('Speichern')
  })
})

describe('setLocale', () => {
  it('switches the language, stores it and sets <html lang>', () => {
    setLocale('de')
    expect(i18n.global.locale.value).toBe('de')
    expect(localStorage.getItem(LOCALE_KEY)).toBe('de')
    expect(document.documentElement.lang).toBe('de')
    expect(i18n.global.t('common.cancel')).toBe('Abbrechen')
  })

  it('ignores a language it does not offer', () => {
    setLocale('fr')
    expect(i18n.global.locale.value).toBe('en')
    expect(localStorage.getItem(LOCALE_KEY)).toBeNull()
    expect(document.documentElement.lang).toBe('en')
  })

  it('still switches when localStorage throws', () => {
    vi.stubGlobal('localStorage', throwingStorage)
    expect(() => setLocale('de')).not.toThrow()
    expect(i18n.global.locale.value).toBe('de')
    expect(document.documentElement.lang).toBe('de')
  })
})

describe('testI18n', () => {
  const Probe = { template: '<p>{{ $t("common.save") }}</p>' }

  it('renders English by default', () => {
    const wrapper = mount(Probe, { global: { plugins: [testI18n()] } })
    expect(wrapper.text()).toBe('Save')
  })

  it('renders the requested language', () => {
    const wrapper = mount(Probe, { global: { plugins: [testI18n('de')] } })
    expect(wrapper.text()).toBe('Speichern')
  })
})
