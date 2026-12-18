// Admin UI languages. A stored choice wins; otherwise the browser language
// decides (German for de-*, English for everything else).
import { createI18n } from 'vue-i18n'
import de from './locales/de.json'
import en from './locales/en.json'

export const LOCALE_KEY = 'lk-locale'
export const LOCALES = ['de', 'en']

export function detectLocale() {
  try {
    const stored = localStorage.getItem(LOCALE_KEY)
    if (LOCALES.includes(stored)) return stored
  } catch {
    // Storage blocked (private mode): use the browser language.
  }
  return navigator.language?.toLowerCase().startsWith('de') ? 'de' : 'en'
}

export const i18n = createI18n({
  legacy: false,
  locale: detectLocale(),
  fallbackLocale: 'en',
  messages: { de, en },
})

export function setLocale(locale) {
  if (!LOCALES.includes(locale)) return
  i18n.global.locale.value = locale
  try {
    localStorage.setItem(LOCALE_KEY, locale)
  } catch {
    // Storage blocked: the language still holds for this page.
  }
  document.documentElement.lang = locale
}
