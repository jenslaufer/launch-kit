import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import AppTopBar from '../AppTopBar.vue'
import { testI18n } from '../../test/i18n.js'

describe('AppTopBar', () => {
  function mountTopBar(opts = {}) {
    return mount(AppTopBar, {
      props: { open: opts.open || false },
      attachTo: opts.attach ? document.body : undefined,
      global: {
        plugins: [
          testI18n(opts.locale),
          createTestingPinia({
            createSpy: vi.fn,
            initialState: { tenant: { selectedSlug: opts.slug || '' } },
          }),
        ],
      },
    })
  }

  beforeEach(() => vi.clearAllMocks())

  it('exists only below 48rem', () => {
    expect(mountTopBar().find('header').classes()).toContain('md:hidden')
  })

  it('paints itself from the tokens with a hairline', () => {
    const classes = mountTopBar().find('header').classes()
    expect(classes).toEqual(expect.arrayContaining(['bg-bg', 'border-b', 'border-border']))
  })

  it('shows the brand and the tenant slug', () => {
    const wrapper = mountTopBar({ slug: 'acme' })
    expect(wrapper.text()).toContain('Launch Kit')
    expect(wrapper.find('img[alt=""]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="topbar-tenant"]').text()).toBe('/ acme')
  })

  it('leaves out the tenant without a slug', () => {
    expect(mountTopBar().find('[data-testid="topbar-tenant"]').exists()).toBe(false)
  })

  it('has a labelled menu button that controls the sidebar', () => {
    const button = mountTopBar({ locale: 'de' }).find('button')
    expect(button.attributes('aria-label')).toBe('Navigation öffnen')
    expect(button.attributes('aria-controls')).toBe('app-sidebar')
  })

  it.each([
    [false, 'false'],
    [true, 'true'],
  ])('reports open=%s through aria-expanded', (open, value) => {
    expect(mountTopBar({ open }).find('button').attributes('aria-expanded')).toBe(value)
  })

  it('emits toggle-sidebar on a menu button click', async () => {
    const wrapper = mountTopBar()
    await wrapper.find('button').trigger('click')
    expect(wrapper.emitted('toggle-sidebar')).toBeTruthy()
  })

  it('focuses the menu button through focusMenu()', () => {
    const wrapper = mountTopBar({ attach: true })
    wrapper.vm.focusMenu()
    expect(document.activeElement).toBe(wrapper.find('button').element)
    wrapper.unmount()
  })
})
