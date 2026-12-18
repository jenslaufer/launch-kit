import { authClient } from './client.js'

export const getUsers = () => authClient.get('/admin/users').then((r) => r.data)
export const getUser = (id) => authClient.get(`/admin/users/${id}`).then((r) => r.data)
export const updateUser = (id, body) => authClient.put(`/admin/users/${id}`, body).then((r) => r.data)
export const deleteUser = (id) => authClient.delete(`/admin/users/${id}`)
