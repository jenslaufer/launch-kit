import { marketingClient } from './client.js'

export const listSegments = () => marketingClient.get('/admin/segments').then((r) => r.data)
export const getSegment = (id) => marketingClient.get(`/admin/segments/${id}`).then((r) => r.data)
export const createSegment = (body) => marketingClient.post('/admin/segments', body).then((r) => r.data)
export const updateSegment = (id, body) => marketingClient.put(`/admin/segments/${id}`, body).then((r) => r.data)
export const deleteSegment = (id) => marketingClient.delete(`/admin/segments/${id}`)
export const addContactToSegment = (id, contact_id) =>
  marketingClient.post(`/admin/segments/${id}/contacts`, { contact_id }).then((r) => r.data)
export const removeContactFromSegment = (id, contact_id) =>
  marketingClient.delete(`/admin/segments/${id}/contacts/${contact_id}`)
