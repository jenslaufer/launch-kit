import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import AppLayout from '../AppLayout.vue'
import { useTenantStore } from '../../stores/tenant.js'
import { testI18n } from '../../test/i18n.js'

const mockPush = vi.fn()
let mockRoute

vi.mock('../../api/version.js', () => ({ getBackendCommit: vi.fn().mockResolvedValue('dev') }))

vi.mock('vue-router', () => ({
  useRoute: () => mockRoute,
  useRouter: () => ({ push: mockPush }),
  RouterLink: {
    template: '<a :href="to" @click="$emit(\'click\')"><slot /></a>',
    props: ['to'],
  },
  RouterView: { template: '<div data-testid="view" />' },
  createRouter: vi.fn(() => ({ beforeEach: vi.fn(), install: vi.fn() })),
  createWebHistory: vi.fn(),
}))

const MENU = 'header button[aria-controls="app-sidebar"]'
const SCRIM = '[data-testid="drawer-scrim"]'

describe('AppLayout', () => {
  let wrapper

  function mountLayout(locale = 'en') {
    wrapper = mount(AppLayout, {
      attachTo: document.body,
      global: {
        plugins: [
          testI18n(locale),
          createTestingPinia({
            createSpy: vi.fn,
            stubActions: false,
            initialState: {
              auth: { token: 'tok', adminEmail: 'admin@test.com' },
              tenant: {
                tenants: [
                  { slug: 'acme', name: 'Acme Corp' },
                  { slug: 'beta', name: 'Beta Inc' },
                ],
                isPlatformAdmin: true,
                selectedSlug: 'acme',
              },
            },
          }),
        ],
        stubs: { ToastContainer: true, ConfirmDialog: true },
      },
    })
    return wrapper
  }

  const menu = () => wrapper.find(MENU)
  const isOpen = () => menu().attributes('aria-expanded') === 'true'

  async function openDrawer() {
    mountLayout()
    await menu().trigger('click')
    await flushPromises()
    expect(isOpen()).toBe(true)
  }

  beforeEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
    mockRoute = { path: '/dashboard', meta: { titleKey: 'nav.dashboard' } }
  })
  afterEach(() => wrapper?.unmount())

  describe('page ground', () => {
    it('paints the shell from the tokens', () => {
      const classes = mountLayout().classes()
      expect(classes).toEqual(expect.arrayContaining(['bg-bg', 'text-text']))
      expect(classes.filter((c) => /-(slate|gray)-\d|-(white|black)$/.test(c))).toEqual([])
    })

    it('leaves the theme to the page and the header to the view', () => {
      mountLayout()
      const ground = wrapper.find('main > div')
      expect(ground.attributes('data-theme')).toBeUndefined()
      expect(wrapper.find('[data-theme]').exists()).toBe(false)
      expect(wrapper.find('main h1').exists()).toBe(false)
      expect(ground.find('[data-testid="view"]').exists()).toBe(true)
    })

    // The old flag for views not migrated yet has no effect any more.
    it('ignores a stray meta.legacy flag: no light scope, no layout header', () => {
      mockRoute = { path: '/users', meta: { titleKey: 'nav.users', legacy: true } }
      mountLayout()
      expect(wrapper.find('[data-theme]').exists()).toBe(false)
      expect(wrapper.find('main h1').exists()).toBe(false)
    })
  })

  describe('phone drawer', () => {
    it('is closed initially, with a menu button that says so', () => {
      mountLayout()
      expect(menu().attributes('aria-expanded')).toBe('false')
      expect(menu().attributes('aria-label')).toBe('Open navigation')
      expect(wrapper.find(SCRIM).exists()).toBe(false)
    })

    it('opens from the menu button and lays a scrim over the page', async () => {
      await openDrawer()
      expect(wrapper.find(SCRIM).classes()).toContain('bg-scrim')
    })

    it('closes on Esc and returns focus to the menu button', async () => {
      await openDrawer()
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
      await flushPromises()
      expect(isOpen()).toBe(false)
      expect(document.activeElement).toBe(menu().element)
    })

    it('closes on a scrim tap and returns focus to the menu button', async () => {
      await openDrawer()
      await wrapper.find(SCRIM).trigger('click')
      await flushPromises()
      expect(isOpen()).toBe(false)
      expect(wrapper.find(SCRIM).exists()).toBe(false)
      expect(document.activeElement).toBe(menu().element)
    })

    it('closes from the close button inside the drawer', async () => {
      await openDrawer()
      await wrapper.find('aside button[aria-label="Close navigation"]').trigger('click')
      await flushPromises()
      expect(isOpen()).toBe(false)
      expect(document.activeElement).toBe(menu().element)
    })

    it('keeps Tab and Shift+Tab inside the open drawer', async () => {
      await openDrawer()
      const tab = (shiftKey) => {
        const event = new KeyboardEvent('keydown', { key: 'Tab', shiftKey, bubbles: true, cancelable: true })
        document.activeElement.dispatchEvent(event)
        return event
      }
      const inDrawer = [...wrapper.find('aside').element.querySelectorAll('a[href], button, select')]
      const [first, last] = [inDrawer[0], inDrawer.at(-1)]
      last.focus()
      expect(tab(false).defaultPrevented).toBe(true)
      expect(document.activeElement).toBe(first)
      expect(tab(true).defaultPrevented).toBe(true)
      expect(document.activeElement).toBe(last)
    })

    it('leaves Tab alone while the drawer is closed', () => {
      mountLayout()
      const event = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true })
      document.body.dispatchEvent(event)
      expect(event.defaultPrevented).toBe(false)
    })

    it('ignores Esc while closed and leaves focus alone', async () => {
      mountLayout()
      const before = document.activeElement
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
      await flushPromises()
      expect(isOpen()).toBe(false)
      expect(document.activeElement).toBe(before)
    })

    it('toggles closed via the menu button', async () => {
      await openDrawer()
      await menu().trigger('click')
      await flushPromises()
      expect(isOpen()).toBe(false)
    })

    it('closes when a nav link is clicked', async () => {
      await openDrawer()
      await wrapper.findAll('aside a').find((a) => a.text() === 'Users').trigger('click')
      await flushPromises()
      expect(isOpen()).toBe(false)
    })

    it('closes when sign out is clicked', async () => {
      await openDrawer()
      await wrapper.findAll('aside button').find((b) => b.text() === 'Sign out').trigger('click')
      expect(mockPush).toHaveBeenCalledWith('/login')
      expect(isOpen()).toBe(false)
    })

    // Taps inside the drawer must not bubble into a close (#426).
    it('stays open when the tenant select is clicked', async () => {
      await openDrawer()
      await wrapper.find('aside select').trigger('click')
      expect(isOpen()).toBe(true)
    })

    it('stays open when a tenant option is clicked', async () => {
      await openDrawer()
      await wrapper.find('aside option[value="beta"]').trigger('click')
      expect(isOpen()).toBe(true)
    })

    it('stays open when a non-interactive sidebar area is clicked', async () => {
      await openDrawer()
      await wrapper.find('aside').trigger('click')
      await wrapper.find('aside nav p').trigger('click')
      expect(isOpen()).toBe(true)
    })

    it('switches tenant from the drawer and shows the slug in the top bar', async () => {
      await openDrawer()
      const select = wrapper.find('aside select')
      await select.trigger('click')
      await select.setValue('beta')
      expect(useTenantStore().select).toHaveBeenCalledWith('beta')
      expect(isOpen()).toBe(true)
      expect(wrapper.find('header [data-testid="topbar-tenant"]').text()).toContain('beta')
    })
  })
})
