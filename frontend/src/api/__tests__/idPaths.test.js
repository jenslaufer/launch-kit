import { describe, it, expect, vi, beforeEach } from 'vitest'

vi.mock('../client.js', () => {
  const mk = () => ({ get: vi.fn(), put: vi.fn(), post: vi.fn(), delete: vi.fn() })
  return { authClient: mk(), marketingClient: mk() }
})

import { authClient, marketingClient } from '../client.js'
import { updateClient, deleteClient, rotateClientSecret } from '../clients.js'
import { getUser, updateUser, deleteUser } from '../users.js'
import { updateContact, deleteContact } from '../contacts.js'
import {
  getSegment,
  updateSegment,
  deleteSegment,
  addContactToSegment,
  removeContactFromSegment,
} from '../segments.js'

// Ids can come from data another principal wrote (an imported client_id, for
// example). The browser resolves `../` segments, so an unencoded id could send
// the admin's request to any path on the origin. Each id must stay one segment.
describe('admin api id paths', () => {
  const evil = '../../../../../platform/admin/tenants/victim'
  const safe = encodeURIComponent(evil)

  beforeEach(() => {
    vi.clearAllMocks()
    for (const c of [authClient, marketingClient])
      for (const m of ['get', 'put', 'post', 'delete']) c[m].mockResolvedValue({ data: {} })
  })

  it('keeps a plain id unchanged', async () => {
    await deleteClient('3f2b8c1e-0000-4000-8000-000000000001')
    expect(authClient.delete).toHaveBeenCalledWith('/admin/clients/3f2b8c1e-0000-4000-8000-000000000001')
  })

  it('encodes client ids', async () => {
    await updateClient(evil, { name: 'x' })
    await deleteClient(evil)
    await rotateClientSecret(evil)
    expect(authClient.put).toHaveBeenCalledWith(`/admin/clients/${safe}`, { name: 'x' })
    expect(authClient.delete).toHaveBeenCalledWith(`/admin/clients/${safe}`)
    expect(authClient.post).toHaveBeenCalledWith(`/admin/clients/${safe}/secret`)
  })

  it('encodes a client id that ends in # or ?', async () => {
    await rotateClientSecret('x#')
    await rotateClientSecret('x?a=1')
    expect(authClient.post).toHaveBeenCalledWith('/admin/clients/x%23/secret')
    expect(authClient.post).toHaveBeenCalledWith('/admin/clients/x%3Fa%3D1/secret')
  })

  it('refuses dot-segment ids before any request', () => {
    for (const id of ['.', '..']) {
      expect(() => deleteClient(id)).toThrow()
      expect(() => rotateClientSecret(id)).toThrow()
      expect(() => deleteUser(id)).toThrow()
      expect(() => deleteContact(id)).toThrow()
      expect(() => removeContactFromSegment('s1', id)).toThrow()
    }
    expect(authClient.delete).not.toHaveBeenCalled()
    expect(authClient.post).not.toHaveBeenCalled()
    expect(marketingClient.delete).not.toHaveBeenCalled()
  })

  it('encodes user ids', async () => {
    await getUser(evil)
    await updateUser(evil, { role: 'user' })
    await deleteUser(evil)
    expect(authClient.get).toHaveBeenCalledWith(`/admin/users/${safe}`)
    expect(authClient.put).toHaveBeenCalledWith(`/admin/users/${safe}`, { role: 'user' })
    expect(authClient.delete).toHaveBeenCalledWith(`/admin/users/${safe}`)
  })

  it('encodes contact ids', async () => {
    await updateContact(evil, { name: 'x' })
    await deleteContact(evil)
    expect(marketingClient.put).toHaveBeenCalledWith(`/admin/contacts/${safe}`, { name: 'x' })
    expect(marketingClient.delete).toHaveBeenCalledWith(`/admin/contacts/${safe}`)
  })

  it('encodes segment and member ids', async () => {
    await getSegment(evil)
    await updateSegment(evil, { name: 'x' })
    await deleteSegment(evil)
    await addContactToSegment(evil, 'c1')
    await removeContactFromSegment(evil, evil)
    expect(marketingClient.get).toHaveBeenCalledWith(`/admin/segments/${safe}`)
    expect(marketingClient.put).toHaveBeenCalledWith(`/admin/segments/${safe}`, { name: 'x' })
    expect(marketingClient.delete).toHaveBeenCalledWith(`/admin/segments/${safe}`)
    expect(marketingClient.post).toHaveBeenCalledWith(`/admin/segments/${safe}/contacts`, { contact_id: 'c1' })
    expect(marketingClient.delete).toHaveBeenCalledWith(`/admin/segments/${safe}/contacts/${safe}`)
  })
})
