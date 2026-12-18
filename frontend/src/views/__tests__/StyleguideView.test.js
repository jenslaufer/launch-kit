import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises, RouterLinkStub } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import StyleguideView from '../StyleguideView.vue'
import BaseButton from '../../components/BaseButton.vue'
import BaseInput from '../../components/BaseInput.vue'
import BaseSelect from '../../components/BaseSelect.vue'
import BaseTextarea from '../../components/BaseTextarea.vue'
import BaseToggle from '../../components/BaseToggle.vue'
import StatusBadge from '../../components/StatusBadge.vue'
import RoleBadge from '../../components/RoleBadge.vue'
import Chip from '../../components/Chip.vue'
import PageHeader from '../../components/PageHeader.vue'
import AdminTable from '../../components/AdminTable.vue'
import RowMenu from '../../components/RowMenu.vue'
import EmptyState from '../../components/EmptyState.vue'
import LoadError from '../../components/LoadError.vue'
import DetailPageState from '../../components/DetailPageState.vue'
import StatRow from '../../components/StatRow.vue'
import BaseModal from '../../components/BaseModal.vue'
import SidePanel from '../../components/SidePanel.vue'
import ToastItem from '../../components/ToastItem.vue'
import { useToastStore } from '../../stores/toast.js'
import { useConfirm } from '../../composables/useConfirm.js'
import { THEME_KEY } from '../../theme.js'
import { testI18n } from '../../test/i18n.js'
import en from '../../locales/en.json'

// Vitest blanks CSS imports, ?raw included; hand the view the real file.
vi.mock('../../style.css?raw', async () => {
  const { readFileSync } = await import('node:fs')
  return { default: readFileSync(`${process.cwd()}/src/style.css`, 'utf8') }
})

const html = document.documentElement
const mountView = (locale = 'en') =>
  mount(StyleguideView, {
    global: {
      plugins: [testI18n(locale), createTestingPinia({ createSpy: vi.fn })],
      stubs: { RouterLink: RouterLinkStub },
    },
    attachTo: document.body,
  })

/** Text of the state captions of one section. */
const captions = (section) => section.findAll('small').map((s) => s.text())
const section = (wrapper, key) => wrapper.find(`section[aria-labelledby="sg-${key}"]`)

