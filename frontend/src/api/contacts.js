import { marketingClient } from './client.js'
import { pathSegment } from './pathSegment.js'

// Ids can come from imported data; pathSegment keeps each one a single path segment.
const path = (id) => `/admin/contacts/${pathSegment(id)}`

export const listContacts = () => marketingClient.get('/admin/contacts').then((r) => r.data)
export const createContact = (body) => marketingClient.post('/admin/contacts', body).then((r) => r.data)
export const updateContact = (id, body) => marketingClient.put(path(id), body).then((r) => r.data)
export const deleteContact = (id) => marketingClient.delete(path(id))
export const importContacts = (body) => marketingClient.post('/admin/contacts/import', body).then((r) => r.data)
