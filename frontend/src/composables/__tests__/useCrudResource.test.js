import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import { createTestingPinia } from '@pinia/testing'
import { useCrudResource, apiErrorMessage } from '../useCrudResource.js'
import { useToastStore } from '../../stores/toast.js'

const mockConfirm = vi.fn()
vi.mock('../useConfirm.js', () => ({
  useConfirm: () => ({ confirm: mockConfirm }),
}))

// Mount a throwaway component so the composable runs inside a real setup()
// with an active Pinia; expose its return value and the toast store.
function setup() {
  let crud
  let toast
  const Comp = defineComponent({
    setup() {
      crud = useCrudResource()
      toast = useToastStore()
      return () => h('div')
    },
  })
  mount(Comp, { global: { plugins: [createTestingPinia({ createSpy: vi.fn, stubActions: false })] } })
  return { crud: () => crud, toast: () => toast }
}

describe('apiErrorMessage', () => {
  it('reads error_description from the backend {error, error_description} shape', () => {
    const e = { response: { data: { error: 'invalid_request', error_description: 'bad slug' } } }
    expect(apiErrorMessage(e, 'fallback')).toBe('bad slug')
  })

  it('falls back when no error_description is present (detail is ignored)', () => {
    const e = { response: { data: { detail: 'legacy detail' } } }
    expect(apiErrorMessage(e, 'fallback')).toBe('fallback')
  })
})

describe('useCrudResource.submit', () => {
  beforeEach(() => vi.clearAllMocks())

  it('runs the action, toasts success and returns the resolved data', async () => {
    const { crud, toast } = setup()
    const { ok, data } = await crud().submit(() => Promise.resolve({ id: 1 }), {
      success: 'Created',
    })
    expect(ok).toBe(true)
    expect(data).toEqual({ id: 1 })
    expect(toast().add).toHaveBeenCalledWith('success', 'Created')
  })

  it('toggles the shared saving flag around the action', async () => {
    const { crud } = setup()
    const states = []
    await crud().submit(() => {
      states.push(crud().saving.value)
      return Promise.resolve()
    })
    expect(states).toEqual([true])
    expect(crud().saving.value).toBe(false)
  })

  it('surfaces a backend error to a toast using error_description', async () => {
    const { crud, toast } = setup()
    const err = { response: { data: { error_description: 'server said no' } } }
    const { ok } = await crud().submit(() => Promise.reject(err), { error: 'Failed to save' })
    expect(ok).toBe(false)
    expect(toast().add).toHaveBeenCalledWith('error', 'server said no')
  })

  it('falls back to the provided error message when the body has no error_description', async () => {
    const { crud, toast } = setup()
    const { ok } = await crud().submit(() => Promise.reject({ response: { data: {} } }), {
      error: 'Failed to save',
    })
    expect(ok).toBe(false)
    expect(toast().add).toHaveBeenCalledWith('error', 'Failed to save')
  })

  it('lets onError consume the failure and suppress the default toast', async () => {
    const { crud, toast } = setup()
    const onError = vi.fn(() => true)
    await crud().submit(() => Promise.reject({ response: { data: {} } }), {
      error: 'Failed',
      onError,
    })
    expect(onError).toHaveBeenCalled()
    expect(toast().add).not.toHaveBeenCalled()
  })
})

describe('useCrudResource.remove', () => {
  beforeEach(() => vi.clearAllMocks())

  it('does nothing when the confirm dialog is declined', async () => {
    mockConfirm.mockResolvedValue(false)
    const { crud } = setup()
    const action = vi.fn()
    const result = await crud().remove(action, { confirm: { title: 'x' }, success: 'Deleted' })
    expect(result).toBe(false)
    expect(action).not.toHaveBeenCalled()
  })

  it('runs the delete and toasts success when confirmed', async () => {
    mockConfirm.mockResolvedValue(true)
    const { crud, toast } = setup()
    const action = vi.fn().mockResolvedValue()
    const result = await crud().remove(action, { confirm: { title: 'x' }, success: 'Deleted' })
    expect(result).toBe(true)
    expect(action).toHaveBeenCalled()
    expect(toast().add).toHaveBeenCalledWith('success', 'Deleted')
  })

  it('shows a fixed error message by default (no extraction)', async () => {
    mockConfirm.mockResolvedValue(true)
    const { crud, toast } = setup()
    const err = { response: { data: { error_description: 'in use' } } }
    await crud().remove(() => Promise.reject(err), { confirm: {}, error: 'Failed to delete' })
    expect(toast().add).toHaveBeenCalledWith('error', 'Failed to delete')
  })

  it('surfaces the backend error when extract is enabled', async () => {
    mockConfirm.mockResolvedValue(true)
    const { crud, toast } = setup()
    const err = { response: { data: { error_description: 'referenced elsewhere' } } }
    await crud().remove(() => Promise.reject(err), {
      confirm: {},
      error: 'Failed to delete',
      extract: true,
    })
    expect(toast().add).toHaveBeenCalledWith('error', 'referenced elsewhere')
  })
})
