import { describe, it, expect, vi, beforeEach } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { useAuthStore } from '../auth.js'
import { useTenantStore } from '../tenant.js'

vi.mock('../../api/auth.js', () => ({
  loginApi: vi.fn(),
}))

vi.mock('../../api/tenants.js', () => ({
  getTenants: vi.fn(),
}))

// Prevent the api/client.js module from trying to import router at module load
vi.mock('../../api/client.js', () => ({
  default: {},
}))

vi.mock('../../router/index.js', () => ({
  default: { push: vi.fn() },
}))

import { loginApi } from '../../api/auth.js'
import { getTenants } from '../../api/tenants.js'

const TENANTS = [
  { id: 't1', slug: 'acme', name: 'Acme' },
  { id: 't2', slug: 'globex', name: 'Globex' },
]

function makeJwt(payload) {
  const encoded = btoa(JSON.stringify(payload))
  return `header.${encoded}.signature`
}

describe('auth store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    vi.clearAllMocks()
  })

  it('login stores token and decodes admin email from JWT', async () => {
    const token = makeJwt({ role: 'admin', sub: 'admin@example.com' })
    loginApi.mockResolvedValue({ access_token: token })

    const auth = useAuthStore()
    await auth.login('admin@example.com', 'secret')

    expect(auth.token).toBe(token)
    expect(auth.adminEmail).toBe('admin@example.com')
    expect(localStorage.getItem('access_token')).toBe(token)
    expect(localStorage.getItem('admin_email')).toBe('admin@example.com')
  })

  it('login hands the two-factor code to the API and stores neither code nor password', async () => {
    loginApi.mockResolvedValue({ access_token: makeJwt({ role: 'admin' }) })

    await useAuthStore().login('admin@example.com', 'secret-pw', 'acme', '123456')

    expect(loginApi).toHaveBeenCalledWith('admin@example.com', 'secret-pw', 'acme', '123456')
    const stored = JSON.stringify({ ...localStorage })
    expect(stored).not.toContain('secret-pw')
    expect(stored).not.toContain('123456')
  })

  it('login rejects non-admin users', async () => {
    const token = makeJwt({ role: 'user', sub: 'user@example.com' })
    loginApi.mockResolvedValue({ access_token: token })

    const auth = useAuthStore()
    await expect(auth.login('user@example.com', 'secret')).rejects.toMatchObject({
      code: 'not_admin',
    })
    expect(auth.token).toBe('')
  })

  it('logout clears token and email', async () => {
    const token = makeJwt({ role: 'admin' })
    loginApi.mockResolvedValue({ access_token: token })

    const auth = useAuthStore()
    await auth.login('admin@example.com', 'secret')
    auth.logout()

    expect(auth.token).toBe('')
    expect(auth.adminEmail).toBe('')
    expect(localStorage.getItem('access_token')).toBeNull()
    expect(localStorage.getItem('admin_email')).toBeNull()
  })

  it('token persists to localStorage', async () => {
    const token = makeJwt({ role: 'admin' })
    loginApi.mockResolvedValue({ access_token: token })

    const auth = useAuthStore()
    await auth.login('admin@example.com', 'secret')

    expect(localStorage.getItem('access_token')).toBe(token)
  })

  it('isAuthenticated reflects token presence', async () => {
    const token = makeJwt({ role: 'admin' })
    loginApi.mockResolvedValue({ access_token: token })

    const auth = useAuthStore()
    expect(auth.token).toBe('')

    await auth.login('admin@example.com', 'secret')
    expect(auth.token).toBeTruthy()

    auth.logout()
    expect(auth.token).toBe('')
  })

  it('hydrates token from localStorage on store init', () => {
    localStorage.setItem('access_token', 'stored-token')
    localStorage.setItem('admin_email', 'admin@example.com')

    const auth = useAuthStore()
    expect(auth.token).toBe('stored-token')
    expect(auth.adminEmail).toBe('admin@example.com')
  })

  // A platform admin is whoever can list tenants; everyone else is a tenant
  // admin locked to their own tenant. The store infers this from the tenant
  // list because the backend answers /platform/admin/tenants with 403 for a
  // tenant admin, which loadTenants swallows into an empty list.
  describe('tenant bootstrap on login', () => {
    it('marks a platform admin and selects the first tenant', async () => {
      getTenants.mockResolvedValue(TENANTS)
      loginApi.mockResolvedValue({ access_token: makeJwt({ role: 'admin', tid: 'platform-tid' }) })

      const auth = useAuthStore()
      await auth.login('admin@example.com', 'secret')

      const tenant = useTenantStore()
      expect(tenant.isPlatformAdmin).toBe(true)
      expect(tenant.tenants).toEqual(TENANTS)
      expect(tenant.selectedSlug).toBe('acme')
      expect(tenant.platformTenantId).toBe('platform-tid')
      expect(localStorage.getItem('selected_tenant')).toBe('acme')
    })

    it('keeps an existing tenant selection for a platform admin', async () => {
      localStorage.setItem('selected_tenant', 'globex')
      getTenants.mockResolvedValue(TENANTS)
      loginApi.mockResolvedValue({ access_token: makeJwt({ role: 'admin', tid: 'platform-tid' }) })

      const auth = useAuthStore()
      await auth.login('admin@example.com', 'secret')

      const tenant = useTenantStore()
      expect(tenant.isPlatformAdmin).toBe(true)
      expect(tenant.selectedSlug).toBe('globex')
    })

    it('locks a tenant admin to their own tenant', async () => {
      // A tenant admin cannot list tenants — loadTenants swallows the 403.
      getTenants.mockRejectedValue({ response: { status: 403 } })
      loginApi.mockResolvedValue({ access_token: makeJwt({ role: 'admin', tid: 'tenant-a-id' }) })

      const auth = useAuthStore()
      await auth.login('admin@acme.test', 'secret', 'acme')

      const tenant = useTenantStore()
      expect(tenant.isPlatformAdmin).toBe(false)
      expect(tenant.tenants).toEqual([])
      expect(tenant.selectedSlug).toBe('acme')
      expect(tenant.platformTenantId).toBe('tenant-a-id')
    })

    it('overrides a stale selection with the tenant admin\'s own tenant', async () => {
      // A previous platform-admin session left another tenant selected.
      localStorage.setItem('selected_tenant', 'globex')
      getTenants.mockResolvedValue([])
      loginApi.mockResolvedValue({ access_token: makeJwt({ role: 'admin', tid: 'tenant-a-id' }) })

      const auth = useAuthStore()
      await auth.login('admin@acme.test', 'secret', 'acme')

      const tenant = useTenantStore()
      expect(tenant.isPlatformAdmin).toBe(false)
      expect(tenant.selectedSlug).toBe('acme')
    })

    it('selects nothing when a non-platform admin logs in without a tenant slug', async () => {
      getTenants.mockResolvedValue([])
      loginApi.mockResolvedValue({ access_token: makeJwt({ role: 'admin', tid: 'tenant-a-id' }) })

      const auth = useAuthStore()
      await auth.login('admin@example.com', 'secret')

      const tenant = useTenantStore()
      expect(tenant.isPlatformAdmin).toBe(false)
      expect(tenant.selectedSlug).toBe('')
    })

    it('leaves platformTenantId empty when the token carries no tid', async () => {
      getTenants.mockResolvedValue(TENANTS)
      loginApi.mockResolvedValue({ access_token: makeJwt({ role: 'admin' }) })

      const auth = useAuthStore()
      await auth.login('admin@example.com', 'secret')

      expect(useTenantStore().platformTenantId).toBe('')
    })

    it('does not bootstrap tenants when the login itself fails', async () => {
      loginApi.mockRejectedValue(new Error('bad credentials'))

      const auth = useAuthStore()
      await expect(auth.login('admin@example.com', 'wrong')).rejects.toThrow('bad credentials')

      expect(getTenants).not.toHaveBeenCalled()
      expect(useTenantStore().isPlatformAdmin).toBe(false)
    })

    it('does not bootstrap tenants when the user is not an admin', async () => {
      loginApi.mockResolvedValue({ access_token: makeJwt({ role: 'user', tid: 't1' }) })

      const auth = useAuthStore()
      await expect(auth.login('user@example.com', 'secret')).rejects.toMatchObject({ code: 'not_admin' })

      expect(getTenants).not.toHaveBeenCalled()
      expect(useTenantStore().selectedSlug).toBe('')
    })

    it('logout clears the tenant state too', async () => {
      getTenants.mockResolvedValue(TENANTS)
      loginApi.mockResolvedValue({ access_token: makeJwt({ role: 'admin', tid: 'platform-tid' }) })

      const auth = useAuthStore()
      await auth.login('admin@example.com', 'secret')
      const tenant = useTenantStore()
      expect(tenant.isPlatformAdmin).toBe(true)

      auth.logout()

      expect(tenant.tenants).toEqual([])
      expect(tenant.selectedSlug).toBe('')
      expect(tenant.isPlatformAdmin).toBe(false)
      expect(localStorage.getItem('selected_tenant')).toBeNull()
    })
  })

  describe('restore()', () => {
    it('succeeds with valid non-expired token', async () => {
      const futureExp = Math.floor(Date.now() / 1000) + 3600
      const tok = makeJwt({ role: 'admin', exp: futureExp, tid: 't1' })
      localStorage.setItem('access_token', tok)

      const auth = useAuthStore()
      await auth.restore()

      expect(auth.token).toBe(tok)
    })

    it('restores the platform-admin flag from the tenant list', async () => {
      getTenants.mockResolvedValue(TENANTS)
      const futureExp = Math.floor(Date.now() / 1000) + 3600
      localStorage.setItem('access_token', makeJwt({ role: 'admin', exp: futureExp, tid: 'platform-tid' }))

      const auth = useAuthStore()
      await auth.restore()

      const tenant = useTenantStore()
      expect(tenant.isPlatformAdmin).toBe(true)
      expect(tenant.tenants).toEqual(TENANTS)
      expect(tenant.platformTenantId).toBe('platform-tid')
    })

    it('restores a tenant admin without the platform-admin flag', async () => {
      getTenants.mockRejectedValue({ response: { status: 403 } })
      const futureExp = Math.floor(Date.now() / 1000) + 3600
      localStorage.setItem('access_token', makeJwt({ role: 'admin', exp: futureExp, tid: 'tenant-a-id' }))
      localStorage.setItem('selected_tenant', 'acme')

      const auth = useAuthStore()
      await auth.restore()

      const tenant = useTenantStore()
      expect(tenant.isPlatformAdmin).toBe(false)
      // The tenant admin keeps the tenant they were locked to at login.
      expect(tenant.selectedSlug).toBe('acme')
    })

    it('does nothing without a token', async () => {
      const auth = useAuthStore()
      await auth.restore()

      expect(getTenants).not.toHaveBeenCalled()
      expect(useTenantStore().isPlatformAdmin).toBe(false)
    })

    it('does nothing when the token is not decodable', async () => {
      localStorage.setItem('access_token', 'not-a-jwt')

      const auth = useAuthStore()
      await auth.restore()

      expect(getTenants).not.toHaveBeenCalled()
      // A malformed token is left alone rather than triggering a logout.
      expect(auth.token).toBe('not-a-jwt')
    })

    it('does not load tenants for an expired token', async () => {
      const pastExp = Math.floor(Date.now() / 1000) - 60
      localStorage.setItem('access_token', makeJwt({ role: 'admin', exp: pastExp, tid: 't1' }))

      const auth = useAuthStore()
      await auth.restore()

      expect(getTenants).not.toHaveBeenCalled()
      expect(useTenantStore().isPlatformAdmin).toBe(false)
    })

    it('calls logout when token is expired', async () => {
      const pastExp = Math.floor(Date.now() / 1000) - 60
      const tok = makeJwt({ role: 'admin', exp: pastExp, tid: 't1' })
      localStorage.setItem('access_token', tok)

      const auth = useAuthStore()
      await auth.restore()

      expect(auth.token).toBe('')
      expect(localStorage.getItem('access_token')).toBeNull()
    })

    it('calls logout when token expires within buffer', async () => {
      const nearExp = Math.floor(Date.now() / 1000) + 10 // within 30s buffer
      const tok = makeJwt({ role: 'admin', exp: nearExp, tid: 't1' })
      localStorage.setItem('access_token', tok)

      const auth = useAuthStore()
      await auth.restore()

      expect(auth.token).toBe('')
      expect(localStorage.getItem('access_token')).toBeNull()
    })
  })
})
