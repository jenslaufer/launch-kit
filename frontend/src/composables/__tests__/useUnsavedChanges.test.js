import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h, ref } from 'vue'
import { mount, flushPromises } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import { useUnsavedChanges } from '../useUnsavedChanges.js'
import { useConfirm } from '../useConfirm.js'
import { testI18n } from '../../test/i18n.js'

// The route-leave guard the page registers, captured so a test can run it.
const { guards } = vi.hoisted(() => ({ guards: [] }))
vi.mock('vue-router', async (importOriginal) => ({
  ...(await importOriginal()),
  onBeforeRouteLeave: (guard) => guards.push(guard),
}))

let wrapper
let page
const form = ref({ text: '' })
const active = ref(true)

function open({ locale, token = 'signed-in' } = {}) {
  const Page = defineComponent({
    setup() {
      page = useUnsavedChanges(() => form.value, { active: () => active.value })
      return () => h('p', String(page.dirty.value))
    },
  })
  const pinia = createTestingPinia({ createSpy: vi.fn, initialState: { auth: { token } } })
  wrapper = mount(Page, { global: { plugins: [pinia, ...(locale ? [testI18n(locale)] : [])] } })
}

const leave = () => guards.at(-1)()
const unload = () => {
  const event = new Event('beforeunload', { cancelable: true })
  window.dispatchEvent(event)
  return event
}

describe('useUnsavedChanges', () => {
  const confirm = useConfirm()

  beforeEach(() => {
    guards.length = 0
    form.value = { text: '' }
    active.value = true
    open()
  })

  afterEach(() => {
    confirm.cancelPending()
    wrapper?.unmount()
    wrapper = null
  })

  it('is clean while the form equals its loaded state', () => {
    expect(page.dirty.value).toBe(false)
  })

  it('an untouched form leaves without a question', async () => {
    expect(await leave()).toBe(true)
    expect(confirm.visible.value).toBe(false)
  })

  it('a changed form asks before leaving; "stay" keeps the page', async () => {
    form.value.text = 'Hello'
    expect(page.dirty.value).toBe(true)
    const answer = leave()
    expect(confirm.visible.value).toBe(true)
    confirm.onCancel()
    expect(await answer).toBe(false)
    expect(form.value.text).toBe('Hello')
  })

  it('"leave" lets the navigation through', async () => {
    form.value.text = 'Hello'
    const answer = leave()
    confirm.onConfirm()
    expect(await answer).toBe(true)
  })

  it('words the question as unsaved changes, with stay and leave buttons', () => {
    form.value.text = 'Hello'
    leave()
    expect(confirm.title.value).toBe('Discard unsaved changes?')
    expect(confirm.description.value).toBe('Your changes on this page are not saved yet. They are lost when you leave.')
    expect(confirm.confirmLabel.value).toBe('Leave without saving')
    expect(confirm.cancelLabel.value).toBe('Keep editing')
  })

  it('speaks German', () => {
    wrapper.unmount()
    open({ locale: 'de' })
    form.value.text = 'Hallo'
    leave()
    expect(confirm.title.value).toBe('Ungespeicherte Änderungen verwerfen?')
    expect(confirm.confirmLabel.value).toBe('Ohne Speichern verlassen')
    expect(confirm.cancelLabel.value).toBe('Weiter bearbeiten')
  })

  // Logout and the 401 handler clear the token, then go to /login. Asking
  // there could keep a signed-out admin on a page full of tenant data.
  it('a signed-out admin leaves a changed form without a question', async () => {
    wrapper.unmount()
    open({ token: '' })
    form.value.text = 'Hello'
    expect(await leave()).toBe(true)
    expect(confirm.visible.value).toBe(false)
  })

  it('a form changed back to its loaded state is clean again', () => {
    form.value.text = 'Hello'
    form.value.text = ''
    expect(page.dirty.value).toBe(false)
  })

  it('markClean() takes the current form as the saved state (after a successful save)', async () => {
    form.value.text = 'Hello'
    page.markClean()
    expect(page.dirty.value).toBe(false)
    expect(await leave()).toBe(true)
  })

  it('an inactive page (read-only, or left on a tenant switch) never asks', async () => {
    form.value.text = 'Hello'
    active.value = false
    expect(page.dirty.value).toBe(false)
    expect(await leave()).toBe(true)
    expect(confirm.visible.value).toBe(false)
    expect(unload().defaultPrevented).toBe(false)
  })

  it('a changed form asks the browser on reload or close', () => {
    form.value.text = 'Hello'
    const event = unload()
    expect(event.defaultPrevented).toBe(true)
  })

  it('a clean form lets the tab reload without the browser prompt', () => {
    expect(unload().defaultPrevented).toBe(false)
  })

  it('removes the beforeunload listener on unmount', () => {
    form.value.text = 'Hello'
    wrapper.unmount()
    wrapper = null
    expect(unload().defaultPrevented).toBe(false)
  })

  it('notices a change deep inside the form', () => {
    form.value = { list: ['a'] }
    page.markClean()
    form.value.list.push('b')
    expect(page.dirty.value).toBe(true)
  })
})
