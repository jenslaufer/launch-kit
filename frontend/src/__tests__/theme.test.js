import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { THEME_KEY, getThemeChoice, setThemeChoice, applyTheme } from '../theme.js'

const html = document.documentElement
const throwingStorage = {
  getItem: () => { throw new Error('SecurityError') },
  setItem: () => { throw new Error('SecurityError') },
}

beforeEach(() => {
  localStorage.clear()
  html.removeAttribute('data-theme')
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('getThemeChoice', () => {
  it('uses the storage key lk-theme', () => {
    expect(THEME_KEY).toBe('lk-theme')
  })

  it('returns system when nothing is stored', () => {
    expect(getThemeChoice()).toBe('system')
  })

  it.each(['light', 'dark', 'system'])('returns a stored %s', (choice) => {
    localStorage.setItem(THEME_KEY, choice)
    expect(getThemeChoice()).toBe(choice)
  })

  it('returns system for an invalid stored value', () => {
    localStorage.setItem(THEME_KEY, 'blue')
    expect(getThemeChoice()).toBe('system')
  })

  it('returns system when localStorage throws', () => {
    vi.stubGlobal('localStorage', throwingStorage)
    expect(getThemeChoice()).toBe('system')
  })
})

describe('setThemeChoice', () => {
  it('stores dark and sets data-theme="dark"', () => {
    setThemeChoice('dark')
    expect(localStorage.getItem(THEME_KEY)).toBe('dark')
    expect(html.getAttribute('data-theme')).toBe('dark')
  })

  it('sets data-theme="light" for light', () => {
    setThemeChoice('light')
    expect(html.getAttribute('data-theme')).toBe('light')
  })

  it('removes data-theme for system', () => {
    setThemeChoice('dark')
    setThemeChoice('system')
    expect(html.hasAttribute('data-theme')).toBe(false)
    expect(localStorage.getItem(THEME_KEY)).toBe('system')
  })

  it('treats an unknown choice as system', () => {
    setThemeChoice('dark')
    setThemeChoice('blue')
    expect(html.hasAttribute('data-theme')).toBe(false)
    expect(localStorage.getItem(THEME_KEY)).toBe('system')
  })

  it('still applies the choice when localStorage throws', () => {
    vi.stubGlobal('localStorage', throwingStorage)
    expect(() => setThemeChoice('dark')).not.toThrow()
    expect(html.getAttribute('data-theme')).toBe('dark')
  })
})

describe('applyTheme', () => {
  it('applies the stored choice', () => {
    localStorage.setItem(THEME_KEY, 'dark')
    applyTheme()
    expect(html.getAttribute('data-theme')).toBe('dark')
  })

  it('leaves data-theme unset when nothing is stored', () => {
    applyTheme()
    expect(html.hasAttribute('data-theme')).toBe(false)
  })

  it('removes a stale data-theme for an invalid stored value', () => {
    html.setAttribute('data-theme', 'dark')
    localStorage.setItem(THEME_KEY, 'blue')
    applyTheme()
    expect(html.hasAttribute('data-theme')).toBe(false)
  })

  it('falls back to the system theme when localStorage throws', () => {
    html.setAttribute('data-theme', 'dark')
    vi.stubGlobal('localStorage', throwingStorage)
    expect(() => applyTheme()).not.toThrow()
    expect(html.hasAttribute('data-theme')).toBe(false)
  })
})
