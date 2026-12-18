import { describe, it, expect } from 'vitest'
import { readFileSync, globSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { resolve } from 'node:path'
import de from '../locales/de.json'
import en from '../locales/en.json'

const SRC = resolve(fileURLToPath(import.meta.url), '../..')

/** `{ a: { b: 'x' } }` → `{ 'a.b': 'x' }` */
function flatten(messages, prefix = '') {
  return Object.entries(messages).reduce((out, [key, value]) => {
    const path = prefix ? `${prefix}.${key}` : key
    return value && typeof value === 'object'
      ? { ...out, ...flatten(value, path) }
      : { ...out, [path]: value }
  }, {})
}

/** Literal keys passed to t('…'), $t('…') or i18n.global.t('…'); dynamic keys are skipped. */
function usedKeys(source) {
  const keys = []
  for (const [, , key] of source.matchAll(/(?:^|[^\w$])\$?t\(\s*(['"`])(.*?)\1/g)) {
    if (!key.includes('${')) keys.push(key)
  }
  return keys
}

// Tests may pass unknown keys on purpose; they are not app code.
const sourceFiles = globSync('**/*.{vue,js}', { cwd: SRC })
  .filter((f) => !/(^|\/)__tests__\//.test(f) && !f.endsWith('.test.js'))

const flatDe = flatten(de)
const flatEn = flatten(en)

describe('usedKeys()', () => {
  it('finds literal keys in t(), $t() and i18n.global.t() calls', () => {
    const src = `
      {{ $t('common.save') }} {{ t("nav.users") }}
      i18n.global.t(\`common.back\`); t( 'common.more', { n: 1 })
      t(\`contacts.\${kind}\`) set('not.a.key') format('nope')`
    expect(usedKeys(src)).toEqual(['common.save', 'nav.users', 'common.back', 'common.more'])
  })
})

describe('locale files', () => {
  it('scans the app sources', () => {
    expect(sourceFiles).toContain('main.js')
    expect(sourceFiles.some((f) => f.endsWith('.vue'))).toBe(true)
  })

  it('have the same keys in de.json and en.json', () => {
    expect(Object.keys(flatDe).sort()).toEqual(Object.keys(flatEn).sort())
  })

  it.each([['de', flatDe], ['en', flatEn]])('%s.json has no empty or non-string value', (_, flat) => {
    const bad = Object.entries(flat).filter(([, v]) => typeof v !== 'string' || !v.trim())
    expect(bad).toEqual([])
  })

  it.each(['save', 'cancel', 'delete', 'edit', 'create', 'search', 'loading', 'more', 'back', 'notFound'])(
    'defines common.%s',
    (key) => {
      expect(flatEn[`common.${key}`]).toBeTruthy()
    },
  )

  it.each([
    'dashboard', 'users', 'clients', 'branding', 'marketing', 'contacts', 'segments',
    'mails', 'campaigns', 'flows', 'platform', 'tenants', 'settings', 'signOut',
  ])('defines nav.%s for the sidebar', (key) => {
    expect(flatEn[`nav.${key}`]).toBeTruthy()
  })

  it('define every literal key the sources use', () => {
    const missing = sourceFiles.flatMap((file) =>
      usedKeys(readFileSync(`${SRC}/${file}`, 'utf8'))
        .filter((key) => !(key in flatDe && key in flatEn))
        .map((key) => `${file}: ${key}`),
    )
    expect(missing).toEqual([])
  })
})

// One word for a tenant per language: German says "Mandant" everywhere, as the
// tenant switcher does; placeholders such as {tenant} are not wording.
describe('tenant wording', () => {
  const words = (value) => value.replace(/\{\w+\}/g, '')

  it('says "Mandant" and never "Tenant" in German', () => {
    expect(Object.entries(flatDe).filter(([, v]) => /tenant/i.test(words(v))).map(([k]) => k)).toEqual([])
    expect(flatDe['nav.tenants']).toBe('Mandanten')
    expect(flatDe['shell.tenant']).toBe('Mandant')
  })

  it('keeps "Tenant" in English', () => {
    expect(flatEn['nav.tenants']).toBe('Tenants')
    expect(Object.values(flatEn).some((v) => /mandant/i.test(v))).toBe(false)
  })
})
