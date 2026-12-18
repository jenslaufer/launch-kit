import { ref, computed, onMounted, onBeforeUnmount, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useTenantStore } from '../stores/tenant.js'

/**
 * Lifecycle of a routed record page that serves both `<list>/new` and
 * `<list>/:id` (mail editor, campaign page, flow page).
 *
 * - Loads on mount and whenever the route id changes while the route stays
 *   under `listPath` (the router may reuse the instance between /new and an
 *   id; leaving for the list changes the id too and must load nothing).
 * - A 404, or the 400 the backend answers for an id that is not a UUID, is
 *   `notFound`; any other failure is `error` and calls `onError`.
 * - The tenant switcher stays clickable on a full page. Switching marks the
 *   page `left` and returns to the list, so the form is gone and nothing is
 *   saved into the other tenant. Unmounting marks it `left` as well.
 * - Once left, or once a newer load started, a late answer is dropped.
 *
 * @param {object} options
 * @param {string} options.listPath e.g. '/flows'
 * @param {(id: string | undefined) => any} options.fetch loads the record;
 *        called with `undefined` on `<list>/new`.
 * @param {(data: any) => void} options.apply receives the latest answer.
 * @param {(error: any) => void} [options.onError] a failure other than not-found.
 */
export function useDetailPage({ listPath, fetch, apply, onError }) {
  const route = useRoute()
  const router = useRouter()
  const tenantStore = useTenantStore()

  const id = computed(() => route.params.id)
  const isNew = computed(() => !id.value)
  const state = ref('loading') // loading | ready | notFound | error | left
  const left = computed(() => state.value === 'left')
  let requestId = 0

  async function load() {
    if (left.value) return
    const request = ++requestId
    state.value = 'loading'
    try {
      const data = await fetch(id.value)
      if (left.value || request !== requestId) return
      apply(data)
      state.value = 'ready'
    } catch (e) {
      if (left.value || request !== requestId) return
      if ([400, 404].includes(e?.response?.status)) {
        state.value = 'notFound'
      } else {
        state.value = 'error'
        onError?.(e)
      }
    }
  }

  const leave = () => {
    state.value = 'left'
  }

  onMounted(load)
  watch(id, () => route.path.startsWith(`${listPath}/`) && load())
  onBeforeUnmount(leave)
  watch(
    () => tenantStore.currentSlug,
    () => {
      leave()
      router.push(listPath)
    },
  )

  return { id, isNew, state, left, load }
}
