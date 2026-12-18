import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import StatusBadge from '../StatusBadge.vue'

const badge = (tone, text = 'bestätigt') => mount(StatusBadge, { props: { tone }, slots: { default: text } })

describe('StatusBadge', () => {
  it.each(['success', 'warning', 'danger', 'neutral'])('renders a decorative dot plus the word for %s', (tone) => {
    const wrapper = badge(tone, 'ausstehend')
    const dot = wrapper.find('[data-dot]')
    expect(dot.exists()).toBe(true)
    expect(dot.attributes('aria-hidden')).toBe('true')
    expect(wrapper.text()).toBe('ausstehend')
  })

  it.each([
    ['success', 'text-success'],
    ['warning', 'text-warning'],
    ['danger', 'text-danger'],
  ])('colours the dot of %s with %s', (tone, cls) => {
    expect(badge(tone).find('[data-dot]').classes()).toEqual(expect.arrayContaining([cls, 'bg-current']))
  })

  it('draws neutral as a hollow dot with muted text', () => {
    const wrapper = badge('neutral')
    expect(wrapper.classes()).toContain('text-muted')
    expect(wrapper.find('[data-dot]').classes()).not.toContain('bg-current')
  })

  it('defaults to neutral', () => {
    expect(mount(StatusBadge, { slots: { default: 'x' } }).classes()).toContain('text-muted')
  })

  it('exposes the tone for styling hooks and tests', () => {
    expect(badge('warning').attributes('data-tone')).toBe('warning')
  })

  it('rejects an unknown tone', () => {
    const { validator } = StatusBadge.props.tone
    expect(validator('success')).toBe(true)
    expect(validator('blue')).toBe(false)
  })
})
