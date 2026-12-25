import { marketingClient } from './client.js'
import { pathSegment } from './pathSegment.js'

// Ids come from the route; pathSegment keeps each one a single path segment.
const path = (id, suffix = '') => `/admin/campaigns/${pathSegment(id)}${suffix}`

export const listCampaigns = () => marketingClient.get('/admin/campaigns').then((r) => r.data)
export const getCampaign = (id) => marketingClient.get(path(id)).then((r) => r.data)
export const createCampaign = (body) => marketingClient.post('/admin/campaigns', body).then((r) => r.data)
export const updateCampaign = (id, body) => marketingClient.put(path(id), body).then((r) => r.data)
export const deleteCampaign = (id) => marketingClient.delete(path(id))
export const sendCampaign = (id) => marketingClient.post(path(id, '/send')).then((r) => r.data)
