import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import Chip from '../Chip.vue'

describe('Chip', () => {
  it('renders the slot text on the subtle surface', () => {
    const wrapper = mount(Chip, { slots: { default: 'Newsletter' } })
    expect(wrapper.text()).toBe('Newsletter')
    expect(wrapper.classes()).toEqual(expect.arrayContaining(['bg-surface-subtle', 'border-border', 'rounded-full']))
  })

  it('truncates a long name and keeps it reachable through a passed title', () => {
    const name = 'Alle Interessenten aus der Frühjahrskampagne 2026'
    const wrapper = mount(Chip, { attrs: { title: name }, slots: { default: name } })
    expect(wrapper.classes()).toEqual(expect.arrayContaining(['truncate', 'max-w-full']))
    expect(wrapper.attributes('title')).toBe(name)
  })
})
