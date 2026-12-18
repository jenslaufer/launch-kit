import { describe, it, expect, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import BaseModal from '../BaseModal.vue'
import { testI18n } from '../../test/i18n.js'

// Teleport renders to body — we attach to a real element so Teleport works
const attachTo = document.createElement('div')
document.body.appendChild(attachTo)

let wrapper
afterEach(() => {
  wrapper?.unmount()
  wrapper = null
})

function mountModal(props = {}, { slot = '<input id="field" /><button id="ok">OK</button>', provide, locale } = {}) {
  wrapper = mount(BaseModal, {
    props: { show: true, title: 'My Modal', ...props },
    slots: { default: slot },
    attachTo,
    global: { plugins: [testI18n(locale)], provide },
  })
  return wrapper
}

const dialog = () => document.querySelector('[role="dialog"]')
const scrim = () => dialog().parentElement
const closeButton = () => dialog().querySelector('button[aria-label="Close"]')
const pressEscape = () => window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
const pressTab = (shiftKey = false) => {
  const event = new KeyboardEvent('keydown', { key: 'Tab', shiftKey, bubbles: true, cancelable: true })
  document.activeElement.dispatchEvent(event)
  return event
}

describe('BaseModal', () => {
  it('renders title and content when show=true', () => {
    mountModal({}, { slot: '<p>Modal body</p>' })
    expect(dialog().textContent).toContain('My Modal')
    expect(dialog().textContent).toContain('Modal body')
  })

  it('does not render content when show=false', () => {
    mountModal({ show: false }, { slot: '<p>Hidden body</p>' })
    expect(document.body.textContent).not.toContain('Hidden body')
    expect(dialog()).toBeNull()
  })

  it('is a modal dialog named by its title', () => {
    mountModal()
    expect(dialog().getAttribute('aria-modal')).toBe('true')
    const title = document.getElementById(dialog().getAttribute('aria-labelledby'))
    expect(title.tagName).toBe('H2')
    expect(title.textContent.trim()).toBe('My Modal')
  })

  it('paints the panel and scrim from the tokens and leaves the theme to the page', () => {
    mountModal()
    expect(dialog().className).toEqual(expect.stringContaining('bg-surface'))
    expect(dialog().className).toContain('shadow-overlay')
    expect(scrim().className).toContain('bg-scrim')
    expect(dialog().hasAttribute('data-theme')).toBe(false)
    expect(`${dialog().className} ${scrim().className}`).not.toMatch(/slate|bg-white/)
  })

  it('translates the close button', () => {
    mountModal({}, { locale: 'de' })
    expect(dialog().querySelector('button[aria-label="Schließen"]')).not.toBeNull()
  })

  describe('closing', () => {
    it('emits update:show=false from the close button', async () => {
      mountModal()
      closeButton().click()
      expect(wrapper.emitted('update:show')).toEqual([[false]])
    })

    it('emits update:show=false on Escape', () => {
      mountModal()
      pressEscape()
      expect(wrapper.emitted('update:show')).toEqual([[false]])
    })

    it('emits update:show=false on a scrim click, not on a click inside the panel', () => {
      mountModal()
      dialog().click()
      expect(wrapper.emitted('update:show')).toBeUndefined()
      scrim().click()
      expect(wrapper.emitted('update:show')).toEqual([[false]])
    })

    it('ignores Escape while closed', () => {
      mountModal({ show: false })
      pressEscape()
      expect(wrapper.emitted('update:show')).toBeUndefined()
    })
  })

  describe('persistent', () => {
    it('stays open on Escape and on a scrim click', () => {
      mountModal({ persistent: true })
      pressEscape()
      scrim().click()
      expect(wrapper.emitted('update:show')).toBeUndefined()
    })

    it('has no close button: only its own buttons close it', () => {
      mountModal({ persistent: true })
      expect(closeButton()).toBeNull()
    })
  })

  describe('focus', () => {
    it('moves focus to the first field of the body on open', async () => {
      mountModal()
      await flushPromises()
      expect(document.activeElement.id).toBe('field')
    })

    it('focuses the dialog itself when the body has nothing to focus', async () => {
      mountModal({ persistent: true }, { slot: '<p>Read only</p>' })
      await flushPromises()
      expect(document.activeElement).toBe(dialog())
    })

    it('keeps Tab and Shift+Tab inside the dialog', async () => {
      mountModal()
      await flushPromises()
      document.getElementById('ok').focus()
      expect(pressTab().defaultPrevented).toBe(true)
      expect(document.activeElement).toBe(closeButton())
      expect(pressTab(true).defaultPrevented).toBe(true)
      expect(document.activeElement.id).toBe('ok')
    })

    it('returns focus to the opener on close', async () => {
      const opener = document.createElement('button')
      document.body.appendChild(opener)
      opener.focus()
      mountModal({ show: false })
      await wrapper.setProps({ show: true })
      await flushPromises()
      expect(document.activeElement.id).toBe('field')

      await wrapper.setProps({ show: false })
      await flushPromises()
      expect(document.activeElement).toBe(opener)
      opener.remove()
    })

    it('returns focus to the opener when it unmounts while open', async () => {
      const opener = document.createElement('button')
      document.body.appendChild(opener)
      opener.focus()
      mountModal()
      await flushPromises()
      wrapper.unmount()
      wrapper = null
      expect(document.activeElement).toBe(opener)
      opener.remove()
    })
  })
})
