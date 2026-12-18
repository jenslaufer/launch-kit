import { describe, it, expect, beforeEach, afterEach } from 'vitest'
import { focusables, trapTab } from '../focusTrap.js'

let box
let outside

function tab(shiftKey = false) {
  const event = new KeyboardEvent('keydown', { key: 'Tab', shiftKey, cancelable: true })
  trapTab(event, box)
  return event
}

describe('focusTrap', () => {
  beforeEach(() => {
    outside = document.createElement('button')
    box = document.createElement('div')
    box.innerHTML = `
      <button id="first">a</button>
      <button disabled>off</button>
      <input type="hidden" />
      <a>no href</a>
      <span tabindex="-1">skip</span>
      <div hidden><button>hidden</button></div>
      <input id="middle" />
      <a id="last" href="#x">b</a>`
    document.body.append(outside, box)
  })
  afterEach(() => {
    box.remove()
    outside.remove()
  })

  it('lists only elements that take focus by Tab', () => {
    expect(focusables(box).map((el) => el.id)).toEqual(['first', 'middle', 'last'])
  })

  it('wraps Tab from the last element to the first', () => {
    document.getElementById('last').focus()
    const event = tab()
    expect(event.defaultPrevented).toBe(true)
    expect(document.activeElement.id).toBe('first')
  })

  it('wraps Shift+Tab from the first element to the last', () => {
    document.getElementById('first').focus()
    const event = tab(true)
    expect(event.defaultPrevented).toBe(true)
    expect(document.activeElement.id).toBe('last')
  })

  it('leaves Tab between inner elements to the browser', () => {
    document.getElementById('first').focus()
    expect(tab().defaultPrevented).toBe(false)
    expect(document.activeElement.id).toBe('first')
  })

  it('pulls focus back in when it sits outside', () => {
    outside.focus()
    tab()
    expect(document.activeElement.id).toBe('first')
    outside.focus()
    tab(true)
    expect(document.activeElement.id).toBe('last')
  })

  it('holds focus when the container has nothing to focus', () => {
    box.innerHTML = '<p>text only</p>'
    expect(tab().defaultPrevented).toBe(true)
  })

  it('ignores other keys and a missing container', () => {
    document.getElementById('last').focus()
    const enter = new KeyboardEvent('keydown', { key: 'Enter', cancelable: true })
    trapTab(enter, box)
    expect(enter.defaultPrevented).toBe(false)
    const event = new KeyboardEvent('keydown', { key: 'Tab', cancelable: true })
    trapTab(event, null)
    expect(event.defaultPrevented).toBe(false)
  })
})
