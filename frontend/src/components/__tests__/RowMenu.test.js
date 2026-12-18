import { describe, it, expect, vi, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import RowMenu from '../RowMenu.vue'
import { testI18n } from '../../test/i18n.js'

let wrapper
let items

function mountMenu(props = {}, locale = 'en') {
  items = [
    { label: 'Edit', onSelect: vi.fn() },
    { label: 'Resend confirmation', onSelect: vi.fn() },
    { label: 'Delete', danger: true, onSelect: vi.fn() },
  ]
  wrapper = mount(RowMenu, {
    props: { label: 'Actions for anna@example.com', items, ...props },
    global: { plugins: [testI18n(locale)] },
    attachTo: document.body,
  })
  return wrapper
}

const button = () => wrapper.find('button[aria-haspopup="menu"]')
const menu = () => document.querySelector('[role="menu"]')
const menuItems = () => [...document.querySelectorAll('[role="menuitem"]')]
const key = async (el, k) => {
  el.dispatchEvent(new KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true }))
  await flushPromises()
}

async function open() {
  await button().trigger('click')
  await flushPromises()
}

describe('RowMenu', () => {
  afterEach(() => wrapper?.unmount())

  it('is a "More" button that announces a closed menu', () => {
    mountMenu()
    expect(button().attributes('aria-haspopup')).toBe('menu')
    expect(button().attributes('aria-expanded')).toBe('false')
    expect(button().attributes('aria-label')).toBe('Actions for anna@example.com')
    expect(menu()).toBeNull()
  })

  it('falls back to the translated word for "More" as its name', () => {
    mountMenu({ label: undefined }, 'de')
    expect(button().attributes('aria-label')).toBe('Mehr')
  })

  it('shows only below 48rem and on devices without hover', () => {
    const classes = mountMenu().classes()
    expect(classes).toContain('hidden')
    // Viewport below 48rem, a table box below 48rem (390 px frame), touch screens.
    expect(classes).toEqual(
      expect.arrayContaining(['max-md:inline-flex', '@max-3xl:inline-flex', '[@media(hover:none)]:inline-flex']),
    )
  })

  it('opens on click, lists the items and focuses the first', async () => {
    mountMenu()
    await open()
    expect(button().attributes('aria-expanded')).toBe('true')
    expect(button().attributes('aria-controls')).toBe(menu().id)
    expect(menuItems().map((i) => i.textContent.trim())).toEqual(['Edit', 'Resend confirmation', 'Delete'])
    expect(document.activeElement).toBe(menuItems()[0])
  })

  it('opens from the keyboard with ArrowDown on the button', async () => {
    mountMenu()
    await key(button().element, 'ArrowDown')
    expect(menu()).not.toBeNull()
    expect(document.activeElement).toBe(menuItems()[0])
  })

  it('moves with the arrow keys and wraps around, Home and End jump', async () => {
    mountMenu()
    await open()
    await key(document.activeElement, 'ArrowDown')
    expect(document.activeElement).toBe(menuItems()[1])
    await key(document.activeElement, 'ArrowDown')
    await key(document.activeElement, 'ArrowDown')
    expect(document.activeElement).toBe(menuItems()[0])
    await key(document.activeElement, 'ArrowUp')
    expect(document.activeElement).toBe(menuItems()[2])
    await key(document.activeElement, 'Home')
    expect(document.activeElement).toBe(menuItems()[0])
    await key(document.activeElement, 'End')
    expect(document.activeElement).toBe(menuItems()[2])
  })

  it('runs onSelect with Enter, closes and returns focus to the button', async () => {
    mountMenu()
    await open()
    await key(document.activeElement, 'ArrowDown')
    await key(document.activeElement, 'Enter')
    expect(items[1].onSelect).toHaveBeenCalledOnce()
    expect(items[0].onSelect).not.toHaveBeenCalled()
    expect(menu()).toBeNull()
    expect(document.activeElement).toBe(button().element)
  })

  it('runs onSelect on click', async () => {
    mountMenu()
    await open()
    menuItems()[2].click()
    await flushPromises()
    expect(items[2].onSelect).toHaveBeenCalledOnce()
    expect(menu()).toBeNull()
  })

  it('closes on Esc without running an item and returns focus to the button', async () => {
    mountMenu()
    await open()
    await key(document.activeElement, 'Escape')
    expect(menu()).toBeNull()
    expect(button().attributes('aria-expanded')).toBe('false')
    expect(document.activeElement).toBe(button().element)
    expect(items.every((i) => i.onSelect.mock.calls.length === 0)).toBe(true)
  })

  it('closes on Tab so focus moves on', async () => {
    mountMenu()
    await open()
    await key(document.activeElement, 'Tab')
    expect(menu()).toBeNull()
  })

  it('closes on a click outside', async () => {
    mountMenu()
    await open()
    document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    await flushPromises()
    expect(menu()).toBeNull()
  })

  it('stays open and follows its button when the page scrolls', async () => {
    mountMenu()
    await open()
    const rect = { top: 300, bottom: 344, right: 380, left: 336, width: 44, height: 44 }
    button().element.getBoundingClientRect = () => rect
    window.dispatchEvent(new Event('scroll'))
    await flushPromises()
    expect(menu()).not.toBeNull()
    expect(menu().style.top).toBe('348px')
  })

  it('opens above its button near the bottom of the screen', async () => {
    mountMenu()
    button().element.getBoundingClientRect = () => ({ top: window.innerHeight - 50, bottom: window.innerHeight - 6, right: 380 })
    await open()
    expect(menu().style.bottom).toBe('54px')
    expect(menu().style.top).toBe('')
  })

  it('toggles closed from the button', async () => {
    mountMenu()
    await open()
    await open()
    expect(menu()).toBeNull()
  })

  it('marks a danger item with the danger colour only', async () => {
    mountMenu()
    await open()
    const [edit, , remove] = menuItems()
    expect(remove.className).toContain('text-danger')
    expect(edit.className).not.toContain('text-danger')
  })

  it('escapes the table: the menu sits fixed on <body>, not inside the row', async () => {
    mountMenu()
    await open()
    expect(menu().parentElement).toBe(document.body)
    expect(menu().className).toContain('fixed')
    expect(wrapper.element.contains(menu())).toBe(false)
  })
})
