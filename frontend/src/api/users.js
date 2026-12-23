import { authClient } from './client.js'

// Ids can come from imported data; encode them so they stay one path segment.
const path = (id) => `/admin/users/${encodeURIComponent(id)}`

export const getUsers = () => authClient.get('/admin/users').then((r) => r.data)
export const getUser = (id) => authClient.get(path(id)).then((r) => r.data)
export const updateUser = (id, body) => authClient.put(path(id), body).then((r) => r.data)
export const deleteUser = (id) => authClient.delete(path(id))
