import { describe, it, expect, vi, beforeEach } from 'vitest'

vi.mock('../client.js', () => ({
  authClient: { get: vi.fn(), put: vi.fn(), post: vi.fn(), delete: vi.fn() },
}))

import { authClient } from '../client.js'
import { uploadLogo, previewBranding, updateBranding } from '../branding.js'

describe('branding api', () => {
  beforeEach(() => vi.clearAllMocks())

  it('uploadLogo sends the file with its type', async () => {
    authClient.put.mockResolvedValue({ data: { logo_url: '/t/a/auth/logo?v=1', version: 1 } })
    const file = new File(['x'], 'logo.png', { type: 'image/png' })
    const res = await uploadLogo(file)
    expect(authClient.put).toHaveBeenCalledWith('/admin/branding/logo', file, { headers: { 'Content-Type': 'image/png' } })
    expect(res.version).toBe(1)
  })

  it('previewBranding requests text', async () => {
    authClient.post.mockResolvedValue({ data: '<html></html>' })
    const html = await previewBranding({ app_name: 'X' })
    expect(authClient.post).toHaveBeenCalledWith('/admin/branding/preview', { app_name: 'X' }, { responseType: 'text' })
    expect(html).toBe('<html></html>')
  })

  it('updateBranding returns the saved branding', async () => {
    authClient.put.mockResolvedValue({ data: { version: 2 } })
    expect(await updateBranding({ app_name: 'X' })).toEqual({ version: 2 })
  })
})
