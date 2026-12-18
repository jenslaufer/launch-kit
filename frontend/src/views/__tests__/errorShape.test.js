import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createTestingPinia } from '@pinia/testing'
import SegmentsView from '../SegmentsView.vue'
import { useToastStore } from '../../stores/toast.js'

// Pins the bug fix in issue #307: the views used to read `data.detail`, a key
// the Go backend never sends, so every API error fell back to the generic
// message. The real error body is { error, error_description } — these tests
// prove the description now reaches the toast and that `detail` is dead.

vi.mock('../../api/segments.js', () => ({
  listSegments: vi.fn(),
  getSegment: vi.fn(),
  createSegment: vi.fn(),
  updateSegment: vi.fn(),
  deleteSegment: vi.fn(),
  removeContactFromSegment: vi.fn(),
}))

vi.mock('../../composables/useConfirm.js', () => ({
  useConfirm: () => ({ confirm: vi.fn().mockResolvedValue(true) }),
}))

vi.mock('vue-router', async (importOriginal) => ({
  ...(await importOriginal()),
  useRoute: () => ({ meta: { titleKey: 'nav.segments' } }),
}))

import { listSegments, createSegment } from '../../api/segments.js'

const attachTo = document.createElement('div')
document.body.appendChild(attachTo)

async function openCreateAndSubmit() {
  const wrapper = mount(SegmentsView, {
    attachTo,
    global: { plugins: [createTestingPinia({ createSpy: vi.fn, stubActions: false })] },
  })
  await flushPromises()
  const newBtn = wrapper.findAll('button').find((b) => b.text().includes('New Segment'))
  await newBtn.trigger('click')
  document.querySelector('form').dispatchEvent(new Event('submit'))
  await flushPromises()
  return wrapper
}

describe('API error shape (issue #307)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    listSegments.mockResolvedValue([])
  })

  it('surfaces error_description from a 400 response to the toast', async () => {
    createSegment.mockRejectedValue({
      response: { status: 400, data: { error: 'invalid_request', error_description: 'name is too long' } },
    })
    const wrapper = await openCreateAndSubmit()
    const toast = useToastStore()
    expect(toast.toasts.some((t) => t.type === 'error' && t.message === 'name is too long')).toBe(true)
    wrapper.unmount()
  })

  it('ignores a legacy `detail` key and shows the fallback message', async () => {
    createSegment.mockRejectedValue({
      response: { status: 400, data: { detail: 'name is too long' } },
    })
    const wrapper = await openCreateAndSubmit()
    const toast = useToastStore()
    expect(toast.toasts.some((t) => t.message === 'name is too long')).toBe(false)
    expect(toast.toasts.some((t) => t.type === 'error' && t.message === 'Failed to create segment')).toBe(true)
    wrapper.unmount()
  })
})
