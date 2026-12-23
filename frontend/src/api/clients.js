import { authClient } from './client.js'
import { pathSegment } from './pathSegment.js'

// Ids can come from imported data; pathSegment keeps each one a single path segment.
const path = (id, suffix = '') => `/admin/clients/${pathSegment(id)}${suffix}`

export const getClients = () => authClient.get('/admin/clients').then((r) => r.data)
export const createClient = (body) => authClient.post('/clients', body).then((r) => r.data)
export const updateClient = (id, body) => authClient.put(path(id), body).then((r) => r.data)
export const deleteClient = (id) => authClient.delete(path(id))
export const rotateClientSecret = (id) => authClient.post(path(id, '/secret')).then((r) => r.data)
