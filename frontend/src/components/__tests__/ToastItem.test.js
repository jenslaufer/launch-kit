import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import ToastItem from '../ToastItem.vue'
import { testI18n } from '../../test/i18n.js'

function mountToast(toastProps, locale = 'en') {
  return mount(ToastItem, {
    props: { toast: toastProps },
    global: { plugins: [createTestingPinia(), testI18n(locale)] },
  })
}

describe('ToastItem', () => {
  it('renders the message', () => {
    const wrapper = mountToast({ id: 1, type: 'success', message: 'All good!' })
    expect(wrapper.text()).toContain('All good!')
  })

  it('shows a success as an icon plus text in a polite status region', () => {
    const wrapper = mountToast({ id: 1, type: 'success', message: 'Mail saved' })
    expect(wrapper.attributes('role')).toBe('status')
    const icon = wrapper.find('svg')
    expect(icon.attributes('aria-hidden')).toBe('true')
    expect(icon.classes()).toContain('text-success')
    expect(wrapper.find('p').text()).toBe('Mail saved')
  })

  it('shows an error as an icon plus text in an alert region', () => {
    const wrapper = mountToast({ id: 2, type: 'error', message: 'Delete failed' })
    expect(wrapper.attributes('role')).toBe('alert')
    const icon = wrapper.find('svg')
    expect(icon.classes()).toContain('text-danger')
    expect(wrapper.find('p').text()).toBe('Delete failed')
  })

  it('treats an unknown type as an error', () => {
    const wrapper = mountToast({ id: 3, type: 'weird', message: 'Hm' })
    expect(wrapper.attributes('role')).toBe('alert')
  })

  it('sits on the surface with a hairline: colour marks only the icon', () => {
    for (const type of ['success', 'error']) {
      const classes = mountToast({ id: 1, type, message: 'x' }).classes()
      expect(classes).toEqual(expect.arrayContaining(['bg-surface', 'border-border', 'shadow-overlay', 'text-text']))
      expect(classes.filter((c) => /green|red|success|danger/.test(c))).toEqual([])
    }
  })

  it('wraps a long message instead of widening the toast', () => {
    const wrapper = mountToast({ id: 1, type: 'error', message: 'x'.repeat(200) })
    expect(wrapper.find('p').classes()).toEqual(expect.arrayContaining(['min-w-0', 'wrap-break-word']))
  })

  it('close button calls store.remove with toast id', async () => {
    const wrapper = mountToast({ id: 42, type: 'success', message: 'Bye' })
    const { useToastStore } = await import('../../stores/toast.js')
    const store = useToastStore()

    await wrapper.find('button[aria-label="Dismiss"]').trigger('click')

    expect(store.remove).toHaveBeenCalledWith(42)
  })

  it('translates the close button', () => {
    const wrapper = mountToast({ id: 1, type: 'success', message: 'x' }, 'de')
    expect(wrapper.find('button[aria-label="Hinweis schließen"]').exists()).toBe(true)
  })
})
