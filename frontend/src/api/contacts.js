import { marketingClient } from './client.js'

export const listContacts = () => marketingClient.get('/admin/contacts').then((r) => r.data)
export const createContact = (body) => marketingClient.post('/admin/contacts', body).then((r) => r.data)
export const updateContact = (id, body) => marketingClient.put(`/admin/contacts/${id}`, body).then((r) => r.data)
export const deleteContact = (id) => marketingClient.delete(`/admin/contacts/${id}`)
export const importContacts = (body) => marketingClient.post('/admin/contacts/import', body).then((r) => r.data)
