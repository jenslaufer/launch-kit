import { describe, it, expect, vi, beforeEach } from 'vitest'

vi.mock('vue-router', () => ({
  createRouter: vi.fn(() => ({
    beforeEach: vi.fn(),
    push: vi.fn(() => Promise.resolve()),
    install: vi.fn(),
  })),
  createWebHistory: vi.fn(),
  useRoute: () => ({}),
  useRouter: () => ({ push: vi.fn() }),
  RouterLink: { template: '<a><slot /></a>' },
}))

vi.mock('../../router/index.js', () => ({
  default: { push: vi.fn(() => Promise.resolve()) },
}))

const mockAuthStore = { token: '', logout: vi.fn() }
const mockTenantStore = { currentSlug: '' }

vi.mock('../../stores/auth.js', () => ({
  useAuthStore: () => mockAuthStore,
}))
vi.mock('../../stores/tenant.js', () => ({
  useTenantStore: () => mockTenantStore,
}))

describe('tenant clients', () => {
  let authClient, marketingClient, platformClient, router

  beforeEach(async () => {
    vi.clearAllMocks()
    mockAuthStore.token = ''
    mockAuthStore.logout = vi.fn()
    mockTenantStore.currentSlug = ''
    const mod = await import('../client.js')
    authClient = mod.authClient
    marketingClient = mod.marketingClient
    platformClient = mod.platformClient
    router = (await import('../../router/index.js')).default
  })

  describe('authClient request interceptor', () => {
    it('sets baseURL with tenant slug and auth domain', async () => {
      mockTenantStore.currentSlug = 'acme'
      mockAuthStore.token = 'my-token'
      const config = { headers: {} }
      const handler = authClient.interceptors.request.handlers[0]
      const result = await handler.fulfilled(config)
      expect(result.baseURL).toBe('/t/acme/auth')
      expect(result.headers.Authorization).toBe('Bearer my-token')
    })

    it('defaults to slug "default" when currentSlug is empty', async () => {
      mockTenantStore.currentSlug = ''
      const config = { headers: {} }
      const handler = authClient.interceptors.request.handlers[0]
      const result = await handler.fulfilled(config)
      expect(result.baseURL).toBe('/t/default/auth')
    })

    it('does not add Authorization header when token is empty', async () => {
      mockAuthStore.token = ''
      const config = { headers: {} }
      const handler = authClient.interceptors.request.handlers[0]
      const result = await handler.fulfilled(config)
      expect(result.headers.Authorization).toBeUndefined()
    })
  })

  describe('marketingClient request interceptor', () => {
    it('sets baseURL with tenant slug and marketing domain', async () => {
      mockTenantStore.currentSlug = 'acme'
      const config = { headers: {} }
      const handler = marketingClient.interceptors.request.handlers[0]
      const result = await handler.fulfilled(config)
      expect(result.baseURL).toBe('/t/acme/marketing')
    })
  })

  describe('platformClient request interceptor', () => {
    it('has static baseURL /platform', () => {
      expect(platformClient.defaults.baseURL).toBe('/platform')
    })

    it('adds Authorization header when token exists', async () => {
      mockAuthStore.token = 'plat-token'
      const config = { headers: {} }
      const handler = platformClient.interceptors.request.handlers[0]
      const result = await handler.fulfilled(config)
      expect(result.headers.Authorization).toBe('Bearer plat-token')
    })
  })

  describe('401 interceptor', () => {
    it('triggers logout and redirect on 401', async () => {
      const handler = authClient.interceptors.response.handlers[0]
      const error = {
        config: { url: '/admin/users' },
        response: { status: 401, data: {} },
      }
      await expect(handler.rejected(error)).rejects.toBe(error)
      expect(mockAuthStore.logout).toHaveBeenCalled()
      expect(router.push).toHaveBeenCalledWith('/login')
    })

    it('preserves session on 401 for password endpoint with invalid_grant', async () => {
      const handler = authClient.interceptors.response.handlers[0]
      const error = {
        config: { url: '/password' },
        response: { status: 401, data: { error: 'invalid_grant' } },
      }
      await expect(handler.rejected(error)).rejects.toBe(error)
      expect(mockAuthStore.logout).not.toHaveBeenCalled()
    })

    it('rejects non-401 errors without logout', async () => {
      const handler = authClient.interceptors.response.handlers[0]
      const error = {
        config: { url: '/admin/users' },
        response: { status: 500, data: {} },
      }
      await expect(handler.rejected(error)).rejects.toBe(error)
      expect(mockAuthStore.logout).not.toHaveBeenCalled()
    })
  })
})
