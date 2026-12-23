import { marketingClient } from './client.js'

// Ids can come from imported data; encode them so they stay one path segment.
const path = (id) => `/admin/contacts/${encodeURIComponent(id)}`

export const listContacts = () => marketingClient.get('/admin/contacts').then((r) => r.data)
export const createContact = (body) => marketingClient.post('/admin/contacts', body).then((r) => r.data)
export const updateContact = (id, body) => marketingClient.put(path(id), body).then((r) => r.data)
export const deleteContact = (id) => marketingClient.delete(path(id))
export const importContacts = (body) => marketingClient.post('/admin/contacts/import', body).then((r) => r.data)
