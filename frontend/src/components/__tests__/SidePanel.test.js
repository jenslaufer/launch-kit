import { describe, it, expect, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createRouter, createMemoryHistory } from 'vue-router'
import SidePanel from '../SidePanel.vue'
import { testI18n } from '../../test/i18n.js'

const attachTo = document.createElement('div')
document.body.appendChild(attachTo)

let wrapper
afterEach(() => {
  wrapper?.unmount()
  wrapper = null
})

const FIELDS = '<input id="first" /><input id="second" />'

function mountPanel(props = {}, { slots = {}, plugins = [], locale } = {}) {
  wrapper = mount(SidePanel, {
    props: { show: true, title: 'Edit contact', submitLabel: 'Save', ...props },
    slots: { default: FIELDS, ...slots },
    attachTo,
    global: { plugins: [testI18n(locale), ...plugins] },
  })
  return wrapper
}

const dialog = () => document.querySelector('[role="dialog"]')
const scrim = () => dialog().parentElement
const button = (name) =>
  [...dialog().querySelectorAll('button')].find(
    (b) => b.textContent.trim() === name || b.getAttribute('aria-label') === name,
  )
const pressEscape = () => window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
const pressTab = (shiftKey = false) => {
  const event = new KeyboardEvent('keydown', { key: 'Tab', shiftKey, bubbles: true, cancelable: true })
  document.activeElement.dispatchEvent(event)
  return event
}
const submitted = () => wrapper.emitted('submit')

describe('SidePanel', () => {
  it('renders nothing while closed', () => {
    mountPanel({ show: false })
    expect(dialog()).toBeNull()
  })

  it('is a modal dialog named by its title', () => {
    mountPanel()
    expect(dialog().getAttribute('aria-modal')).toBe('true')
    const title = document.getElementById(dialog().getAttribute('aria-labelledby'))
    expect(title.textContent.trim()).toBe('Edit contact')
  })

  it('renders the fields, the footer-start slot and both footer buttons', () => {
    mountPanel({}, { slots: { 'footer-start': '<button type="button" id="extra">Remove</button>' } })
    expect(dialog().querySelector('#first')).not.toBeNull()
    expect(dialog().querySelector('#extra')).not.toBeNull()
    expect(button('Save').getAttribute('type')).toBe('submit')
    expect(button('Cancel').getAttribute('type')).toBe('button')
  })

  it('takes a custom cancel label', () => {
    mountPanel({ cancelLabel: 'Discard' })
    expect(button('Discard')).toBeDefined()
  })

  it('translates its own labels', () => {
    mountPanel({}, { locale: 'de' })
    expect(button('Abbrechen')).toBeDefined()
    expect(button('Schließen')).toBeDefined()
  })

  it('slides in at the right and goes full-screen below 48rem', () => {
    mountPanel()
    const cls = dialog().className
    expect(cls).toContain('right-0')
    expect(cls).toContain('inset-y-0')
    expect(cls).toContain('w-full')
    expect(cls).toContain('md:max-w-md')
  })

  it('paints panel and scrim from the tokens and follows the theme', () => {
    mountPanel()
    expect(dialog().className).toContain('bg-surface')
    expect(dialog().className).toContain('shadow-overlay')
    expect(scrim().className).toContain('bg-scrim')
    expect(dialog().hasAttribute('data-theme')).toBe(false)
  })

  describe('submit', () => {
    it('emits submit from the submit button and does not close itself', async () => {
      mountPanel()
      button('Save').click()
      await flushPromises()
      expect(submitted()).toHaveLength(1)
      expect(wrapper.emitted('update:show')).toBeUndefined()
    })

    it('disables submit and cancel while busy', () => {
      mountPanel({ busy: true })
      const save = [...dialog().querySelectorAll('button[type="submit"]')][0]
      expect(save.disabled).toBe(true)
      expect(save.getAttribute('aria-busy')).toBe('true')
      expect(button('Cancel').disabled).toBe(true)
    })
  })

  describe('closing without submit', () => {
    it.each([
      ['Escape', () => pressEscape()],
      ['the scrim', () => scrim().click()],
      ['the cancel button', () => button('Cancel').click()],
      ['the close button', () => button('Close').click()],
    ])('closes on %s', async (_, act) => {
      mountPanel()
      act()
      await flushPromises()
      expect(wrapper.emitted('update:show')).toEqual([[false]])
      expect(submitted()).toBeUndefined()
    })

    it('stays open on a click inside the panel', () => {
      mountPanel()
      dialog().click()
      expect(wrapper.emitted('update:show')).toBeUndefined()
    })

    it('ignores Escape while closed', () => {
      mountPanel({ show: false })
      pressEscape()
      expect(wrapper.emitted('update:show')).toBeUndefined()
    })

    it('closes on a route change', async () => {
      const router = createRouter({
        history: createMemoryHistory(),
        routes: ['/a', '/b'].map((path) => ({ path, component: { render: () => null } })),
      })
      router.push('/a')
      await router.isReady()
      mountPanel({}, { plugins: [router] })
      await router.push('/b')
      await flushPromises()
      expect(wrapper.emitted('update:show')).toEqual([[false]])
      expect(submitted()).toBeUndefined()
    })
  })

  describe('focus', () => {
    it('moves focus to the first field on open', async () => {
      mountPanel()
      await flushPromises()
      expect(document.activeElement.id).toBe('first')
    })

    it('keeps Tab and Shift+Tab inside the panel', async () => {
      mountPanel()
      await flushPromises()
      button('Save').focus()
      expect(pressTab().defaultPrevented).toBe(true)
      expect(document.activeElement).toBe(button('Close'))
      expect(pressTab(true).defaultPrevented).toBe(true)
      expect(document.activeElement).toBe(button('Save'))
    })

    it('returns focus to the opener on close', async () => {
      const opener = document.createElement('button')
      document.body.appendChild(opener)
      opener.focus()
      mountPanel({ show: false })
      await wrapper.setProps({ show: true })
      await flushPromises()
      expect(document.activeElement.id).toBe('first')

      await wrapper.setProps({ show: false })
      await flushPromises()
      expect(document.activeElement).toBe(opener)
      opener.remove()
    })

    it('returns focus to the opener when it unmounts while open', async () => {
      const opener = document.createElement('button')
      document.body.appendChild(opener)
      opener.focus()
      mountPanel()
      await flushPromises()
      wrapper.unmount()
      wrapper = null
      expect(document.activeElement).toBe(opener)
      opener.remove()
    })
  })
})
