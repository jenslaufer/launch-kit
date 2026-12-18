import { describe, it, expect, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import { createTestingPinia } from '@pinia/testing'
import { useTenantData } from '../useTenantData.js'
import { useTenantStore } from '../../stores/tenant.js'

function deferred() {
  let resolve
  let reject
  const promise = new Promise((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function mountWith(loader, opts) {
  let store
  let api
  const TestComp = defineComponent({
    setup() {
      store = useTenantStore()
      api = useTenantData(loader, opts)
      return () => h('div', api.loading.value ? 'loading' : 'ready')
    },
  })
  const wrapper = mount(TestComp, {
    global: { plugins: [createTestingPinia({ createSpy: vi.fn })] },
  })
  return { wrapper, store: () => store, api: () => api }
}

describe('useTenantData', () => {
  it('loads once on mount and applies the result', async () => {
    const loader = vi.fn().mockResolvedValue('A')
    const applied = []
    mountWith(loader, { apply: (r) => applied.push(r) })
    await flushPromises()

    expect(loader).toHaveBeenCalledTimes(1)
    expect(applied).toEqual(['A'])
  })

  it('reloads on EVERY currentSlug change even while a load is in flight', async () => {
    // Never-resolving loads keep `loading` true the whole time. The removed
    // `if (!loading) ...` guard would have dropped these reloads.
    const loader = vi.fn(() => new Promise(() => {}))
    const { store } = mountWith(loader, { apply: () => {} })
    await flushPromises()
    expect(loader).toHaveBeenCalledTimes(1)

    store().selectedSlug = 'b'
    await flushPromises()
    expect(loader).toHaveBeenCalledTimes(2)

    store().selectedSlug = 'c'
    await flushPromises()
    expect(loader).toHaveBeenCalledTimes(3)
  })

  it('ignores a stale in-flight response after a tenant switch (last-wins)', async () => {
    const dA = deferred()
    const dB = deferred()
    const loader = vi
      .fn()
      .mockReturnValueOnce(dA.promise)
      .mockReturnValueOnce(dB.promise)
    const applied = []
    const { store } = mountWith(loader, { apply: (r) => applied.push(r) })

    // First load (tenant A) is in flight.
    expect(loader).toHaveBeenCalledTimes(1)

    // Switch tenants mid-flight -> second load (tenant B) starts.
    store().selectedSlug = 'tenant-b'
    await flushPromises()
    expect(loader).toHaveBeenCalledTimes(2)

    // Fresh (B) resolves first, then the STALE (A) resolves afterwards.
    dB.resolve('B-data')
    await flushPromises()
    dA.resolve('A-data')
    await flushPromises()

    // Only the latest tenant's data is applied; the stale response is dropped.
    expect(applied).toEqual(['B-data'])
  })

  it('does not apply a stale response even when it resolves last and loading reflects latest', async () => {
    const dA = deferred()
    const dB = deferred()
    const loader = vi
      .fn()
      .mockReturnValueOnce(dA.promise)
      .mockReturnValueOnce(dB.promise)
    const applied = []
    const { wrapper, store } = mountWith(loader, { apply: (r) => applied.push(r) })

    store().selectedSlug = 'tenant-b'
    await flushPromises()

    dB.resolve('B')
    await flushPromises()
    // Latest finished -> no longer loading.
    expect(wrapper.text()).toBe('ready')

    // Stale resolving now must neither apply nor flip loading back.
    dA.resolve('A')
    await flushPromises()
    expect(applied).toEqual(['B'])
    expect(wrapper.text()).toBe('ready')
  })

  it('routes errors to onError and ignores stale errors', async () => {
    const dA = deferred()
    const dB = deferred()
    const loader = vi
      .fn()
      .mockReturnValueOnce(dA.promise)
      .mockReturnValueOnce(dB.promise)
    const onError = vi.fn()
    const apply = vi.fn()
    const { store } = mountWith(loader, { apply, onError })

    store().selectedSlug = 'tenant-b'
    await flushPromises()

    // Fresh load succeeds.
    dB.resolve('B')
    await flushPromises()
    // Stale load rejects afterwards -> must be ignored.
    dA.reject(new Error('stale failure'))
    await flushPromises()

    expect(apply).toHaveBeenCalledTimes(1)
    expect(apply).toHaveBeenCalledWith('B')
    expect(onError).not.toHaveBeenCalled()
  })

  it('surfaces a failed latest load: onError called, error set, loading cleared', async () => {
    const failure = new Error('boom')
    failure.response = { data: { error: 'tenant fetch failed' } }
    const loader = vi.fn().mockRejectedValue(failure)
    const onError = vi.fn()
    const apply = vi.fn()
    const { api } = mountWith(loader, { apply, onError })
    await flushPromises()

    expect(onError).toHaveBeenCalledTimes(1)
    expect(onError).toHaveBeenCalledWith(failure)
    expect(api().error.value).toBe('tenant fetch failed')
    expect(api().loading.value).toBe(false)
    expect(apply).not.toHaveBeenCalled()
  })
})
