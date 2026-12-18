// Unit-test plugin: mount(Comp, { global: { plugins: [testI18n()] } }).
// A fixed language, so tests match on its text.
import { createI18n } from 'vue-i18n'
import de from '../locales/de.json'
import en from '../locales/en.json'

export function testI18n(locale = 'en') {
  return createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { de, en } })
}
