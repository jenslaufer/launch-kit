import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import BaseToggle from '../BaseToggle.vue'

const checkbox = (wrapper) => wrapper.find('input[type="checkbox"]')

describe('BaseToggle', () => {
  it('renders the label text', () => {
    const wrapper = mount(BaseToggle, { props: { label: 'Registration enabled' } })
    expect(wrapper.text()).toContain('Registration enabled')
  })

  it('names the checkbox by its label', () => {
    const wrapper = mount(BaseToggle, { props: { label: 'Can create tenants' } })
    expect(checkbox(wrapper).attributes('aria-label')).toBe('Can create tenants')
  })

  it('reflects modelValue in the checked state', async () => {
    const wrapper = mount(BaseToggle, { props: { label: 'X', modelValue: true } })
    expect(checkbox(wrapper).element.checked).toBe(true)
    await wrapper.setProps({ modelValue: false })
    expect(checkbox(wrapper).element.checked).toBe(false)
  })

  it('treats a missing modelValue as unchecked', () => {
    const wrapper = mount(BaseToggle, { props: { label: 'X' } })
    expect(checkbox(wrapper).element.checked).toBe(false)
  })

  it('emits update:modelValue with the new state on change', async () => {
    const wrapper = mount(BaseToggle, { props: { label: 'X', modelValue: false } })
    await checkbox(wrapper).setValue(true)
    await checkbox(wrapper).setValue(false)
    expect(wrapper.emitted('update:modelValue')).toEqual([[true], [false]])
  })

  it('disables the checkbox when disabled is set', () => {
    const wrapper = mount(BaseToggle, { props: { label: 'X', disabled: true } })
    expect(checkbox(wrapper).attributes('disabled')).toBeDefined()
  })

  it('is enabled by default', () => {
    const wrapper = mount(BaseToggle, { props: { label: 'X' } })
    expect(checkbox(wrapper).attributes('disabled')).toBeUndefined()
  })

  it('draws the track and its focus ring from tokens', () => {
    const track = mount(BaseToggle, { props: { label: 'X' } }).find('input + span')
    expect(track.attributes('aria-hidden')).toBe('true')
    expect(track.classes()).toEqual(
      expect.arrayContaining(['bg-border-strong', 'peer-checked:bg-primary', 'peer-focus-visible:outline-2', 'outline-link']),
    )
  })

  it('toggles when the visible label is clicked', async () => {
    const wrapper = mount(BaseToggle, { props: { label: 'X', modelValue: false }, attachTo: document.body })
    wrapper.find('label').element.click()
    expect(wrapper.emitted('update:modelValue')).toEqual([[true]])
    wrapper.unmount()
  })
})
