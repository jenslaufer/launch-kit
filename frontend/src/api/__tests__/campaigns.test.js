import { describe, it, expect, vi, beforeEach } from 'vitest'

vi.mock('../client.js', () => ({
  marketingClient: { get: vi.fn(), put: vi.fn(), post: vi.fn(), delete: vi.fn() },
}))

import { marketingClient } from '../client.js'
import { getCampaign, updateCampaign, deleteCampaign, sendCampaign } from '../campaigns.js'

// The id comes from the route (`/campaigns/:id`). Vue Router decodes it, so a
// crafted link can carry `../` segments; they must stay one path segment.
describe('campaigns api', () => {
  const evil = '../../../other-tenant/marketing/admin/campaigns/x'
  const safe = encodeURIComponent(evil)

  beforeEach(() => {
    vi.clearAllMocks()
    for (const m of ['get', 'put', 'post', 'delete']) marketingClient[m].mockResolvedValue({ data: {} })
  })

  it('keeps a plain id unchanged', async () => {
    await getCampaign('3f2b8c1e-0000-4000-8000-000000000001')
    expect(marketingClient.get).toHaveBeenCalledWith('/admin/campaigns/3f2b8c1e-0000-4000-8000-000000000001')
  })

  it('encodes the id in every path that takes one', async () => {
    await getCampaign(evil)
    await updateCampaign(evil, { segment_ids: [] })
    await deleteCampaign(evil)
    await sendCampaign(evil)
    expect(marketingClient.get).toHaveBeenCalledWith(`/admin/campaigns/${safe}`)
    expect(marketingClient.put).toHaveBeenCalledWith(`/admin/campaigns/${safe}`, { segment_ids: [] })
    expect(marketingClient.delete).toHaveBeenCalledWith(`/admin/campaigns/${safe}`)
    expect(marketingClient.post).toHaveBeenCalledWith(`/admin/campaigns/${safe}/send`)
    expect(safe).not.toContain('/')
  })

  it('offers no stats call: the campaign page reads its numbers from getCampaign', async () => {
    expect(Object.keys(await import('../campaigns.js'))).not.toContain('getCampaignStats')
  })
})
