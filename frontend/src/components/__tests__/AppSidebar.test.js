import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import AppSidebar from '../AppSidebar.vue'
import { useTenantStore } from '../../stores/tenant.js'
import { getBackendCommit } from '../../api/version.js'
import { testI18n } from '../../test/i18n.js'

const mockPush = vi.fn()
let mockRoute = { path: '/dashboard' }

vi.mock('../../api/version.js', () => ({ getBackendCommit: vi.fn() }))

vi.mock('vue-router', () => ({
  useRoute: () => mockRoute,
  useRouter: () => ({ push: mockPush }),
  RouterLink: {
    template: '<a :href="to" @click="$emit(\'click\')"><slot /></a>',
    props: ['to'],
  },
  createRouter: vi.fn(() => ({ beforeEach: vi.fn(), install: vi.fn() })),
  createWebHistory: vi.fn(),
}))

const twoTenants = [
  { slug: 'acme', name: 'Acme Corp' },
  { slug: 'beta', name: 'Beta Inc' },
]

describe('AppSidebar', () => {
  function mountSidebar(opts = {}) {
    return mount(AppSidebar, {
      props: { open: opts.open || false },
      attachTo: opts.attach ? document.body : undefined,
      global: {
        plugins: [
          testI18n(opts.locale),
          createTestingPinia({
            createSpy: vi.fn,
            initialState: {
              auth: { token: 'tok', adminEmail: 'admin@test.com' },
              tenant: {
                tenants: opts.tenants || [],
                isPlatformAdmin: opts.isPlatformAdmin || false,
                selectedSlug: opts.selectedSlug || '',
              },
            },
          }),
        ],
      },
    })
  }

  const link = (wrapper, text) => wrapper.findAll('a').find((a) => a.text() === text)
  const button = (wrapper, text) => wrapper.findAll('button').find((b) => b.text() === text)
  const labels = (wrapper) => wrapper.findAll('nav p').map((p) => p.text())

  beforeEach(() => {
    vi.clearAllMocks()
    vi.unstubAllEnvs()
    mockRoute = { path: '/dashboard' }
    getBackendCommit.mockResolvedValue('dev')
  })

  describe('look', () => {
    it('is a light sidebar on the page background with a hairline', () => {
      const classes = mountSidebar().find('aside').classes()
      expect(classes).toEqual(expect.arrayContaining(['bg-bg', 'border-r', 'border-border']))
      expect(classes.filter((c) => /-(slate|gray)-\d|-(white|black)$/.test(c))).toEqual([])
    })

    it('names the sidebar for assistive technology', () => {
      expect(mountSidebar().find('aside').attributes('aria-label')).toBe('Main navigation')
    })

    it('keeps the heroicons, in the muted tone and hidden from screen readers', () => {
      const icon = link(mountSidebar(), 'Users').find('svg')
      expect(icon.classes()).toContain('text-muted')
      expect(icon.attributes('aria-hidden')).toBe('true')
    })
  })

  describe('sections', () => {
    it('labels the sections IAM, Marketing and Platform for a platform admin', () => {
      expect(labels(mountSidebar({ isPlatformAdmin: true }))).toEqual(['IAM', 'Marketing', 'Platform'])
    })

    it('takes the section labels from the locale', () => {
      expect(labels(mountSidebar({ isPlatformAdmin: true, locale: 'de' }))).toEqual(['IAM', 'Marketing', 'Plattform'])
    })

    it('lists the IAM and Marketing items', () => {
      const text = mountSidebar().text()
      for (const item of ['Dashboard', 'Users', 'Clients', 'Branding', 'Contacts', 'Segments', 'Mails', 'Campaigns', 'Flows']) {
        expect(text).toContain(item)
      }
    })

    it('shows the Platform section with Tenants for a platform admin', () => {
      const wrapper = mountSidebar({ isPlatformAdmin: true })
      expect(link(wrapper, 'Tenants').attributes('href')).toBe('/tenants')
    })

    it('hides the Platform section and Tenants from a tenant admin', () => {
      const wrapper = mountSidebar({ isPlatformAdmin: false })
      expect(labels(wrapper)).toEqual(['IAM', 'Marketing'])
      expect(link(wrapper, 'Tenants')).toBeUndefined()
    })

    it('translates the items', () => {
      const wrapper = mountSidebar({ locale: 'de' })
      expect(link(wrapper, 'Benutzer').attributes('href')).toBe('/users')
      expect(link(wrapper, 'Einstellungen').attributes('href')).toBe('/settings')
      expect(button(wrapper, 'Abmelden')).toBeDefined()
    })
  })

  describe('active item', () => {
    it('marks the current page with aria-current, bold text and the bar', () => {
      mockRoute = { path: '/users' }
      const active = link(mountSidebar(), 'Users')
      expect(active.attributes('aria-current')).toBe('page')
      expect(active.classes()).toEqual(expect.arrayContaining(['font-semibold', 'text-text', 'before:w-[3px]', 'before:bg-primary']))
    })

    it('leaves the other items unmarked and muted', () => {
      mockRoute = { path: '/users' }
      const other = link(mountSidebar(), 'Clients')
      expect(other.attributes('aria-current')).toBeUndefined()
      expect(other.classes()).toContain('text-muted')
      expect(other.classes()).not.toContain('font-semibold')
    })

    it('marks the list item on its detail page', () => {
      mockRoute = { path: '/tenants/abc123' }
      expect(link(mountSidebar({ isPlatformAdmin: true }), 'Tenants').attributes('aria-current')).toBe('page')
    })

    it('does not mark an item whose path is only a prefix of another word', () => {
      mockRoute = { path: '/mailsettings' }
      expect(link(mountSidebar(), 'Mails').attributes('aria-current')).toBeUndefined()
    })

    it('marks Settings in the footer', () => {
      mockRoute = { path: '/settings' }
      expect(link(mountSidebar(), 'Settings').attributes('aria-current')).toBe('page')
    })
  })

  describe('tenant switcher', () => {
    it('lists the tenants for a platform admin', () => {
      const select = mountSidebar({ isPlatformAdmin: true, tenants: twoTenants }).find('select')
      expect(select.attributes('aria-label')).toBe('Switch tenant')
      expect(select.findAll('option').map((o) => o.text())).toEqual(['Acme Corp', 'Beta Inc'])
    })

    it('shows the current tenant by name', () => {
      const wrapper = mountSidebar({ isPlatformAdmin: true, tenants: twoTenants, selectedSlug: 'beta' })
      expect(wrapper.find('[data-testid="tenant-name"]').text()).toBe('Beta Inc')
    })

    it('is hidden for a tenant admin, who sees the own tenant instead', () => {
      const wrapper = mountSidebar({ isPlatformAdmin: false, selectedSlug: 'acme' })
      expect(wrapper.find('select').exists()).toBe(false)
      expect(wrapper.find('[data-testid="tenant-name"]').text()).toBe('acme')
    })

    it('truncates a 60-character tenant name and keeps the full text in title', () => {
      const name = 'Gesellschaft für angewandte Datenanalyse und Beratung mbH 01'
      expect(name).toHaveLength(60)
      const wrapper = mountSidebar({ isPlatformAdmin: true, tenants: [{ slug: 'long', name }], selectedSlug: 'long' })
      const el = wrapper.find('[data-testid="tenant-name"]')
      expect(el.classes()).toContain('truncate')
      expect(el.attributes('title')).toBe(name)
      expect(el.element.parentElement.classList).toContain('min-w-0')
      expect(wrapper.find('select').attributes('title')).toBe(name)
    })

    it('uses a 16px font so iOS does not zoom on focus', () => {
      const classes = mountSidebar({ isPlatformAdmin: true, tenants: twoTenants }).find('select').classes()
      expect(classes).toContain('text-base')
      expect(classes).not.toContain('text-sm')
    })

    it('selects the chosen tenant on change', async () => {
      const wrapper = mountSidebar({ isPlatformAdmin: true, tenants: twoTenants, selectedSlug: 'acme' })
      await wrapper.find('select').setValue('beta')
      expect(useTenantStore().select).toHaveBeenCalledWith('beta')
    })

    it('does not emit close when the tenant select is clicked or changed', async () => {
      const wrapper = mountSidebar({ open: true, isPlatformAdmin: true, tenants: twoTenants })
      const select = wrapper.find('select')
      await select.trigger('click')
      await select.setValue('beta')
      expect(wrapper.emitted('close')).toBeFalsy()
    })
  })

  describe('footer', () => {
    it('shows the signed-in admin and the role', () => {
      const text = mountSidebar({ isPlatformAdmin: true }).find('[data-testid="who"]').text()
      expect(text).toContain('admin@test.com')
      expect(text).toContain('Platform admin')
    })

    it('names a tenant admin as such', () => {
      expect(mountSidebar().find('[data-testid="who"]').text()).toContain('Tenant admin')
    })

    it('renders the brand name', () => {
      const wrapper = mountSidebar()
      expect(wrapper.text()).toContain('Launch Kit')
      expect(wrapper.find('img[alt=""]').exists()).toBe(true)
    })

    it('calls logout and navigates to /login on sign out', async () => {
      const wrapper = mountSidebar()
      await button(wrapper, 'Sign out').trigger('click')
      expect(mockPush).toHaveBeenCalledWith('/login')
      expect(wrapper.emitted('close')).toBeTruthy()
    })
  })

  describe('drawer', () => {
    it('emits close when a nav link is clicked', async () => {
      const wrapper = mountSidebar()
      await link(wrapper, 'Users').trigger('click')
      expect(wrapper.emitted('close')).toBeTruthy()
    })

    it('emits close from its close button', async () => {
      const wrapper = mountSidebar({ open: true })
      await wrapper.find('button[aria-label="Close navigation"]').trigger('click')
      expect(wrapper.emitted('close')).toBeTruthy()
    })

    it('is off screen and hidden on phones while closed', () => {
      const classes = mountSidebar({ open: false }).find('aside').classes()
      expect(classes).toEqual(expect.arrayContaining(['max-md:invisible', 'max-md:-translate-x-full']))
    })

    it('slides in when open', () => {
      const classes = mountSidebar({ open: true }).find('aside').classes()
      expect(classes).not.toContain('max-md:invisible')
      expect(classes).not.toContain('max-md:-translate-x-full')
    })

    it('moves focus to its close button when it opens', async () => {
      const wrapper = mountSidebar({ attach: true })
      await wrapper.setProps({ open: true })
      await flushPromises()
      expect(document.activeElement.getAttribute('aria-label')).toBe('Close navigation')
      wrapper.unmount()
    })
  })

  describe('build commits', () => {
    const commits = (wrapper) => wrapper.find('[data-testid="build-commits"]')

    it('shows the frontend and backend commit in the mono font', async () => {
      vi.stubEnv('VITE_COMMIT', 'fe12345')
      getBackendCommit.mockResolvedValue('be67890')
      const wrapper = mountSidebar()
      await flushPromises()
      expect(commits(wrapper).text()).toBe('Frontend fe12345 · Backend be67890')
      expect(commits(wrapper).classes()).toContain('font-mono')
    })

    it('flags frontend and backend on different commits with colour, title and a visible hint', async () => {
      vi.stubEnv('VITE_COMMIT', 'fe12345')
      getBackendCommit.mockResolvedValue('be67890')
      const wrapper = mountSidebar()
      await flushPromises()
      expect(commits(wrapper).classes()).toContain('text-warning')
      expect(commits(wrapper).attributes('title')).toMatch(/different commits/)
      const hint = wrapper.find('[data-testid="commits-differ"]')
      expect(hint.text()).toBe('Commits differ')
      expect(hint.find('svg').exists()).toBe(true)
    })

    it('does not flag matching commits', async () => {
      vi.stubEnv('VITE_COMMIT', 'abc1234')
      getBackendCommit.mockResolvedValue('abc1234')
      const wrapper = mountSidebar()
      await flushPromises()
      expect(commits(wrapper).classes()).not.toContain('text-warning')
      expect(commits(wrapper).attributes('title')).toBeUndefined()
      expect(wrapper.find('[data-testid="commits-differ"]').exists()).toBe(false)
    })

    it('falls back to dev without a build commit and to unknown when health fails', async () => {
      vi.stubEnv('VITE_COMMIT', '')
      getBackendCommit.mockRejectedValue(new Error('down'))
      const wrapper = mountSidebar()
      await flushPromises()
      expect(commits(wrapper).text()).toBe('Frontend dev · Backend unknown')
      expect(commits(wrapper).classes()).not.toContain('text-warning')
      expect(commits(wrapper).attributes('title')).toBeUndefined()
    })

    it('shows an ellipsis while the backend commit loads', () => {
      getBackendCommit.mockReturnValue(new Promise(() => {}))
      expect(commits(mountSidebar()).text()).toContain('Backend …')
    })

    it('links the commit to /styleguide for a platform admin', async () => {
      const wrapper = mountSidebar({ isPlatformAdmin: true })
      await flushPromises()
      expect(commits(wrapper).element.tagName).toBe('A')
      expect(commits(wrapper).attributes('href')).toBe('/styleguide')
    })

    it('shows no styleguide link to a tenant admin', async () => {
      const wrapper = mountSidebar({ isPlatformAdmin: false })
      await flushPromises()
      expect(commits(wrapper).element.tagName).toBe('P')
      expect(wrapper.find('a[href="/styleguide"]').exists()).toBe(false)
    })
  })
})
