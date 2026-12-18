import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount, flushPromises } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import { useDetailPage } from '../useDetailPage.js'
import { useTenantStore } from '../../stores/tenant.js'

// A reactive route, so the page sees an id change in place.
const { route, push } = await vi.hoisted(async () => {
  const { reactive } = await import('vue')
  return { route: reactive({}), push: vi.fn() }
})
vi.mock('vue-router', async (importOriginal) => ({
  ...(await importOriginal()),
  useRoute: () => route,
  useRouter: () => ({ push }),
}))

const notFound = (status) => ({ response: { status, data: { error: 'not_found' } } })

let wrapper
let page
const fetch = vi.fn()
const apply = vi.fn()
const onError = vi.fn()

function setRoute(id) {
  for (const key of Object.keys(route)) delete route[key]
  Object.assign(route, id ? { path: `/things/${id}`, params: { id } } : { path: '/things/new', params: {} })
}

async function open(id) {
  setRoute(id)
  const Page = defineComponent({
    setup() {
      page = useDetailPage({ listPath: '/things', fetch, apply, onError })
      return () => h('p', page.state.value)
    },
  })
  wrapper = mount(Page, {
    global: { plugins: [createTestingPinia({ createSpy: vi.fn, initialState: { tenant: { selectedSlug: 'acme' } } })] },
  })
  await flushPromises()
  return page
}

function deferred() {
  let resolve
  let reject
  const promise = new Promise((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

describe('useDetailPage', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    fetch.mockImplementation((id) => Promise.resolve(id ? { id } : null))
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
  })

  it('loads the record of the route id and applies it', async () => {
    await open('t-1')
    expect(fetch).toHaveBeenCalledWith('t-1')
    expect(apply).toHaveBeenCalledWith({ id: 't-1' })
    expect(page.state.value).toBe('ready')
    expect(page.id.value).toBe('t-1')
    expect(page.isNew.value).toBe(false)
  })

  it('on /new calls fetch without an id and is ready', async () => {
    await open()
    expect(fetch).toHaveBeenCalledWith(undefined)
    expect(apply).toHaveBeenCalledWith(null)
    expect(page.isNew.value).toBe(true)
    expect(page.state.value).toBe('ready')
  })

  it('is loading until the record arrives', async () => {
    fetch.mockReturnValue(new Promise(() => {}))
    await open('t-1')
    expect(page.state.value).toBe('loading')
    expect(apply).not.toHaveBeenCalled()
  })

  it.each([404, 400])('an unknown id (%i) is not found, without an error callback', async (status) => {
    fetch.mockRejectedValue(notFound(status))
    await open('nope')
    expect(page.state.value).toBe('notFound')
    expect(onError).not.toHaveBeenCalled()
    expect(apply).not.toHaveBeenCalled()
  })

  it('another failure is an error and calls onError; load() retries', async () => {
    const failure = { response: { status: 500 } }
    fetch.mockRejectedValueOnce(failure)
    await open('t-1')
    expect(page.state.value).toBe('error')
    expect(onError).toHaveBeenCalledWith(failure)

    await page.load()
    expect(page.state.value).toBe('ready')
    expect(apply).toHaveBeenCalledWith({ id: 't-1' })
  })

  it('a failure without a response is an error, not not-found', async () => {
    fetch.mockRejectedValueOnce(new Error('network'))
    await open('t-1')
    expect(page.state.value).toBe('error')
  })

  it('loads the next record when the id in the route changes, and drops the older answer', async () => {
    const first = deferred()
    fetch.mockReturnValueOnce(first.promise)
    await open('t-1')
    route.params = { id: 't-2' }
    route.path = '/things/t-2'
    await flushPromises()
    expect(fetch).toHaveBeenLastCalledWith('t-2')
    first.resolve({ id: 't-1' })
    await flushPromises()
    expect(apply).toHaveBeenCalledTimes(1)
    expect(apply).toHaveBeenCalledWith({ id: 't-2' })
  })

  it('drops a late failure of an older request', async () => {
    const first = deferred()
    fetch.mockReturnValueOnce(first.promise)
    await open('t-1')
    route.params = { id: 't-2' }
    route.path = '/things/t-2'
    await flushPromises()
    first.reject({ response: { status: 500 } })
    await flushPromises()
    expect(page.state.value).toBe('ready')
    expect(onError).not.toHaveBeenCalled()
  })

  it('loads nothing when the route leaves for the list', async () => {
    await open('t-1')
    Object.assign(route, { path: '/things', params: {} })
    await flushPromises()
    expect(fetch).toHaveBeenCalledTimes(1)
  })

  describe('switching tenant', () => {
    it('returns to the list and marks the page as left', async () => {
      await open('t-1')
      useTenantStore().selectedSlug = 'other'
      await flushPromises()
      expect(push).toHaveBeenCalledWith('/things')
      expect(page.state.value).toBe('left')
      expect(page.left.value).toBe(true)
    })

    it('never applies a record that answers after the switch', async () => {
      const pending = deferred()
      fetch.mockReturnValue(pending.promise)
      await open('t-1')
      useTenantStore().selectedSlug = 'other'
      await flushPromises()
      pending.resolve({ id: 't-1' })
      await flushPromises()
      expect(apply).not.toHaveBeenCalled()
      expect(page.state.value).toBe('left')
    })

    it('ignores a failure that answers after the switch', async () => {
      const pending = deferred()
      fetch.mockReturnValue(pending.promise)
      await open('t-1')
      useTenantStore().selectedSlug = 'other'
      await flushPromises()
      pending.reject({ response: { status: 500 } })
      await flushPromises()
      expect(onError).not.toHaveBeenCalled()
      expect(page.state.value).toBe('left')
    })

    it('load() does nothing once the page is left', async () => {
      await open('t-1')
      useTenantStore().selectedSlug = 'other'
      await flushPromises()
      await page.load()
      expect(fetch).toHaveBeenCalledTimes(1)
      expect(page.state.value).toBe('left')
    })
  })

  it('counts as left after unmount, so a late answer is dropped', async () => {
    const pending = deferred()
    fetch.mockReturnValue(pending.promise)
    await open('t-1')
    wrapper.unmount()
    wrapper = null
    pending.resolve({ id: 't-1' })
    await flushPromises()
    expect(apply).not.toHaveBeenCalled()
    expect(page.left.value).toBe(true)
  })
})
