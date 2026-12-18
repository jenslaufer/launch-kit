import { describe, it, expect } from 'vitest'
import { readFileSync } from 'node:fs'
import { mount } from '@vue/test-utils'
import AdminTable from '../AdminTable.vue'
import EmptyState from '../EmptyState.vue'

// happy-dom has no layout: these tests pin structure, ARIA and the hooks the
// phone layout keys on. e2e/styleguide.spec.js measures the real layout at
// 390 px (two-line row, wrapping e-mail, no sideways page scroll), and
// e2e/clients-mobile.spec.js the unmarked table that scrolls sideways.

const COLUMNS = [
  { label: 'Name', skeleton: 'w-32' },
  { label: 'Description', skeleton: 'w-48' },
  { label: '' }, // actions column, no header text, no skeleton bar
]

const LONG_EMAIL = `${'a'.repeat(48)}@example.com`

const MARKED_ROW = `
  <tr class="marked">
    <td data-phone="title">${LONG_EMAIL}</td>
    <td data-phone="meta">Anna Becker</td>
    <td class="unmarked">21.11.2026</td>
    <td data-phone="actions"><button>More</button></td>
  </tr>`
const LEGACY_ROW = '<tr class="data-row"><td>Alice</td><td>Admin</td><td><button>Edit</button></td></tr>'

function mountTable(props = {}, slot = '') {
  return mount(AdminTable, {
    props: { columns: COLUMNS, emptyText: 'Nothing here', ...props },
    slots: { default: slot },
  })
}

describe('AdminTable', () => {
  it('renders the column labels as column headers', () => {
    const ths = mountTable().findAll('thead th')
    expect(ths.map((th) => th.text())).toEqual(['Name', 'Description', ''])
    for (const th of ths) expect(th.attributes('scope')).toBe('col')
  })

  it('draws a hairline-ruled list on the tokens, not a white card', () => {
    const wrapper = mountTable({}, LEGACY_ROW)
    const all = wrapper.findAll('*').flatMap((el) => el.classes())
    expect(all.filter((c) => /-(slate|gray)-\d|(bg|text)-(white|black)|shadow-sm|rounded-xl/.test(c))).toEqual([])
    expect(wrapper.find('thead tr').classes()).toEqual(expect.arrayContaining(['border-b', 'border-text']))
    expect(wrapper.find('thead th').classes()).toEqual(expect.arrayContaining(['text-muted', 'uppercase']))
  })

  it('shows skeleton rows while loading and hides rows and the empty state', () => {
    const wrapper = mountTable({ loading: true, empty: true }, LEGACY_ROW)
    expect(wrapper.findAll('tbody tr')).toHaveLength(3)
    const bar = wrapper.find('.animate-pulse')
    expect(bar.classes()).toEqual(expect.arrayContaining(['bg-border', 'motion-reduce:animate-none']))
    expect(wrapper.text()).not.toContain('Nothing here')
    expect(wrapper.find('.data-row').exists()).toBe(false)
  })

  it('honours a custom skeleton row count', () => {
    expect(mountTable({ loading: true, skeletonRows: 4 }).findAll('tbody tr')).toHaveLength(4)
  })

  it('renders the empty text through EmptyState in a cell spanning all columns', () => {
    const wrapper = mountTable({ loading: false, empty: true })
    const td = wrapper.find('tbody td')
    expect(td.attributes('colspan')).toBe('3')
    const empty = wrapper.findComponent(EmptyState)
    expect(empty.exists()).toBe(true)
    expect(empty.props('title')).toBe('Nothing here')
    expect(td.text()).toBe('Nothing here')
  })

  it('renders slotted rows when not loading and not empty', () => {
    const wrapper = mountTable({ loading: false, empty: false }, LEGACY_ROW)
    expect(wrapper.find('.data-row').exists()).toBe(true)
    expect(wrapper.text()).toContain('Alice')
    expect(wrapper.find('.animate-pulse').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('Nothing here')
  })

  describe('rows without data-phone (views not migrated yet)', () => {
    it('keep every cell and scroll sideways inside a clipped box', () => {
      const wrapper = mountTable({}, LEGACY_ROW)
      expect(wrapper.classes()).toContain('overflow-hidden')
      expect(wrapper.find('table').element.parentElement.className).toContain('overflow-x-auto')
      expect(wrapper.findAll('.data-row td')).toHaveLength(3)
    })

    it('keep their own cell classes: the table adds none to them', () => {
      const wrapper = mountTable({}, LEGACY_ROW)
      for (const td of wrapper.findAll('.data-row td')) expect(td.classes()).toEqual([])
    })
  })

  describe('rows with data-phone cells (phone-row contract)', () => {
    it('keep the marks the phone layout keys on', () => {
      const row = mountTable({}, MARKED_ROW).find('tr.marked')
      expect(row.findAll('[data-phone]').map((td) => td.attributes('data-phone'))).toEqual(['title', 'meta', 'actions'])
      expect(row.find('.unmarked').attributes('data-phone')).toBeUndefined()
    })

    it('measure the breakpoint on the table box, so a 390 px frame shows the phone layout', () => {
      expect(mountTable({}, MARKED_ROW).classes()).toContain('@container')
    })

    // Vitest does not compile <style>; read the rules the browser gets.
    const source = readFileSync(`${process.cwd()}/src/components/AdminTable.vue`, 'utf8')
    const css = source.slice(source.lastIndexOf('<style'))
    const phone = css.slice(css.indexOf('@container (width < 48rem)'))
    const rule = (selector) => phone.match(new RegExp(`${selector.replace(/[[\]()]/g, '\\$&')}[^{]*\\{([^}]*)\\}`))?.[1] ?? ''

    it('below 48rem hide the unmarked cells of a marked row and nothing else', () => {
      expect(css).toContain('@container (width < 48rem)')
      expect(rule('td:not([data-phone])')).toMatch(/display:\s*none|@apply hidden/)
      expect(phone).toMatch(/tr:has\(> ?\[data-phone\]\)/)
    })

    it('below 48rem wrap the title, so a long e-mail never widens the page', () => {
      expect(rule('[data-phone="title"]')).toMatch(/wrap-anywhere|overflow-wrap:\s*anywhere/)
      expect(rule('[data-phone="title"]')).toMatch(/min-w-0|min-width:\s*0/)
    })

    it('carry a 60-character e-mail in the title cell', () => {
      expect(LONG_EMAIL).toHaveLength(60)
      expect(mountTable({}, MARKED_ROW).find('[data-phone="title"]').text()).toBe(LONG_EMAIL)
    })
  })

  it('adds no scroll container when overflow stays visible, so dropdowns escape', () => {
    const wrapper = mountTable({ overflowHidden: false }, MARKED_ROW)
    expect(wrapper.classes()).not.toContain('overflow-hidden')
    expect(wrapper.find('.overflow-x-auto').exists()).toBe(false)
  })
})
