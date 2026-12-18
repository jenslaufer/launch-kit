import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import EmptyState from '../EmptyState.vue'

describe('EmptyState', () => {
  it('shows the title as a heading and the text below it', () => {
    const wrapper = mount(EmptyState, {
      props: { title: 'Your recipients appear here', text: 'Contacts arrive through the sign-up form.' },
    })
    expect(wrapper.find('h2').text()).toBe('Your recipients appear here')
    const text = wrapper.find('p')
    expect(text.text()).toBe('Contacts arrive through the sign-up form.')
    expect(text.classes()).toContain('text-muted')
  })

  it('renders the action slot', () => {
    const wrapper = mount(EmptyState, {
      props: { title: 'No mails yet' },
      slots: { action: '<button>New mail</button>' },
    })
    expect(wrapper.find('[data-action] button').text()).toBe('New mail')
  })

  it('leaves out the text and the action when none is given', () => {
    const wrapper = mount(EmptyState, { props: { title: 'Nothing here' } })
    expect(wrapper.text()).toBe('Nothing here')
    expect(wrapper.find('p').exists()).toBe(false)
    expect(wrapper.find('[data-action]').exists()).toBe(false)
  })

  it('wraps a long title instead of widening the page', () => {
    const wrapper = mount(EmptyState, { props: { title: 'x'.repeat(80) } })
    expect(wrapper.find('h2').classes()).toContain('wrap-break-word')
  })
})
