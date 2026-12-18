import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import BaseSelect from '../BaseSelect.vue'

const OPTIONS = '<option value="">— None —</option><option value="a">Alpha</option>'

describe('BaseSelect', () => {
  it('renders label and slotted options', () => {
    const wrapper = mount(BaseSelect, { props: { label: 'Segment' }, slots: { default: OPTIONS } })
    expect(wrapper.find('label').text()).toContain('Segment')
    expect(wrapper.findAll('option')).toHaveLength(2)
  })

  it('reflects modelValue', () => {
    const wrapper = mount(BaseSelect, { props: { modelValue: 'a' }, slots: { default: OPTIONS } })
    expect(wrapper.find('select').element.value).toBe('a')
  })

  it('emits update:modelValue and change on selection', async () => {
    const wrapper = mount(BaseSelect, { props: { modelValue: '' }, slots: { default: OPTIONS } })
    await wrapper.find('select').setValue('a')
    expect(wrapper.emitted('update:modelValue')[0]).toEqual(['a'])
    expect(wrapper.emitted('change')).toBeTruthy()
  })

  it('uses token utilities and its own chevron', () => {
    const wrapper = mount(BaseSelect, { slots: { default: OPTIONS } })
    expect(wrapper.find('select').classes()).toEqual(
      expect.arrayContaining(['bg-surface', 'border-border-strong', 'appearance-none', 'pr-10']),
    )
    expect(wrapper.find('svg').attributes('aria-hidden')).toBe('true')
  })

  it('links an error by aria and draws it in the danger token', () => {
    const wrapper = mount(BaseSelect, { props: { error: 'Pick one' }, slots: { default: OPTIONS } })
    const select = wrapper.find('select')
    expect(select.classes()).toContain('border-danger')
    expect(select.attributes('aria-invalid')).toBe('true')
    expect(wrapper.find(`#${select.attributes('aria-describedby')}`).text()).toBe('Pick one')
  })

  it('has no aria-describedby without an error', () => {
    const select = mount(BaseSelect, { slots: { default: OPTIONS } }).find('select')
    expect(select.attributes('aria-describedby')).toBeUndefined()
    expect(select.attributes('aria-invalid')).toBe('false')
  })

  it('renders a decorative required asterisk', () => {
    const wrapper = mount(BaseSelect, { props: { label: 'X', required: true }, slots: { default: OPTIONS } })
    expect(wrapper.find('label span').attributes('aria-hidden')).toBe('true')
    expect(wrapper.find('select').attributes('required')).toBeDefined()
  })

  it('disables the select when disabled', () => {
    const wrapper = mount(BaseSelect, { props: { disabled: true }, slots: { default: OPTIONS } })
    expect(wrapper.find('select').attributes('disabled')).toBeDefined()
  })
})
