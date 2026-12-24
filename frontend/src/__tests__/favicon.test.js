import { describe, it, expect } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

const read = (path) => readFileSync(resolve(__dirname, '../..', path), 'utf8')

// The favicon belongs to the shared app icon set, the logo to the product.
describe('favicon and logo', () => {
  it('links the favicon as SVG in the HTML head', () => {
    expect(read('index.html')).toContain('<link rel="icon" type="image/svg+xml" href="/favicon.svg" />')
  })

  it.each([
    'src/components/AppSidebar.vue',
    'src/components/AppTopBar.vue',
    'src/views/LoginView.vue',
  ])('%s shows the logo, not the favicon', (file) => {
    expect(read(file)).toContain('src="/logo.svg"')
    expect(read(file)).not.toContain('/favicon.svg')
  })

  it('keeps the logo the rocket on the blue square', () => {
    expect(read('public/logo.svg')).toContain('<rect width="100" height="100" rx="24" fill="#1C2FC4"/>')
    expect(read('public/favicon.svg')).not.toContain('<rect')
  })
})
