import { describe, it, expect, vi, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import ToastContainer from '../ToastContainer.vue'
import { useToastStore } from '../../stores/toast.js'
import { testI18n } from '../../test/i18n.js'

describe('ToastContainer', () => {
  let wrapper
  afterEach(() => {
    wrapper?.unmount()
    vi.useRealTimers()
  })

  function mountContainer() {
    const pinia = createPinia()
    setActivePinia(pinia)
    wrapper = mount(ToastContainer, { attachTo: document.body, global: { plugins: [pinia, testI18n()] } })
    return useToastStore()
  }

  const stack = () => document.querySelector('[data-toasts]')

  it('stacks every toast of the store, newest last', async () => {
    const store = mountContainer()
    store.add('success', 'Mail saved')
    store.add('error', 'Delete failed')
    await flushPromises()
    const toasts = [...stack().querySelectorAll('[role]')]
    expect(toasts.map((t) => t.getAttribute('role'))).toEqual(['status', 'alert'])
    expect(toasts.map((t) => t.textContent.trim())).toEqual(['Mail saved', 'Delete failed'])
  })

  it('drops a toast when the store removes it', async () => {
    vi.useFakeTimers()
    const store = mountContainer()
    store.add('success', 'Mail saved')
    await flushPromises()
    vi.advanceTimersByTime(4000)
    await flushPromises()
    expect(store.toasts).toEqual([])
  })

  it('sits bottom right on wide screens and spans the width on phones, without blocking clicks', () => {
    mountContainer()
    const classes = stack().className
    for (const c of ['fixed', 'bottom-6', 'right-6', 'max-md:inset-x-4', 'pointer-events-none']) {
      expect(classes).toContain(c)
    }
  })
})
