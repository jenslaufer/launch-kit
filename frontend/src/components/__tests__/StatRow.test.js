import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import StatRow from '../StatRow.vue'
import { testI18n } from '../../test/i18n.js'

const ITEMS = [
  { label: 'Users', value: 1284 },
  { label: 'Contacts', value: 8931 },
  { label: 'Active flows', value: '4 of 6' },
]

const mountRow = (locale = 'en', items = ITEMS) =>
  mount(StatRow, { props: { items }, global: { plugins: [testI18n(locale)] } })

describe('StatRow', () => {
  it('renders one <dt>/<dd> pair per item', () => {
    const pairs = mountRow().findAll('dl > div')
    expect(pairs).toHaveLength(3)
    for (const pair of pairs) {
      expect(pair.findAll('dt')).toHaveLength(1)
      expect(pair.findAll('dd')).toHaveLength(1)
    }
    expect(pairs.map((p) => p.find('dt').text())).toEqual(['Users', 'Contacts', 'Active flows'])
  })

  it('sets the numbers in tabular figures', () => {
    for (const dd of mountRow().findAll('dd')) expect(dd.classes()).toContain('tabular-nums')
  })

  it('formats numbers in the UI language and keeps strings as given', () => {
    expect(mountRow('en').findAll('dd').map((dd) => dd.text())).toEqual(['1,284', '8,931', '4 of 6'])
    expect(mountRow('de').findAll('dd').map((dd) => dd.text())).toEqual(['1.284', '8.931', '4 of 6'])
  })

  it('wraps to two columns below 48rem and puts every item in one row above', () => {
    const wrapper = mountRow()
    // The breakpoint is the width of the row's own box (a container query), so
    // a 390 px frame on the styleguide shows the phone layout too.
    expect(wrapper.classes()).toContain('@container')
    expect(wrapper.find('dl').classes()).toEqual(
      expect.arrayContaining(['grid-cols-2', '@3xl:grid-flow-col', '@3xl:auto-cols-fr']),
    )
  })

  it('renders nothing for an empty list', () => {
    expect(mountRow('en', []).findAll('dt')).toHaveLength(0)
  })
})
