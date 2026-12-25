import { describe, it, expect } from 'vitest'
import { pathSegment } from '../pathSegment.js'

// encodeURIComponent leaves "." alone, and the URL parser drops "." and ".."
// segments. So an id must never be one of those.
describe('pathSegment', () => {
  it('encodes an id into one segment', () => {
    expect(pathSegment('a/b?c#d')).toBe('a%2Fb%3Fc%23d')
    expect(pathSegment('com.example.ios')).toBe('com.example.ios')
  })

  it('refuses dot segments', () => {
    for (const id of ['.', '..']) {
      expect(() => pathSegment(id)).toThrow()
    }
    // Encoded dots get their "%" encoded too, so they are no dot segment.
    expect(pathSegment('%2e%2e')).toBe('%252e%252e')
  })

  it('refuses an empty id', () => {
    expect(() => pathSegment('')).toThrow()
  })
})
