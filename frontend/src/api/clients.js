import { authClient } from './client.js'

export const getClients = () => authClient.get('/admin/clients').then((r) => r.data)
export const createClient = (body) => authClient.post('/clients', body).then((r) => r.data)
export const updateClient = (id, body) => authClient.put(`/admin/clients/${id}`, body).then((r) => r.data)
export const deleteClient = (id) => authClient.delete(`/admin/clients/${id}`)
export const rotateClientSecret = (id) => authClient.post(`/admin/clients/${id}/secret`).then((r) => r.data)
