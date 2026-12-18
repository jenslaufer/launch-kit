import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import LoadError from '../LoadError.vue'
import { testI18n } from '../../test/i18n.js'

function mountError(locale = 'en') {
  return mount(LoadError, {
    props: { text: 'Mails could not be loaded.' },
    global: { plugins: [testI18n(locale)] },
  })
}

describe('LoadError', () => {
  it('is an alert with the given text and a warning icon hidden from screen readers', () => {
    const wrapper = mountError()
    const alert = wrapper.find('[role="alert"]')
    expect(alert.exists()).toBe(true)
    expect(alert.text()).toContain('Mails could not be loaded.')
    expect(alert.find('svg').attributes('aria-hidden')).toBe('true')
  })

  it('carries the danger tone on tokens', () => {
    const classes = mountError().find('[role="alert"]').classes()
    expect(classes).toEqual(expect.arrayContaining(['border-danger/35', 'bg-danger/8', 'text-danger']))
  })

  it('offers "Try again" and emits retry on click', async () => {
    const wrapper = mountError()
    const button = wrapper.find('button')
    expect(button.attributes('type')).toBe('button')
    expect(button.text()).toBe('Try again')
    await button.trigger('click')
    expect(wrapper.emitted('retry')).toHaveLength(1)
  })

  it('gives the button a 44px target on phones', () => {
    expect(mountError().find('button').classes()).toEqual(expect.arrayContaining(['min-h-11', 'md:min-h-0']))
  })

  it('speaks German', () => {
    expect(mountError('de').find('button').text()).toBe('Erneut versuchen')
  })
})
