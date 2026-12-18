// Keeps keyboard focus inside a dialog, menu or drawer while it is open.

const FOCUSABLE = [
  'a[href]',
  'button:not([disabled])',
  'input:not([disabled]):not([type="hidden"])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  '[tabindex]:not([tabindex="-1"])',
].join(',')

/** Elements inside `container` that Tab reaches, in document order. */
export function focusables(container) {
  return [...container.querySelectorAll(FOCUSABLE)].filter((el) => !el.closest('[hidden]'))
}

/** On Tab or Shift+Tab, wraps focus around the ends of `container`. Call from a keydown handler. */
export function trapTab(event, container) {
  if (event.key !== 'Tab' || !container) return
  const items = focusables(container)
  const active = document.activeElement
  const outside = !container.contains(active)
  if (!items.length) {
    event.preventDefault()
    return
  }
  const [first, last] = [items[0], items.at(-1)]
  if (event.shiftKey && (outside || active === first)) {
    event.preventDefault()
    last.focus()
  } else if (!event.shiftKey && (outside || active === last)) {
    event.preventDefault()
    first.focus()
  }
}
