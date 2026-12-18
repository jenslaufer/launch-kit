import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import PageHeader from '../PageHeader.vue'

const header = (props, slots = {}) => mount(PageHeader, { props, slots })

describe('PageHeader', () => {
  it('renders the title as the page heading', () => {
    const wrapper = header({ title: 'Kontakte' })
    expect(wrapper.find('h1').text()).toBe('Kontakte')
  })

  it('renders the context line in the muted tone', () => {
    const p = header({ title: 'Kontakte', context: 'acme' }).find('p')
    expect(p.text()).toBe('acme')
    expect(p.classes()).toContain('text-muted')
  })

  it('leaves out the context line and the action area when not given', () => {
    const wrapper = header({ title: 'Kontakte' })
    expect(wrapper.find('p').exists()).toBe(false)
    expect(wrapper.find('[data-actions]').exists()).toBe(false)
  })

  it('renders the actions slot', () => {
    const wrapper = header({ title: 'Kontakte' }, { actions: '<button>Neuer Kontakt</button>' })
    expect(wrapper.find('[data-actions] button').text()).toBe('Neuer Kontakt')
  })

  it('wraps a long title instead of widening the page', () => {
    const title = 'Willkommensserie für alle Anmeldungen von der Frühjahrsmesse 2026 in Leipzig'
    const wrapper = header({ title })
    expect(wrapper.find('h1').classes()).toContain('break-words')
    expect(wrapper.find('h1').element.parentElement.classList).toContain('min-w-0')
  })
})
