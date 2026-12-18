import { describe, it, expect } from 'vitest'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { resolve } from 'node:path'

const read = (rel) => readFileSync(resolve(fileURLToPath(import.meta.url), '..', rel), 'utf8')
const adminCss = read('../style.css')
const authCss = read('../../../backend/iam/styles/auth.css')

// Shared with the hosted pages (spec, "Tokens", first table).
const SHARED = [
  'primary', 'primary-hover', 'on-primary', 'link', 'bg', 'surface',
  'text', 'muted', 'border', 'danger',
].map((n) => `--color-${n}`).concat('--radius')

// Plan, "Shared interfaces" → "Tokens".
const ALL = [
  'primary', 'primary-hover', 'on-primary', 'link', 'bg', 'surface', 'surface-subtle',
  'text', 'muted', 'border', 'border-strong', 'danger', 'on-danger', 'success',
  'warning', 'ring', 'scrim',
].map((n) => `--color-${n}`).concat('--shadow-overlay', '--radius', '--font-sans', '--font-mono')

const DARK_ONLY = [
  'primary', 'primary-hover', 'on-primary', 'bg', 'surface', 'surface-subtle', 'text', 'muted',
  'border', 'border-strong', 'danger', 'on-danger', 'success', 'warning', 'scrim',
].map((n) => `--color-${n}`).concat('--shadow-overlay')

