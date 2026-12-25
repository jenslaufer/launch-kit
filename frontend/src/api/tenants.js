import { platformClient } from './client.js'
import { pathSegment } from './pathSegment.js'

// Ids come from the route; pathSegment keeps each one a single path segment.
const path = (id, suffix = '') => `/admin/tenants/${pathSegment(id)}${suffix}`

export const getTenants = () => platformClient.get('/admin/tenants').then((r) => r.data)
export const getTenant = (id) => platformClient.get(path(id)).then((r) => r.data)
export const updateTenant = (id, data) => platformClient.put(path(id), data).then((r) => r.data)
export const deleteTenant = (id) => platformClient.delete(path(id))
export const exportTenant = (id) => platformClient.get(path(id, '/export')).then((r) => r.data)
export const importTenant = (data) => platformClient.post('/admin/tenants/import', data).then((r) => r.data)
