import { describe, it, expect, vi, beforeEach } from 'vitest'

vi.mock('../client.js', () => ({
  marketingClient: { get: vi.fn(), put: vi.fn(), post: vi.fn(), delete: vi.fn() },
}))

import { marketingClient } from '../client.js'
import {
  getFlow,
  updateFlow,
  deleteFlow,
  activateFlow,
  pauseFlow,
} from '../flows.js'

// The id comes from the route (`/flows/:id`). Vue Router decodes it, so a
// crafted link can carry `../` segments; they must stay one path segment.
describe('flows api', () => {
  const evil = '../../../other-tenant/marketing/admin/flows/x'
  const safe = encodeURIComponent(evil)

  beforeEach(() => {
    vi.clearAllMocks()
    for (const m of ['get', 'put', 'post', 'delete']) marketingClient[m].mockResolvedValue({ data: {} })
  })

  it('keeps a plain id unchanged', async () => {
    await getFlow('3f2b8c1e-0000-4000-8000-000000000001')
    expect(marketingClient.get).toHaveBeenCalledWith('/admin/flows/3f2b8c1e-0000-4000-8000-000000000001')
  })

  it('encodes the id in every path that takes one', async () => {
    await getFlow(evil)
    await updateFlow(evil, { yaml_definition: 'x', description: '' })
    await deleteFlow(evil)
    await activateFlow(evil)
    await pauseFlow(evil)
    expect(marketingClient.get).toHaveBeenCalledWith(`/admin/flows/${safe}`)
    expect(marketingClient.put).toHaveBeenCalledWith(`/admin/flows/${safe}`, { yaml_definition: 'x', description: '' })
    expect(marketingClient.delete).toHaveBeenCalledWith(`/admin/flows/${safe}`)
    expect(marketingClient.post).toHaveBeenNthCalledWith(1, `/admin/flows/${safe}/activate`)
    expect(marketingClient.post).toHaveBeenNthCalledWith(2, `/admin/flows/${safe}/pause`)
    expect(safe).not.toContain('/')
  })

  it('offers no enrollments call: no page lists enrollments', async () => {
    expect(Object.keys(await import('../flows.js'))).not.toContain('getFlowEnrollments')
  })
})
