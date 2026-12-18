import { describe, it, expect, vi, beforeEach } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

// Mock AppLayout to avoid importing the full component tree
vi.mock('../../components/AppLayout.vue', () => ({
  default: { template: '<div><slot /></div>' },
}))

// Mock all lazy-loaded views
vi.mock('../../views/LoginView.vue', () => ({ default: { template: '<div>Login</div>' } }))
vi.mock('../../views/DashboardView.vue', () => ({ default: { template: '<div>Dashboard</div>' } }))
vi.mock('../../views/UsersView.vue', () => ({ default: { template: '<div>Users</div>' } }))
vi.mock('../../views/ClientsView.vue', () => ({ default: { template: '<div>Clients</div>' } }))
vi.mock('../../views/ContactsView.vue', () => ({ default: { template: '<div>Contacts</div>' } }))
vi.mock('../../views/SegmentsView.vue', () => ({ default: { template: '<div>Segments</div>' } }))
vi.mock('../../views/MailsView.vue', () => ({ default: { template: '<div>Mails</div>' } }))
vi.mock('../../views/CampaignsView.vue', () => ({ default: { template: '<div>Campaigns</div>' } }))
vi.mock('../../views/FlowsView.vue', () => ({ default: { template: '<div>Flows</div>' } }))
vi.mock('../../views/TenantsView.vue', () => ({ default: { template: '<div>Tenants</div>' } }))
vi.mock('../../views/TenantDetailView.vue', () => ({ default: { template: '<div>TenantDetail</div>' } }))
vi.mock('../../views/SettingsView.vue', () => ({ default: { template: '<div>Settings</div>' } }))
vi.mock('../../views/StyleguideView.vue', () => ({ default: { template: '<div>Styleguide</div>' } }))

const TOKEN = 'x.' + btoa(JSON.stringify({ role: 'admin', exp: 9999999999, tid: 't1' })) + '.x'

describe('router', () => {
  let router, useAuthStore, useTenantStore

  beforeEach(async () => {
    vi.resetModules()
    setActivePinia(createPinia())
    const routerMod = await import('../index.js')
    router = routerMod.default
    const authMod = await import('../../stores/auth.js')
    useAuthStore = authMod.useAuthStore
    useTenantStore = (await import('../../stores/tenant.js')).useTenantStore
  })

  /** Logged-in admin whose restore() resolves later and then sets the platform flag. */
  function signIn({ platform }) {
    const auth = useAuthStore()
    auth.token = TOKEN
    auth.restore = vi.fn(async () => {
      await new Promise((r) => setTimeout(r, 5))
      useTenantStore().isPlatformAdmin = platform
    })
    return auth
  }

  it('defines expected routes', () => {
    const paths = router.getRoutes().map((r) => r.path)
    expect(paths).toContain('/login')
    expect(paths).toContain('/dashboard')
    expect(paths).toContain('/users')
    expect(paths).toContain('/clients')
    expect(paths).toContain('/contacts')
    expect(paths).toContain('/segments')
    expect(paths).toContain('/mails')
    expect(paths).toContain('/campaigns')
    expect(paths).toContain('/flows')
    expect(paths).toContain('/tenants')
    expect(paths).toContain('/settings')
    expect(paths).toContain('/styleguide')
  })

  it('flags only /styleguide as platform-only', () => {
    const flagged = router.getRoutes().filter((r) => r.meta.platformOnly).map((r) => r.path)
    expect(flagged).toEqual(['/styleguide'])
  })

  it('sends a tenant admin from /styleguide to /dashboard', async () => {
    signIn({ platform: false })
    await router.push('/styleguide')
    expect(router.currentRoute.value.path).toBe('/dashboard')
  })

  it('keeps a platform admin on a deep link to /styleguide (guard waits for restore)', async () => {
    const auth = signIn({ platform: true })
    await router.push('/styleguide')
    expect(auth.restore).toHaveBeenCalledOnce()
    expect(router.currentRoute.value.path).toBe('/styleguide')
  })

  it('keeps a platform admin on /styleguide when navigating there later', async () => {
    signIn({ platform: true })
    await router.push('/dashboard')
    await router.push('/styleguide')
    expect(router.currentRoute.value.path).toBe('/styleguide')
  })

  it('makes a navigation that starts during restore wait for it too', async () => {
    signIn({ platform: true })
    const first = router.push('/dashboard')
    const second = router.push('/styleguide')
    await Promise.all([first, second])
    expect(router.currentRoute.value.path).toBe('/styleguide')
  })

  it('keeps a platform admin on /styleguide when the tenant list failed to load', async () => {
    const auth = useAuthStore()
    auth.token = TOKEN
    // restore() as it ends after a 500 from GET /tenants: no list, no flag.
    auth.restore = vi.fn(async () => {
      useTenantStore().isPlatformAdmin = false
      useTenantStore().loadError = true
    })
    await router.push('/styleguide')
    expect(router.currentRoute.value.path).toBe('/styleguide')
  })

  it('still sends a tenant admin away, whose 403 is no load error', async () => {
    const auth = useAuthStore()
    auth.token = TOKEN
    auth.restore = vi.fn(async () => {
      useTenantStore().isPlatformAdmin = false
      useTenantStore().loadError = false
    })
    await router.push('/styleguide')
    expect(router.currentRoute.value.path).toBe('/dashboard')
  })

  it('leaves routes without the flag open to a tenant admin', async () => {
    signIn({ platform: false })
    await router.push('/tenants')
    expect(router.currentRoute.value.path).toBe('/tenants')
  })

  it('sends a signed-out visitor of /styleguide to /login', async () => {
    useAuthStore().token = ''
    await router.push('/styleguide')
    expect(router.currentRoute.value.path).toBe('/login')
  })

  it('redirects unauthenticated users to /login', async () => {
    const auth = useAuthStore()
    auth.token = ''
    await router.push('/dashboard')
    await router.isReady()
    expect(router.currentRoute.value.path).toBe('/login')
  })

  it('redirects authenticated users from /login to /dashboard', async () => {
    const auth = useAuthStore()
    // Set a fake JWT token (base64 of {"role":"admin","exp":9999999999,"tid":"t1"})
    auth.token = 'x.' + btoa(JSON.stringify({ role: 'admin', exp: 9999999999, tid: 't1' })) + '.x'
    auth.restore = vi.fn()
    await router.push('/login')
    await router.isReady()
    expect(router.currentRoute.value.path).toBe('/dashboard')
  })
})
