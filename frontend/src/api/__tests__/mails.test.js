import { describe, it, expect, vi, beforeEach } from 'vitest'

vi.mock('../client.js', () => ({
  marketingClient: { get: vi.fn(), put: vi.fn(), post: vi.fn(), delete: vi.fn() },
}))

import { marketingClient } from '../client.js'
import { listMails, getMail, createMail, updateMail, deleteMail } from '../mails.js'

// The id comes from the route (`/mails/:id`). Vue Router decodes it, so a
// crafted link can carry `../` segments; they must stay one path segment.
describe('mails api', () => {
  const evil = '../../../other-tenant/marketing/admin/mails/x'
  const safe = encodeURIComponent(evil)

  beforeEach(() => {
    vi.clearAllMocks()
    for (const m of ['get', 'put', 'post', 'delete']) marketingClient[m].mockResolvedValue({ data: { id: 'm' } })
  })

  it('lists, reads and creates mails', async () => {
    expect(await listMails()).toEqual({ id: 'm' })
    expect(await getMail('3f2b8c1e-0000-4000-8000-000000000001')).toEqual({ id: 'm' })
    expect(await createMail({ slug: 'welcome' })).toEqual({ id: 'm' })
    expect(marketingClient.get).toHaveBeenNthCalledWith(1, '/admin/mails')
    expect(marketingClient.get).toHaveBeenNthCalledWith(2, '/admin/mails/3f2b8c1e-0000-4000-8000-000000000001')
    expect(marketingClient.post).toHaveBeenCalledWith('/admin/mails', { slug: 'welcome' })
  })

  it('encodes the id in every path that takes one', async () => {
    await getMail(evil)
    await updateMail(evil, { subject: 'Hi' })
    await deleteMail(evil)
    expect(marketingClient.get).toHaveBeenCalledWith(`/admin/mails/${safe}`)
    expect(marketingClient.put).toHaveBeenCalledWith(`/admin/mails/${safe}`, { subject: 'Hi' })
    expect(marketingClient.delete).toHaveBeenCalledWith(`/admin/mails/${safe}`)
    expect(safe).not.toContain('/')
  })
})
