import { marketingClient } from './client.js'
import { pathSegment } from './pathSegment.js'

// Ids can come from imported data; pathSegment keeps each one a single path segment.
const path = (id, suffix = '') => `/admin/segments/${pathSegment(id)}${suffix}`

export const listSegments = () => marketingClient.get('/admin/segments').then((r) => r.data)
export const getSegment = (id) => marketingClient.get(path(id)).then((r) => r.data)
export const createSegment = (body) => marketingClient.post('/admin/segments', body).then((r) => r.data)
export const updateSegment = (id, body) => marketingClient.put(path(id), body).then((r) => r.data)
export const deleteSegment = (id) => marketingClient.delete(path(id))
export const addContactToSegment = (id, contact_id) =>
  marketingClient.post(path(id, '/contacts'), { contact_id }).then((r) => r.data)
export const removeContactFromSegment = (id, contact_id) =>
  marketingClient.delete(path(id, `/contacts/${pathSegment(contact_id)}`))
