import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import BaseInput from '../BaseInput.vue'

describe('BaseInput', () => {
  it('renders label text bound to the input', () => {
    const wrapper = mount(BaseInput, { props: { label: 'Email' } })
    const label = wrapper.find('label')
    expect(label.text()).toContain('Email')
    expect(label.attributes('for')).toBe(wrapper.find('input').attributes('id'))
  })

  it('does not render label element when label prop is absent', () => {
    const wrapper = mount(BaseInput)
    expect(wrapper.find('label').exists()).toBe(false)
  })

  it('emits update:modelValue on input', async () => {
    const wrapper = mount(BaseInput, { props: { modelValue: '' } })
    const input = wrapper.find('input')
    await input.setValue('hello')
    expect(wrapper.emitted('update:modelValue')).toBeTruthy()
    expect(wrapper.emitted('update:modelValue')[0]).toEqual(['hello'])
  })

  it('reflects modelValue in input value', () => {
    const wrapper = mount(BaseInput, { props: { modelValue: 'test@example.com' } })
    expect(wrapper.find('input').element.value).toBe('test@example.com')
  })

  it('passes type and placeholder through', () => {
    const input = mount(BaseInput, { props: { type: 'email', placeholder: 'a@b.de' } }).find('input')
    expect(input.attributes('type')).toBe('email')
    expect(input.attributes('placeholder')).toBe('a@b.de')
  })

  it('uses token utilities for the field', () => {
    expect(mount(BaseInput).find('input').classes()).toEqual(
      expect.arrayContaining(['bg-surface', 'text-text', 'border-border-strong', 'rounded-(--radius)', 'placeholder:text-muted']),
    )
  })

  describe('error', () => {
    const mountWithError = () => mount(BaseInput, { props: { error: 'Required field' } })

    it('shows the error message', () => {
      expect(mountWithError().find('p').text()).toBe('Required field')
    })

    it('sets aria-invalid and points aria-describedby to the error text', () => {
      const wrapper = mountWithError()
      const input = wrapper.find('input')
      expect(input.attributes('aria-invalid')).toBe('true')
      const error = wrapper.find(`#${input.attributes('aria-describedby')}`)
      expect(error.text()).toBe('Required field')
      expect(error.classes()).toContain('text-danger')
    })

    it('draws the border in the danger token', () => {
      const classes = mountWithError().find('input').classes()
      expect(classes).toContain('border-danger')
      expect(classes).not.toContain('border-border-strong')
    })

    it('marks the error icon as decorative', () => {
      expect(mountWithError().find('p svg').attributes('aria-hidden')).toBe('true')
    })
  })

  it('is aria-invalid="false" without an error', () => {
    expect(mount(BaseInput).find('input').attributes('aria-invalid')).toBe('false')
  })

  it('disables the input when disabled prop is true', () => {
    const input = mount(BaseInput, { props: { disabled: true } }).find('input')
    expect(input.attributes('disabled')).toBeDefined()
    expect(input.classes()).toEqual(expect.arrayContaining(['disabled:bg-bg', 'disabled:text-muted']))
  })

  it('renders a decorative required asterisk and sets required', () => {
    const wrapper = mount(BaseInput, { props: { label: 'Email', required: true } })
    const star = wrapper.find('label span')
    expect(star.text()).toBe('*')
    expect(star.attributes('aria-hidden')).toBe('true')
    expect(star.classes()).toContain('text-danger')
    expect(wrapper.find('input').attributes('required')).toBeDefined()
  })

  it('renders a hint linked via aria-describedby', () => {
    const wrapper = mount(BaseInput, { props: { hint: 'Leer lassen' } })
    const hintId = wrapper.find('input').attributes('aria-describedby')
    const hint = wrapper.find(`#${hintId}`)
    expect(hint.text()).toBe('Leer lassen')
    expect(hint.classes()).toContain('text-muted')
  })

  it('links both hint and error when both are set', () => {
    const wrapper = mount(BaseInput, { props: { hint: 'Hinweis', error: 'Fehler' } })
    const ids = wrapper.find('input').attributes('aria-describedby').split(' ')
    expect(ids.map((id) => wrapper.find(`#${id}`).text())).toEqual(['Hinweis', 'Fehler'])
  })

  it('omits aria-describedby without hint and error', () => {
    const wrapper = mount(BaseInput)
    expect(wrapper.find('input').attributes('aria-describedby')).toBeUndefined()
  })

  it('adds font-mono when mono is set', () => {
    expect(mount(BaseInput, { props: { mono: true } }).find('input').classes()).toContain('font-mono')
    expect(mount(BaseInput).find('input').classes()).not.toContain('font-mono')
  })

  it('renders a large variant 48 px high with at least 16px text (login, no iOS focus zoom)', () => {
    const input = mount(BaseInput, { props: { size: 'lg' } }).find('input')
    expect(input.classes()).toEqual(expect.arrayContaining(['min-h-12', 'text-base']))
    expect(input.classes()).not.toContain('text-sm')
  })

  it('keeps 16px text and a 44px target at the default size', () => {
    const classes = mount(BaseInput).find('input').classes()
    expect(classes).toEqual(expect.arrayContaining(['min-h-11', 'text-base']))
    expect(classes).not.toContain('min-h-12')
  })
})