describe('StyleguideView', () => {
  let wrapper
  beforeEach(() => {
    localStorage.clear()
    html.removeAttribute('data-theme')
  })
  afterEach(() => wrapper?.unmount())

  it('shows a section for the tokens and one per component group', () => {
    wrapper = mountView()
    const ids = wrapper.findAll('section').map((s) => s.attributes('aria-labelledby'))
    expect(ids).toEqual([
      'sg-tokens', 'sg-header', 'sg-buttons', 'sg-inputs', 'sg-select', 'sg-textarea', 'sg-toggle', 'sg-badges',
      'sg-table', 'sg-rowmenu', 'sg-empty', 'sg-loaderror', 'sg-detailstate', 'sg-stats', 'sg-dialogs', 'sg-panel',
      'sg-toasts',
    ])
    for (const id of ids) expect(wrapper.find(`#${id}`).text()).not.toBe('')
  })

  describe('tokens', () => {
    const row = (name) => {
      const tr = wrapper.findAll('tbody tr').find((r) => r.find('th').text() === name)
      return tr?.findAll('td').map((td) => td.text())
    }

    it('lists light and dark values side by side, read from style.css', () => {
      wrapper = mountView()
      expect(row('--color-primary')).toEqual(['#1d1f24', '#eeeef1'])
      expect(row('--color-surface')).toEqual(['#ffffff', '#131417'])
      expect(row('--color-warning')).toEqual(['#9a6200', '#e0a84a'])
      expect(row('--radius')).toEqual(['0.5rem', '0.5rem'])
    })

    it('repeats a value the dark theme does not override', () => {
      wrapper = mountView()
      expect(row('--color-link')).toEqual(['var(--color-primary)', 'var(--color-primary)'])
    })

    it('paints each swatch with its own theme value, not the active one', () => {
      wrapper = mountView()
      const tr = wrapper.findAll('tbody tr').find((r) => r.find('th').text() === '--color-link')
      const swatches = tr.findAll('[data-swatch]').map((s) => s.attributes('style'))
      expect(swatches[0]).toContain('#1d1f24')
      expect(swatches[1]).toContain('#eeeef1')
    })

    it('lists every colour token of the plan', () => {
      wrapper = mountView()
      const names = wrapper.findAll('tbody th').map((th) => th.text())
      for (const n of ['primary', 'on-primary', 'surface-subtle', 'border-strong', 'success', 'on-danger', 'ring', 'scrim']) {
        expect(names).toContain(`--color-${n}`)
      }
      expect(names).toEqual(expect.arrayContaining(['--shadow-overlay', '--font-sans', '--font-mono']))
    })
  })

  describe('states', () => {
    const s = en.styleguide.states

    it('shows every button variant in default, hover, focus, disabled and loading', () => {
      wrapper = mountView()
      const buttons = section(wrapper, 'buttons')
      expect(captions(buttons)).toEqual(expect.arrayContaining([s.default, s.hover, s.focus, s.disabled, s.loading]))
      const variants = buttons.findAllComponents(BaseButton).map((b) => b.props('variant'))
      expect(new Set(variants)).toEqual(new Set(['primary', 'secondary', 'ghost', 'danger']))
    })

    it('pins hover and focus through data-preview wrappers', () => {
      wrapper = mountView()
      const buttons = section(wrapper, 'buttons')
      expect(buttons.findAll('[data-preview="hover"] button').length).toBeGreaterThanOrEqual(4)
      expect(buttons.findAll('[data-preview="focus"] button').length).toBeGreaterThanOrEqual(4)
    })

    it('renders a loading button that is busy and disabled', () => {
      wrapper = mountView()
      const busy = section(wrapper, 'buttons').find('button[aria-busy="true"]')
      expect(busy.exists()).toBe(true)
      expect(busy.attributes('disabled')).toBeDefined()
    })

    it('shows a long label in a narrow box', () => {
      wrapper = mountView()
      const long = section(wrapper, 'buttons').find('[data-long-label] button')
      expect(long.text()).toBe(en.styleguide.sample.longLabel)
      expect(long.text().length).toBeGreaterThanOrEqual(40)
    })

    it.each([
      ['inputs', BaseInput],
      ['select', BaseSelect],
      ['textarea', BaseTextarea],
    ])('shows %s in default, hover, focus, error and disabled', (key, Comp) => {
      wrapper = mountView()
      const sec = section(wrapper, key)
      expect(captions(sec)).toEqual(expect.arrayContaining([s.default, s.hover, s.focus, s.error, s.disabled]))
      const fields = sec.findAllComponents(Comp)
      expect(fields.some((f) => f.props('error'))).toBe(true)
      expect(fields.some((f) => f.props('disabled'))).toBe(true)
      expect(sec.find('[aria-invalid="true"]').exists()).toBe(true)
    })

    it('shows the mono input in its error state', () => {
      wrapper = mountView()
      const mono = section(wrapper, 'inputs').findAllComponents(BaseInput).find((f) => f.props('mono'))
      expect(mono.props('error')).toBeTruthy()
    })

    it('shows the toggle off, on, focused and disabled', () => {
      wrapper = mountView()
      const sec = section(wrapper, 'toggle')
      expect(captions(sec)).toEqual(expect.arrayContaining([s.off, s.on, s.focus, s.disabled]))
      const toggles = sec.findAllComponents(BaseToggle)
      expect(toggles.map((t) => t.props('modelValue'))).toContain(true)
      expect(toggles.some((t) => t.props('disabled'))).toBe(true)
    })

    it('shows every status tone, both roles and chips', () => {
      wrapper = mountView()
      const sec = section(wrapper, 'badges')
      const tones = sec.findAllComponents(StatusBadge).map((b) => b.props('tone'))
      expect(tones).toEqual(expect.arrayContaining(['success', 'warning', 'danger', 'neutral']))
      expect(sec.findAllComponents(RoleBadge).map((b) => b.props('role'))).toEqual(['admin', 'user'])
      expect(sec.findAllComponents(Chip).length).toBeGreaterThanOrEqual(2)
    })

    it('shows the page header with context and action, and with a long title', () => {
      wrapper = mountView()
      const headers = section(wrapper, 'header').findAllComponents(PageHeader)
      expect(headers).toHaveLength(2)
      expect(headers[0].props()).toEqual({ title: 'Contacts', context: 'Everyone who receives mail from Acme.' })
      expect(headers[0].find('[data-actions]').text()).toBe('New contact')
      expect(headers[1].props('title').length).toBeGreaterThan(60)
    })

    it('uses PageHeader for its own title, with the theme preview as action', () => {
      wrapper = mountView()
      const own = wrapper.findAllComponents(PageHeader)[0]
      expect(own.props('title')).toBe('Styleguide')
      expect(own.find('[data-actions] [role="group"]').exists()).toBe(true)
    })

    it('keeps sample fields editable without a backend', async () => {
      wrapper = mountView()
      const input = section(wrapper, 'inputs').find('input')
      await input.setValue('neu@example.de')
      expect(input.element.value).toBe('neu@example.de')
    })
  })

  describe('table, menus and feedback', () => {
    it('shows the sample table on the desktop and inside a 390 px frame', () => {
      wrapper = mountView()
      const sec = section(wrapper, 'table')
      const tables = sec.findAllComponents(AdminTable)
      expect(tables.length).toBeGreaterThanOrEqual(2)
      const frame = sec.find('[data-frame="phone"]')
      expect(frame.classes()).toContain('w-[390px]')
      expect(frame.findComponent(AdminTable).exists()).toBe(true)
    })

    it('marks the sample cells for the phone layout, with a 60-character e-mail as title', () => {
      wrapper = mountView()
      const titles = section(wrapper, 'table').findAll('[data-phone="title"]').map((td) => td.text())
      expect(titles.some((t) => t.length === 60 && t.includes('@'))).toBe(true)
      const row = section(wrapper, 'table').find('tbody tr')
      expect(row.findAll('[data-phone="meta"]').length).toBeGreaterThan(0)
      expect(row.findAll('[data-phone="actions"]')).toHaveLength(1)
      expect(row.findAll('td:not([data-phone])').length).toBeGreaterThan(0)
    })

    it('shows the loading and the empty table', () => {
      wrapper = mountView()
      const tables = section(wrapper, 'table').findAllComponents(AdminTable)
      expect(tables.some((t) => t.props('loading'))).toBe(true)
      expect(tables.some((t) => t.props('empty') && t.props('emptyText'))).toBe(true)
    })

    it('shows the row menu in a phone frame and runs an item', async () => {
      wrapper = mountView()
      const menu = section(wrapper, 'rowmenu').findComponent(RowMenu)
      expect(menu.props('items').map((i) => i.label)).toEqual(['Edit', 'Resend confirmation', 'Delete'])
      expect(menu.props('items')[2].danger).toBe(true)
      expect(menu.element.closest('.\\@container')).not.toBeNull()
      menu.props('items')[0].onSelect()
      expect(useToastStore().add).toHaveBeenCalledWith('success', expect.any(String))
    })

    it('shows an empty state with its action', () => {
      wrapper = mountView()
      const empty = section(wrapper, 'empty').findComponent(EmptyState)
      expect(empty.props('title')).toBe('Your recipients appear here')
      expect(empty.find('[data-action] button').exists()).toBe(true)
    })

    it('shows the load error with its retry', () => {
      wrapper = mountView()
      const error = section(wrapper, 'loaderror').findComponent(LoadError)
      expect(error.props('text')).toBe('Contacts could not be loaded.')
      expect(error.find('button').text()).toBe('Try again')
    })

    it('shows a detail page loading, not found and failed', () => {
      wrapper = mountView()
      const states = section(wrapper, 'detailstate').findAllComponents(DetailPageState)
      expect(states.map((s) => s.props('state'))).toEqual(['loading', 'notFound', 'error'])
      expect(states[0].find('[role="status"]').text()).toBe('Loading…')
      expect(states[1].findComponent(EmptyState).props('title')).toBe('Campaign not found')
      expect(states[1].findComponent(RouterLinkStub).text()).toBe('Back to campaigns')
      expect(states[2].find('[role="alert"]').text()).toContain('The campaign could not be loaded.')
    })

    it('shows a stat row with tabular numbers', () => {
      wrapper = mountView()
      const row = section(wrapper, 'stats').findComponent(StatRow)
      expect(row.props('items').length).toBe(4)
      expect(row.findAll('dd.tabular-nums')).toHaveLength(4)
    })

    it('opens a normal and a persistent dialog; the persistent one closes only through its button', async () => {
      wrapper = mountView()
      const buttons = section(wrapper, 'dialogs').findAll('button')
      const [normal, persistent] = section(wrapper, 'dialogs').findAllComponents(BaseModal)
      expect(persistent.props('persistent')).toBe(true)

      await buttons.find((b) => b.text() === 'Open dialog').trigger('click')
      expect(normal.props('show')).toBe(true)
      document.querySelector('[role="dialog"] button[aria-label="Close"]').click()
      await flushPromises()
      expect(normal.props('show')).toBe(false)

      await buttons.find((b) => b.text() === 'Open persistent dialog').trigger('click')
      expect(persistent.props('show')).toBe(true)
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
      await flushPromises()
      expect(persistent.props('show')).toBe(true)
      const done = [...document.querySelectorAll('[role="dialog"] button')].find((b) => b.textContent.trim() === 'I saved them')
      done.click()
      await flushPromises()
      expect(persistent.props('show')).toBe(false)
    })

    it('opens the destructive confirm', async () => {
      wrapper = mountView()
      const { visible, cancelPending } = useConfirm()
      await section(wrapper, 'dialogs').findAll('button').find((b) => b.text() === 'Delete mail').trigger('click')
      expect(visible.value).toBe(true)
      cancelPending()
    })

    it('opens the side panel with fields and a footer-start action, and closes it on cancel', async () => {
      wrapper = mountView()
      const sec = section(wrapper, 'panel')
      const panel = sec.findComponent(SidePanel)
      expect(panel.props('show')).toBe(false)

      await sec.findAll('button').find((b) => b.text() === 'Open side panel').trigger('click')
      expect(panel.props('show')).toBe(true)
      const dialog = document.querySelector('[role="dialog"]')
      expect(dialog.querySelectorAll('input')).toHaveLength(2)
      const buttons = [...dialog.querySelectorAll('button')].map((b) => b.textContent.trim())
      expect(buttons).toEqual(expect.arrayContaining(['Delete', 'Cancel', 'Save']))

      ;[...dialog.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Cancel').click()
      await flushPromises()
      expect(panel.props('show')).toBe(false)
    })

    it('shows a success and an error toast, and raises live ones', async () => {
      wrapper = mountView()
      const sec = section(wrapper, 'toasts')
      expect(sec.findAllComponents(ToastItem).map((t) => t.attributes('role'))).toEqual(['status', 'alert'])
      await sec.findAll('button').find((b) => b.text() === 'Show error toast').trigger('click')
      expect(useToastStore().add).toHaveBeenCalledWith('error', expect.any(String))
    })
  })

  describe('theme preview', () => {
    const themeButton = (label) => wrapper.findAll('[role="group"] button').find((b) => b.text() === label)

    it('switches <html> to dark and light without storing the choice', async () => {
      wrapper = mountView()
      await themeButton('Dark').trigger('click')
      expect(html.getAttribute('data-theme')).toBe('dark')
      expect(themeButton('Dark').attributes('aria-pressed')).toBe('true')
      await themeButton('Light').trigger('click')
      expect(html.getAttribute('data-theme')).toBe('light')
      expect(localStorage.getItem(THEME_KEY)).toBeNull()
    })

    it('starts on the stored choice', () => {
      localStorage.setItem(THEME_KEY, 'dark')
      wrapper = mountView()
      expect(themeButton('Dark').attributes('aria-pressed')).toBe('true')
      expect(themeButton('System').attributes('aria-pressed')).toBe('false')
    })

    it('restores the stored choice when the page is left', async () => {
      localStorage.setItem(THEME_KEY, 'light')
      wrapper = mountView()
      await themeButton('Dark').trigger('click')
      wrapper.unmount()
      wrapper = null
      expect(html.getAttribute('data-theme')).toBe('light')
    })

    it('falls back to the system theme on leaving when nothing is stored', async () => {
      wrapper = mountView()
      await themeButton('Dark').trigger('click')
      wrapper.unmount()
      wrapper = null
      expect(html.hasAttribute('data-theme')).toBe(false)
    })
  })

  it('speaks German', () => {
    wrapper = mountView('de')
    expect(section(wrapper, 'buttons').text()).toContain('Fokus')
    expect(section(wrapper, 'empty').text()).toContain('Hier erscheinen deine Empfänger')
    expect(section(wrapper, 'loaderror').text()).toContain('Erneut versuchen')
    expect(section(wrapper, 'detailstate').text()).toContain('Kampagne nicht gefunden')
    expect(section(wrapper, 'table').find('th').text()).toBe('E-Mail')
    expect(wrapper.find('h1').text()).toBe('Styleguide')
  })
})
