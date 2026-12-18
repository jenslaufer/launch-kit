import { describe, it, expect } from 'vitest'
import { mount, RouterLinkStub } from '@vue/test-utils'
import DetailPageState from '../DetailPageState.vue'
import EmptyState from '../EmptyState.vue'
import LoadError from '../LoadError.vue'

const TEXTS = {
  notFoundTitle: 'This mail does not exist',
  notFoundText: 'It may have been deleted.',
  backTo: '/mails',
  backLabel: 'Back to mails',
  errorText: 'The mail could not be loaded.',
}

function mountState(state) {
  return mount(DetailPageState, {
    props: { state, ...TEXTS },
    global: { stubs: { RouterLink: RouterLinkStub } },
  })
}

describe('DetailPageState', () => {
  it('shows a loading line as a status while the record loads', () => {
    const wrapper = mountState('loading')
    const status = wrapper.find('[role="status"]')
    expect(status.text()).toBe('Loading…')
    expect(status.classes()).toEqual(expect.arrayContaining(['border-t', 'border-text', 'text-muted']))
    expect(wrapper.findComponent(EmptyState).exists()).toBe(false)
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
  })

  it('shows the not-found state with the view’s title, text and back link', () => {
    const wrapper = mountState('notFound')
    const empty = wrapper.findComponent(EmptyState)
    expect(empty.props()).toEqual({ title: TEXTS.notFoundTitle, text: TEXTS.notFoundText })
    const link = empty.findComponent(RouterLinkStub)
    expect(link.props('to')).toBe('/mails')
    expect(link.text()).toBe('Back to mails')
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
  })

  it('shows the load error with a retry that it passes on', async () => {
    const wrapper = mountState('error')
    const error = wrapper.findComponent(LoadError)
    expect(error.props('text')).toBe(TEXTS.errorText)
    expect(wrapper.findComponent(EmptyState).exists()).toBe(false)
    await error.find('button').trigger('click')
    expect(wrapper.emitted('retry')).toHaveLength(1)
  })

  it('renders nothing once the record is ready', () => {
    const wrapper = mountState('ready')
    expect(wrapper.text()).toBe('')
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    expect(wrapper.findComponent(EmptyState).exists()).toBe(false)
  })
})
