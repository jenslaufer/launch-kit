import { marketingClient } from './client.js'

// Ids come from the route; encode them so they stay one path segment.
const path = (id) => `/admin/mails/${encodeURIComponent(id)}`

export const listMails = () => marketingClient.get('/admin/mails').then((r) => r.data)
export const getMail = (id) => marketingClient.get(path(id)).then((r) => r.data)
export const createMail = (body) => marketingClient.post('/admin/mails', body).then((r) => r.data)
export const updateMail = (id, body) => marketingClient.put(path(id), body).then((r) => r.data)
export const deleteMail = (id) => marketingClient.delete(path(id))