const stripComments = (css) => css.replace(/\/\*[\s\S]*?\*\//g, '')

/** Inner text of the first `{…}` block whose header matches `header`. */
function block(css, header) {
  const src = stripComments(css)
  const m = header.exec(src)
  if (!m) return null
  let depth = 0
  const start = src.indexOf('{', m.index)
  for (let i = start; i < src.length; i++) {
    if (src[i] === '{') depth++
    else if (src[i] === '}' && --depth === 0) return src.slice(start + 1, i)
  }
  return null
}

/** Top-level custom property declarations of a block body. */
function declarations(body) {
  const flat = body.replace(/\{[^{}]*\}/g, '')
  const out = {}
  for (const [, name, value] of flat.matchAll(/(--[\w-]+)\s*:\s*([^;]+);/g)) {
    out[name] = value.trim().replace(/\s+/g, ' ')
  }
  return out
}

const media = (css) => block(css, /@media\s*\(prefers-color-scheme:\s*dark\)/) ?? ''

function adminThemes() {
  const light = {
    ...declarations(block(adminCss, /@theme\b[^{]*/) ?? ''),
    ...declarations(block(adminCss, /(^|\})\s*:root\s*\{/m) ?? ''),
  }
  const mediaDark = declarations(block(media(adminCss), /:root:not\(\[data-theme="light"\]\)/) ?? '')
  const forcedDark = declarations(block(adminCss, /:root\[data-theme="dark"\]/) ?? '')
  return { light, mediaDark, forcedDark, dark: { ...light, ...mediaDark } }
}

function authThemes() {
  const light = declarations(block(authCss, /@theme\b[^{]*/) ?? '')
  const dark = { ...light, ...declarations(block(media(authCss), /:root/) ?? '') }
  return { light, dark }
}

const admin = adminThemes()
const auth = authThemes()

function luminance(hex) {
  const m = /^#([0-9a-f]{6}|[0-9a-f]{3})$/i.exec(hex)
  if (!m) throw new Error(`not a hex colour: ${hex}`)
  const h = m[1].length === 3 ? [...m[1]].map((c) => c + c).join('') : m[1]
  const [r, g, b] = [0, 2, 4].map((i) => {
    const v = parseInt(h.slice(i, i + 2), 16) / 255
    return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4
  })
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}

function contrast(a, b) {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x)
  return (hi + 0.05) / (lo + 0.05)
}

describe('contrast()', () => {
  it('matches the WCAG reference values', () => {
    expect(contrast('#000000', '#ffffff')).toBeCloseTo(21, 5)
    expect(contrast('#ffffff', '#ffffff')).toBe(1)
    expect(contrast('#777777', '#ffffff')).toBeCloseTo(4.48, 2)
    expect(contrast('#fff', '#000')).toBeCloseTo(21, 5)
  })

  it('rejects a value that is not a hex colour', () => {
    expect(() => contrast('red', '#fff')).toThrow(/not a hex colour/)
  })
})

describe('token parser', () => {
  it('reads top-level declarations and skips nested blocks and comments', () => {
    const css = '@theme { --a: 1; /* --b: 2; */ .x { --c: 3; } --d:  4  5 ; }'
    expect(declarations(block(css, /@theme/))).toEqual({ '--a': '1', '--d': '4 5' })
  })

  it('returns null for a missing block', () => {
    expect(block('a {}', /@theme/)).toBeNull()
  })
})

describe('design tokens in style.css', () => {
  it.each(ALL)('defines %s', (name) => {
    expect(admin.light[name], name).toBeTruthy()
  })

  it('keeps --radius out of @theme, so the bare `rounded` utility stays 0.25rem', () => {
    expect(declarations(block(adminCss, /@theme\b[^{]*/))['--radius']).toBeUndefined()
  })

  it.each(DARK_ONLY)('overrides %s in the dark theme', (name) => {
    expect(admin.mediaDark[name], name).toBeTruthy()
    expect(admin.mediaDark[name], name).not.toBe(admin.light[name])
  })

  it('uses the same dark values for the system preference and data-theme="dark"', () => {
    expect(admin.forcedDark).toEqual(admin.mediaDark)
  })

  it('paints the page ground and base text from the tokens', () => {
    expect(block(adminCss, /(^|\s)body\s*\{/m)).toMatch(/@apply\s+bg-bg\s+text-text\s*;/)
  })

  it('tells the browser about the dark theme in both dark blocks', () => {
    const mediaBlock = block(media(adminCss), /:root:not\(\[data-theme="light"\]\)/)
    const forcedBlock = block(adminCss, /:root\[data-theme="dark"\]/)
    expect(mediaBlock).toMatch(/color-scheme:\s*dark;/)
    expect(forcedBlock).toMatch(/color-scheme:\s*dark;/)
  })

  // The light scope for views not migrated yet is gone (plan, Task 13): only
  // <html data-theme="light"> pins light, by staying out of the dark block.
  it('pins light only on <html>, with no light scope for an element', () => {
    expect(media(adminCss)).toMatch(/:root:not\(\[data-theme="light"\]\)\s*\{/)
    expect(adminCss.replace(/\/\*[\s\S]*?\*\//g, '')).not.toMatch(/(^|[},])\s*\[data-theme="light"\]\s*\{/m)
  })

  it('keeps the login-scale rule', () => {
    expect(adminCss).toMatch(/html\.login-scale\s*\{/)
  })
})

describe('tokens shared with backend/iam/styles/auth.css', () => {
  it.each(SHARED)('%s has the same light value', (name) => {
    expect(auth.light[name], `auth.css ${name}`).toBeTruthy()
    expect(admin.light[name], name).toBe(auth.light[name])
  })

  it.each(SHARED)('%s has the same dark value', (name) => {
    expect(admin.dark[name], name).toBe(auth.dark[name])
  })
})

const TEXT_PAIRS = [
  ['text', 'bg'], ['text', 'surface'], ['muted', 'bg'], ['muted', 'surface'],
  ['on-primary', 'primary'], ['on-danger', 'danger'], ['danger', 'bg'],
  ['success', 'bg'], ['warning', 'bg'],
]
const CONTROL_PAIRS = [['border-strong', 'bg'], ['border-strong', 'surface']]

describe.each([
  ['light', admin.light],
  ['dark', admin.dark],
])('WCAG contrast, %s theme', (_, theme) => {
  const ratio = (fg, bg) => contrast(theme[`--color-${fg}`], theme[`--color-${bg}`])

  it.each(TEXT_PAIRS)('%s on %s is at least 4.5:1', (fg, bg) => {
    expect(ratio(fg, bg)).toBeGreaterThanOrEqual(4.5)
  })

  it.each(CONTROL_PAIRS)('%s on %s is at least 3:1', (fg, bg) => {
    expect(ratio(fg, bg)).toBeGreaterThanOrEqual(3)
  })
})
