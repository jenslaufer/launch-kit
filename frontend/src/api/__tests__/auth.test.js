import { describe, it, expect, vi, beforeEach } from 'vitest'
import axios from 'axios'

vi.mock('axios', () => ({
  default: { post: vi.fn() },
}))

describe('loginApi', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.stubEnv('VITE_API_URL', '')
    vi.stubEnv('VITE_DEFAULT_TENANT', '')
  })

  it('calls /t/default/auth/login without tenant slug', async () => {
    axios.post.mockResolvedValue({ data: { access_token: 'tok' } })
    const { loginApi } = await import('../auth.js')

    const result = await loginApi('a@b.com', 'pass')
    expect(axios.post).toHaveBeenCalledWith('/t/default/auth/login', { email: 'a@b.com', password: 'pass' })
    expect(result).toEqual({ access_token: 'tok' })
  })

  it('calls /t/{slug}/auth/login with explicit tenant slug', async () => {
    axios.post.mockResolvedValue({ data: { access_token: 'tok2' } })
    const { loginApi } = await import('../auth.js')

    await loginApi('a@b.com', 'pass', 'acme')
    expect(axios.post).toHaveBeenCalledWith('/t/acme/auth/login', { email: 'a@b.com', password: 'pass' })
  })

  it('adds otp only when a code is given', async () => {
    axios.post.mockResolvedValue({ data: {} })
    const { loginApi } = await import('../auth.js')

    await loginApi('a@b.com', 'pass', 'acme', '123456')
    expect(axios.post).toHaveBeenCalledWith('/t/acme/auth/login', { email: 'a@b.com', password: 'pass', otp: '123456' })
  })

  it('propagates API errors', async () => {
    axios.post.mockRejectedValue(new Error('Network error'))
    const { loginApi } = await import('../auth.js')

    await expect(loginApi('a@b.com', 'pass')).rejects.toThrow('Network error')
  })
})
