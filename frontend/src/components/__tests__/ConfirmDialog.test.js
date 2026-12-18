import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { reactive } from 'vue'

// Reactive so mutating fullPath drives the dialog's route watcher.
const mockRoute = reactive({ fullPath: '/start' })
vi.mock('vue-router', () => ({
  useRoute: () => mockRoute,
}))

import ConfirmDialog from '../ConfirmDialog.vue'
import { useConfirm } from '../../composables/useConfirm.js'
import { testI18n } from '../../test/i18n.js'

function mountDialog(locale = 'en') {
  return mount(ConfirmDialog, {
    attachTo: document.body,
    global: { stubs: { Teleport: true }, plugins: [testI18n(locale)] },
  })
}

const pressKey = (key, shiftKey = false) => {
  const event = new KeyboardEvent('keydown', { key, shiftKey, bubbles: true, cancelable: true })
  document.activeElement.dispatchEvent(event)
  return event
}

function confirmButton(wrapper) {
  return wrapper.findAll('button').find((b) => b.text() !== 'Cancel')
}

describe('ConfirmDialog', () => {
  beforeEach(() => {
    mockRoute.fullPath = '/start'
  })

  it('defaults to a "Delete" button with the danger variant', async () => {
    const wrapper = mountDialog()
    const { confirm } = useConfirm()
    confirm({ title: 'Delete user?' })
    await flushPromises()

    const btn = confirmButton(wrapper)
    expect(btn.text()).toBe('Delete')
    expect(btn.classes()).toContain('bg-danger')
    wrapper.unmount()
  })

  it('renders the passed label and variant (Send / primary)', async () => {
    const wrapper = mountDialog()
    const { confirm } = useConfirm()
    confirm({ title: 'Send campaign?', confirmLabel: 'Send', variant: 'primary' })
    await flushPromises()

    const btn = confirmButton(wrapper)
    expect(btn.text()).toBe('Send')
    // primary variant, NOT the destructive danger look
    expect(btn.classes()).toContain('bg-primary')
    expect(btn.classes()).not.toContain('bg-danger')
    wrapper.unmount()
  })

  it('renders a passed cancel label, and Cancel again on the next confirm', async () => {
    const wrapper = mountDialog()
    const { confirm, onCancel } = useConfirm()
    confirm({ title: 'Leave?', confirmLabel: 'Leave', cancelLabel: 'Keep editing' })
    await flushPromises()
    expect(wrapper.findAll('button').map((b) => b.text())).toEqual(['Keep editing', 'Leave'])

    onCancel()
    confirm({ title: 'Delete user?' })
    await flushPromises()
    expect(wrapper.findAll('button').map((b) => b.text())).toEqual(['Cancel', 'Delete'])
    wrapper.unmount()
  })

  it('resolves true when the confirm button is clicked', async () => {
    const wrapper = mountDialog()
    const { confirm } = useConfirm()
    const p = confirm({ title: 'Delete user?' })
    await flushPromises()

    await confirmButton(wrapper).trigger('click')

    expect(await p).toBe(true)
    wrapper.unmount()
  })

  it('resolves false when the Cancel button is clicked', async () => {
    const wrapper = mountDialog()
    const { confirm } = useConfirm()
    const p = confirm({ title: 'Delete user?' })
    await flushPromises()

    await wrapper.findAll('button').find((b) => b.text() === 'Cancel').trigger('click')

    expect(await p).toBe(false)
    wrapper.unmount()
  })

  it('resolves a pending confirm as false on route change', async () => {
    const wrapper = mountDialog()
    const { confirm } = useConfirm()
    const p = confirm({ title: 'Still sure?' })

    // Navigate away.
    mockRoute.fullPath = '/elsewhere'
    await flushPromises()

    expect(await p).toBe(false)
    wrapper.unmount()
  })

  it('is an alert dialog named by its title and described by its text', async () => {
    const wrapper = mountDialog()
    const { confirm } = useConfirm()
    confirm({ title: 'Delete mail?', description: 'Flows lose this step.' })
    await flushPromises()

    const dialog = wrapper.find('[role="alertdialog"]')
    expect(dialog.attributes('aria-modal')).toBe('true')
    expect(wrapper.find(`#${dialog.attributes('aria-labelledby')}`).text()).toBe('Delete mail?')
    expect(wrapper.find(`#${dialog.attributes('aria-describedby')}`).text()).toBe('Flows lose this step.')
    wrapper.unmount()
  })

  it('paints itself from the tokens and follows the theme', async () => {
    const wrapper = mountDialog()
    useConfirm().confirm({ title: 'Delete user?' })
    await flushPromises()

    const dialog = wrapper.find('[role="alertdialog"]')
    expect(dialog.classes()).toEqual(expect.arrayContaining(['bg-surface', 'shadow-overlay']))
    expect(dialog.attributes('data-theme')).toBeUndefined()
    expect(wrapper.html()).not.toMatch(/\b(?:bg|text|border)-(?:slate|red|blue)-\d|bg-white/)
    wrapper.unmount()
  })

  it('translates the default labels', async () => {
    const wrapper = mountDialog('de')
    useConfirm().confirm({})
    await flushPromises()

    expect(wrapper.find('h2').text()).toBe('Bestätigen')
    expect(wrapper.findAll('button').map((b) => b.text())).toEqual(['Abbrechen', 'Löschen'])
    wrapper.unmount()
  })

  it('focuses Cancel on open, keeps Tab inside and returns focus to the opener', async () => {
    const opener = document.createElement('button')
    document.body.appendChild(opener)
    opener.focus()
    const wrapper = mountDialog()
    const p = useConfirm().confirm({ title: 'Delete user?' })
    await flushPromises()

    const [cancel, ok] = wrapper.findAll('button').map((b) => b.element)
    expect(document.activeElement).toBe(cancel)
    expect(pressKey('Tab', true).defaultPrevented).toBe(true)
    expect(document.activeElement).toBe(ok)
    expect(pressKey('Tab').defaultPrevented).toBe(true)
    expect(document.activeElement).toBe(cancel)

    pressKey('Escape')
    expect(await p).toBe(false)
    await flushPromises()
    expect(document.activeElement).toBe(opener)
    wrapper.unmount()
    opener.remove()
  })

  it('cancels on Escape', async () => {
    const wrapper = mountDialog()
    const p = useConfirm().confirm({ title: 'Delete user?' })
    await flushPromises()

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(await p).toBe(false)
    await flushPromises()
    expect(wrapper.find('[role="alertdialog"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('resolves a pending confirm as false on unmount', async () => {
    const wrapper = mountDialog()
    const { confirm } = useConfirm()
    const p = confirm({ title: 'Closing?' })

    wrapper.unmount()

    expect(await p).toBe(false)
  })
})
