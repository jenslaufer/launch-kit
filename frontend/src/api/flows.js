import { marketingClient } from './client.js'

// Ids come from the route; encode them so they stay one path segment.
const path = (id, suffix = '') => `/admin/flows/${encodeURIComponent(id)}${suffix}`

export const listFlows = () => marketingClient.get('/admin/flows').then((r) => r.data)
export const getFlow = (id) => marketingClient.get(path(id)).then((r) => r.data)
export const createFlow = (body) => marketingClient.post('/admin/flows', body).then((r) => r.data)
export const updateFlow = (id, body) => marketingClient.put(path(id), body).then((r) => r.data)
export const deleteFlow = (id) => marketingClient.delete(path(id))
export const activateFlow = (id) => marketingClient.post(path(id, '/activate')).then((r) => r.data)
export const pauseFlow = (id) => marketingClient.post(path(id, '/pause')).then((r) => r.data)
