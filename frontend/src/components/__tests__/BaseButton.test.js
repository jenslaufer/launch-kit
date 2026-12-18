import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import BaseButton from '../BaseButton.vue'

const button = (props = {}, slot = 'Save') =>
  mount(BaseButton, { props, slots: { default: slot } }).find('button')

describe('BaseButton', () => {
  it('renders slot content', () => {
    expect(button({}, 'Click me').text()).toContain('Click me')
  })

  it('emits click event', async () => {
    const wrapper = mount(BaseButton)
    await wrapper.trigger('click')
    expect(wrapper.emitted('click')).toBeTruthy()
  })

  it('defaults to type="button" and passes another type through', () => {
    expect(button().attributes('type')).toBe('button')
    expect(button({ type: 'submit' }).attributes('type')).toBe('submit')
  })

  describe('loading', () => {
    it('shows a hidden spinner', () => {
      const spinner = button({ loading: true }).find('.animate-spin')
      expect(spinner.exists()).toBe(true)
      expect(spinner.attributes('aria-hidden')).toBe('true')
    })

    it('is disabled and marked aria-busy', () => {
      const btn = button({ loading: true })
      expect(btn.attributes('disabled')).toBeDefined()
      expect(btn.attributes('aria-busy')).toBe('true')
    })

    it('shows the progress cursor, not the faded disabled look', () => {
      const classes = button({ loading: true }).classes()
      expect(classes).toContain('cursor-progress')
      expect(classes).not.toContain('disabled:opacity-40')
    })
  })

  it('has no spinner and no aria-busy when not loading', () => {
    const btn = button({ loading: false })
    expect(btn.find('.animate-spin').exists()).toBe(false)
    expect(btn.attributes('aria-busy')).toBeUndefined()
  })

  it('disabled state sets disabled attribute and the faded look', () => {
    const btn = button({ disabled: true })
    expect(btn.attributes('disabled')).toBeDefined()
    expect(btn.classes()).toEqual(expect.arrayContaining(['disabled:opacity-40', 'disabled:cursor-not-allowed']))
  })

  describe('variants use token utilities', () => {
    it.each([
      ['primary', ['bg-primary', 'text-on-primary', 'enabled:hover:bg-primary-hover']],
      ['secondary', ['bg-surface', 'border-border-strong', 'text-text', 'enabled:hover:bg-surface-subtle']],
      ['ghost', ['bg-transparent', 'border-transparent', 'enabled:hover:bg-surface-subtle']],
      ['danger', ['bg-danger', 'text-on-danger']],
    ])('%s', (variant, expected) => {
      expect(button({ variant }).classes()).toEqual(expect.arrayContaining(expected))
    })

    it('defaults to primary', () => {
      expect(button().classes()).toContain('bg-primary')
    })

    it('only ghost and secondary differ in their border', () => {
      expect(button({ variant: 'ghost' }).classes()).not.toContain('border-border-strong')
    })
  })

  it('draws a focus ring in the link colour', () => {
    expect(button().classes()).toEqual(
      expect.arrayContaining(['focus-visible:outline-2', 'outline-offset-2', 'outline-link']),
    )
  })

  describe('sizes', () => {
    it.each([
      ['sm', ['min-h-8', 'px-3', 'text-xs']],
      ['md', ['min-h-10', 'px-4', 'text-sm']],
      ['lg', ['min-h-12', 'px-5', 'text-base']],
    ])('%s', (size, expected) => {
      expect(button({ size }).classes()).toEqual(expect.arrayContaining(expected))
    })

    it('defaults to md', () => {
      expect(button().classes()).toContain('min-h-10')
    })
  })

  it('keeps a 40-character label inside its container', () => {
    const label = 'Alle Kontakte aus dem Segment entfernen!'
    expect(label).toHaveLength(40)
    const btn = button({}, label)
    expect(btn.classes()).toEqual(expect.arrayContaining(['max-w-full', 'min-w-0']))
    const text = btn.find('span')
    expect(text.text()).toBe(label)
    expect(text.classes()).toEqual(expect.arrayContaining(['min-w-0', 'wrap-break-word']))
  })
})
