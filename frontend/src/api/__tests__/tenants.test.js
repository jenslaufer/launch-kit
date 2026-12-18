import { describe, it, expect, vi, beforeEach } from 'vitest'

vi.mock('../client.js', () => ({
  platformClient: { get: vi.fn(), put: vi.fn(), post: vi.fn(), delete: vi.fn() },
}))

import { platformClient } from '../client.js'
import { getTenant, updateTenant, deleteTenant, exportTenant } from '../tenants.js'

// The id comes from the route (`/tenants/:id`). Vue Router decodes it, so a
// crafted link can carry `../` segments; they must stay one path segment.
describe('tenants api', () => {
  const evil = '../../other/admin/x'
  const safe = encodeURIComponent(evil)

  beforeEach(() => {
    vi.clearAllMocks()
    for (const m of ['get', 'put', 'post', 'delete']) platformClient[m].mockResolvedValue({ data: {} })
  })

  it('keeps a plain id unchanged', async () => {
    await getTenant('3f2b8c1e-0000-4000-8000-000000000001')
    expect(platformClient.get).toHaveBeenCalledWith('/admin/tenants/3f2b8c1e-0000-4000-8000-000000000001')
  })

  it('encodes the id in every path that takes one', async () => {
    await getTenant(evil)
    await updateTenant(evil, { name: 'x' })
    await deleteTenant(evil)
    await exportTenant(evil)
    expect(platformClient.get).toHaveBeenCalledWith(`/admin/tenants/${safe}`)
    expect(platformClient.put).toHaveBeenCalledWith(`/admin/tenants/${safe}`, { name: 'x' })
    expect(platformClient.delete).toHaveBeenCalledWith(`/admin/tenants/${safe}`)
    expect(platformClient.get).toHaveBeenCalledWith(`/admin/tenants/${safe}/export`)
  })
})
