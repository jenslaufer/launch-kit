import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import RoleBadge from '../RoleBadge.vue'
import StatusBadge from '../StatusBadge.vue'

describe('RoleBadge', () => {
  it.each(['admin', 'user'])('renders the %s role as a neutral StatusBadge', (role) => {
    const wrapper = mount(RoleBadge, { props: { role } })
    const badge = wrapper.findComponent(StatusBadge)
    expect(badge.exists()).toBe(true)
    expect(badge.props('tone')).toBe('neutral')
    expect(wrapper.text()).toBe(role)
  })

  it('shows the dot next to the word, not colour alone', () => {
    const wrapper = mount(RoleBadge, { props: { role: 'admin' } })
    expect(wrapper.find('[data-dot]').exists()).toBe(true)
  })
})
