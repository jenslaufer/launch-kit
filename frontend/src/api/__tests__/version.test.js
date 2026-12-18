import { describe, it, expect, vi } from 'vitest'
import axios from 'axios'
import { getBackendCommit } from '../version.js'

vi.mock('axios', () => ({
  default: { get: vi.fn() },
}))

describe('getBackendCommit', () => {
  it('reads the commit from /platform/health', async () => {
    axios.get.mockResolvedValue({ data: { status: 'ok', commit: 'abc1234' } })
    await expect(getBackendCommit()).resolves.toBe('abc1234')
    expect(axios.get).toHaveBeenCalledWith('/platform/health')
  })
})
