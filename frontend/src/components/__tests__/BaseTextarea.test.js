import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import BaseTextarea from '../BaseTextarea.vue'

describe('BaseTextarea', () => {
  it('renders label text', () => {
    const wrapper = mount(BaseTextarea, { props: { label: 'Description' } })
    expect(wrapper.find('label').text()).toContain('Description')
  })

  it('does not render label when label prop is absent', () => {
    const wrapper = mount(BaseTextarea)
    expect(wrapper.find('label').exists()).toBe(false)
  })

  it('renders a decorative required asterisk when required', () => {
    const wrapper = mount(BaseTextarea, { props: { label: 'X', required: true } })
    const star = wrapper.find('label span')
    expect(star.attributes('aria-hidden')).toBe('true')
    expect(star.classes()).toContain('text-danger')
  })

  it('reflects modelValue and emits update on input', async () => {
    const wrapper = mount(BaseTextarea, { props: { modelValue: 'hi' } })
    const ta = wrapper.find('textarea')
    expect(ta.element.value).toBe('hi')
    await ta.setValue('bye')
    expect(wrapper.emitted('update:modelValue')[0]).toEqual(['bye'])
  })

  it('applies the requested row count', () => {
    const wrapper = mount(BaseTextarea, { props: { rows: 12 } })
    expect(wrapper.find('textarea').attributes('rows')).toBe('12')
  })

  it('uses resize-none by default and resize-y when requested', () => {
    expect(mount(BaseTextarea).find('textarea').classes()).toContain('resize-none')
    expect(mount(BaseTextarea, { props: { resize: 'y' } }).find('textarea').classes()).toContain('resize-y')
  })

  it('adds font-mono when mono is set', () => {
    expect(mount(BaseTextarea, { props: { mono: true } }).find('textarea').classes()).toContain('font-mono')
  })

  it('uses token utilities for the field', () => {
    expect(mount(BaseTextarea).find('textarea').classes()).toEqual(
      expect.arrayContaining(['bg-surface', 'text-text', 'border-border-strong']),
    )
  })

  it('links an error by aria and draws it in the danger token', () => {
    const wrapper = mount(BaseTextarea, { props: { error: 'Required' } })
    const ta = wrapper.find('textarea')
    expect(ta.classes()).toContain('border-danger')
    expect(ta.attributes('aria-invalid')).toBe('true')
    expect(wrapper.find(`#${ta.attributes('aria-describedby')}`).text()).toBe('Required')
  })

  it('renders the hint slot', () => {
    const wrapper = mount(BaseTextarea, { slots: { hint: '<p class="hint">One per line</p>' } })
    expect(wrapper.find('.hint').text()).toBe('One per line')
  })
})
