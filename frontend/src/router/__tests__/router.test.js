import { describe, it, expect } from 'vitest'
import router from '../index.js'
import de from '../../locales/de.json'
import en from '../../locales/en.json'

// Pins the page titles. A route names its title as a locale key
// (`meta.titleKey`); the page header resolves it in the active language.
// If a route drifts (or a new route ships without a title), this fails so
// the change is deliberate.
const EXPECTED = {
  '/dashboard': ['nav.dashboard', 'Dashboard', 'Dashboard'],
  '/users': ['nav.users', 'Users', 'Benutzer'],
  '/clients': ['nav.clients', 'Clients', 'Clients'],
  '/branding': ['nav.branding', 'Branding', 'Branding'],
  '/contacts': ['nav.contacts', 'Contacts', 'Kontakte'],
  '/segments': ['nav.segments', 'Segments', 'Segmente'],
  '/mails': ['nav.mails', 'Mails', 'Mails'],
  '/mails/new': ['mails.new', 'New Mail', 'Neue Mail'],
  '/mails/abc123': ['mails.edit', 'Edit Mail', 'Mail bearbeiten'],
  '/campaigns': ['nav.campaigns', 'Campaigns', 'Kampagnen'],
  '/campaigns/new': ['campaigns.new', 'New Campaign', 'Neue Kampagne'],
  '/campaigns/abc123': ['campaigns.detail.title', 'Campaign', 'Kampagne'],
  '/flows': ['nav.flows', 'Flows', 'Flows'],
  '/flows/new': ['flows.new', 'New Flow', 'Neuer Flow'],
  '/flows/abc123': ['flows.detail.title', 'Flow', 'Flow'],
  '/tenants': ['nav.tenants', 'Tenants', 'Mandanten'],
  '/tenants/abc123': ['tenantDetail.title', 'Tenant Settings', 'Mandanten-Einstellungen'],
  '/settings': ['nav.settings', 'Settings', 'Einstellungen'],
  '/styleguide': ['styleguide.title', 'Styleguide', 'Styleguide'],
}

const lookup = (messages, key) => key.split('.').reduce((node, part) => node?.[part], messages)

describe('router page titles', () => {
  for (const [path, [key, english, german]] of Object.entries(EXPECTED)) {
    it(`titles ${path} "${english}" / "${german}"`, () => {
      const { meta } = router.resolve(path)
      expect(meta.titleKey).toBe(key)
      expect(meta.title).toBeUndefined()
      expect(lookup(en, key)).toBe(english)
      expect(lookup(de, key)).toBe(german)
    })
  }

  it('covers every app route so a new route cannot ship without a title', () => {
    const layout = router.options.routes.find((r) => r.path === '/' && r.children)
    const paths = layout.children.map((c) => (c.path.includes(':') ? null : `/${c.path}`)).filter(Boolean)
    for (const p of paths) {
      expect(Object.prototype.hasOwnProperty.call(EXPECTED, p), p).toBe(true)
    }
  })

  it('opens /campaigns/new as the editor, not as a campaign with the id "new"', () => {
    const { matched, params } = router.resolve('/campaigns/new')
    expect(params.id).toBeUndefined()
    expect(matched.at(-1).path).toBe('/campaigns/new')
  })

  it('opens /mails/new as the editor, not as a mail with the id "new"', () => {
    const { matched, params } = router.resolve('/mails/new')
    expect(params.id).toBeUndefined()
    expect(matched.at(-1).path).toBe('/mails/new')
  })

  it('opens /flows/new as the editor, not as a flow with the id "new"', () => {
    const { matched, params } = router.resolve('/flows/new')
    expect(params.id).toBeUndefined()
    expect(matched.at(-1).path).toBe('/flows/new')
  })

  // Every view is on the design system (plan, Task 13): no route asks the
  // layout for the old light scope any more.
  it('flags no route as legacy', () => {
    const all = (routes) => routes.flatMap((r) => [r, ...all(r.children ?? [])])
    const flagged = all(router.options.routes).filter((r) => r.meta && 'legacy' in r.meta).map((r) => r.path)
    expect(flagged).toEqual([])
    for (const p of Object.keys(EXPECTED)) expect(router.resolve(p).meta.legacy, p).toBeUndefined()
  })
})
