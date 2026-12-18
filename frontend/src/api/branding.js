import { authClient } from './client.js'

// Tenant branding of the hosted auth pages (see backend/openapi.yaml, tag "branding").
export const getBranding = () => authClient.get('/admin/branding').then((r) => r.data)
export const updateBranding = (settings) => authClient.put('/admin/branding', settings).then((r) => r.data)
export const uploadLogo = (file) =>
  authClient.put('/admin/branding/logo', file, { headers: { 'Content-Type': file.type } }).then((r) => r.data)
export const deleteLogo = () => authClient.delete('/admin/branding/logo')
export const parseTheme = (text) => authClient.post('/admin/branding/parse-theme', { text }).then((r) => r.data)
export const previewBranding = (settings) =>
  authClient.post('/admin/branding/preview', settings, { responseType: 'text' }).then((r) => r.data)
