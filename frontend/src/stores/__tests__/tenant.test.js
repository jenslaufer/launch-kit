import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { useTenantStore } from '../tenant.js'

vi.mock('../../api/tenants.js', () => ({
  getTenants: vi.fn(),
}))

// Prevent the api/client.js module from trying to import router at module load
vi.mock('../../api/client.js', () => ({
  default: {},
  platformClient: {},
}))

vi.mock('../../router/index.js', () => ({
  default: { push: vi.fn() },
}))

import { getTenants } from '../../api/tenants.js'

const TENANTS = [
  { id: 't1', slug: 'acme', name: 'Acme' },
  { id: 't2', slug: 'globex', name: 'Globex' },
]

describe('tenant store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    vi.clearAllMocks()
  })

  it('starts empty when localStorage has no selection', () => {
    const tenant = useTenantStore()

    expect(tenant.tenants).toEqual([])
    expect(tenant.selectedSlug).toBe('')
    expect(tenant.currentSlug).toBe('')
    expect(tenant.platformTenantId).toBe('')
    expect(tenant.isPlatformAdmin).toBe(false)
  })

  it('hydrates the selected slug from localStorage on init', () => {
    localStorage.setItem('selected_tenant', 'acme')

    const tenant = useTenantStore()

    expect(tenant.selectedSlug).toBe('acme')
    expect(tenant.currentSlug).toBe('acme')
  })

  describe('loadTenants()', () => {
    it('stores the tenants returned by the API', async () => {
      getTenants.mockResolvedValue(TENANTS)

      const tenant = useTenantStore()
      await tenant.loadTenants()

      expect(tenant.tenants).toEqual(TENANTS)
    })

    it('falls back to an empty list when the API returns null', async () => {
      getTenants.mockResolvedValue(null)

      const tenant = useTenantStore()
      await tenant.loadTenants()

      expect(tenant.tenants).toEqual([])
    })

    // A tenant admin gets 403 here — swallowing the error is what keeps the
    // tenant list empty, which is how the auth store detects a non-platform admin.
    it('swallows API errors and empties the list', async () => {
      getTenants.mockRejectedValue({ response: { status: 403 } })

      const tenant = useTenantStore()
      tenant.tenants = TENANTS
      await expect(tenant.loadTenants()).resolves.toBeUndefined()

      expect(tenant.tenants).toEqual([])
    })
  })

  // A failed tenant list silently hid the capability toggle (#369): flag and
  // log every failure except the 403 that marks a tenant admin.
  describe('loadTenants() error flag (#369)', () => {
    let errorSpy

    beforeEach(() => {
      errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {})
    })

    afterEach(() => {
      errorSpy.mockRestore()
    })

    it('starts without a load error', () => {
      expect(useTenantStore().loadError).toBe(false)
    })

    it('sets loadError and logs on a server error', async () => {
      const err = { response: { status: 500 }, config: { headers: { Authorization: 'Bearer secret-token' } } }
      getTenants.mockRejectedValue(err)

      const tenant = useTenantStore()
      await tenant.loadTenants()

      expect(tenant.loadError).toBe(true)
      expect(tenant.tenants).toEqual([])
      expect(errorSpy).toHaveBeenCalledWith(expect.any(String), 500)
    })

    it('never logs the request headers (bearer token)', async () => {
      getTenants.mockRejectedValue({ response: { status: 502 }, config: { headers: { Authorization: 'Bearer secret-token' } } })

      await useTenantStore().loadTenants()

      expect(JSON.stringify(errorSpy.mock.calls)).not.toContain('secret-token')
    })

    it('sets loadError and logs on a network error without response', async () => {
      getTenants.mockRejectedValue(new Error('Network Error'))

      const tenant = useTenantStore()
      await tenant.loadTenants()

      expect(tenant.loadError).toBe(true)
      expect(errorSpy).toHaveBeenCalled()
    })

    it('treats 403 as a tenant admin: no flag, no log', async () => {
      getTenants.mockRejectedValue({ response: { status: 403 } })

      const tenant = useTenantStore()
      await tenant.loadTenants()

      expect(tenant.loadError).toBe(false)
      expect(errorSpy).not.toHaveBeenCalled()
    })

    it('clears loadError after a successful retry', async () => {
      getTenants.mockRejectedValueOnce({ response: { status: 502 } })
      getTenants.mockResolvedValueOnce(TENANTS)

      const tenant = useTenantStore()
      await tenant.loadTenants()
      expect(tenant.loadError).toBe(true)
      await tenant.loadTenants()

      expect(tenant.loadError).toBe(false)
      expect(tenant.tenants).toEqual(TENANTS)
    })

    it('reset() clears loadError', async () => {
      getTenants.mockRejectedValue({ response: { status: 500 } })

      const tenant = useTenantStore()
      await tenant.loadTenants()
      tenant.reset()

      expect(tenant.loadError).toBe(false)
    })
  })

  describe('select()', () => {
    it('sets the slug and persists it', () => {
      const tenant = useTenantStore()
      tenant.select('acme')

      expect(tenant.selectedSlug).toBe('acme')
      expect(tenant.currentSlug).toBe('acme')
      expect(localStorage.getItem('selected_tenant')).toBe('acme')
    })

    it('overwrites a previous selection', () => {
      const tenant = useTenantStore()
      tenant.select('acme')
      tenant.select('globex')

      expect(tenant.currentSlug).toBe('globex')
      expect(localStorage.getItem('selected_tenant')).toBe('globex')
    })
  })

  describe('reset()', () => {
    it('clears tenants, selection and the platform-admin flag', async () => {
      getTenants.mockResolvedValue(TENANTS)

      const tenant = useTenantStore()
      await tenant.loadTenants()
      tenant.select('acme')
      tenant.isPlatformAdmin = true

      tenant.reset()

      expect(tenant.tenants).toEqual([])
      expect(tenant.selectedSlug).toBe('')
      expect(tenant.currentSlug).toBe('')
      expect(tenant.isPlatformAdmin).toBe(false)
      expect(localStorage.getItem('selected_tenant')).toBeNull()
    })
  })

  it('currentSlug tracks selectedSlug reactively', () => {
    const tenant = useTenantStore()
    expect(tenant.currentSlug).toBe('')

    tenant.select('acme')
    expect(tenant.currentSlug).toBe('acme')

    tenant.reset()
    expect(tenant.currentSlug).toBe('')
  })
})
