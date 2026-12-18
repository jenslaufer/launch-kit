import { describe, it, expect } from 'vitest'
import { formatDate, formatDateTime, formatLocalDate } from '../formatDate.js'

describe('formatDate', () => {
  it('formats ISO date string to short US format', () => {
    const result = formatDate('2024-03-15T10:30:00Z')
    expect(result).toMatch(/Mar\s+15,\s+2024/)
  })

  it('returns em dash for null input', () => {
    expect(formatDate(null)).toBe('—')
  })

  it('returns em dash for undefined input', () => {
    expect(formatDate(undefined)).toBe('—')
  })

  it('returns em dash for empty string', () => {
    expect(formatDate('')).toBe('—')
  })
})

describe('formatDateTime', () => {
  it('formats ISO date string with time', () => {
    const result = formatDateTime('2024-03-15T10:30:00Z')
    expect(result).toMatch(/Mar\s+15,\s+2024/)
    expect(result).toMatch(/\d{1,2}:\d{2}/)
  })

  it('returns em dash for null input', () => {
    expect(formatDateTime(null)).toBe('—')
  })
})

describe('formatLocalDate', () => {
  it('formats a date as day, month and year in the given language', () => {
    expect(formatLocalDate('2024-03-15T10:30:00Z', 'de')).toBe('15.03.2024')
    expect(formatLocalDate('2024-03-15T10:30:00Z', 'en')).toBe('03/15/2024')
  })

  it('returns em dash without a date', () => {
    expect(formatLocalDate(null, 'de')).toBe('—')
    expect(formatLocalDate('', 'en')).toBe('—')
  })
})
