import { ref, onMounted, watch } from 'vue'
import { useTenantStore } from '../stores/tenant.js'

/**
 * Loads tenant-scoped data with last-wins semantics.
 *
 * Reloads on EVERY change of the active tenant slug. If the tenant is switched
 * while a load is in flight, the older request is abandoned: when it finally
 * resolves (or rejects) its result is ignored, so stale data from the previous
 * tenant can never render under the new one.
 *
 * @param {() => Promise<any>} loader fetches the data for the current tenant.
 * @param {object} [options]
 * @param {(result: any) => void} [options.apply] called with the result of the
 *        latest (non-stale) load. Assign your view's reactive state here.
 * @param {(error: any) => void} [options.onError] called when the latest load
 *        fails (stale failures are ignored).
 */
export function useTenantData(loader, { apply, onError } = {}) {
  const tenantStore = useTenantStore()
  const loading = ref(true)
  const error = ref('')
  let requestId = 0

  async function reload() {
    const id = ++requestId
    loading.value = true
    error.value = ''
    try {
      const result = await loader()
      if (id !== requestId) return // a newer load started -> drop this response
      if (apply) apply(result)
    } catch (e) {
      if (id !== requestId) return // stale failure -> ignore
      error.value = e?.response?.data?.error || e?.message || 'Failed to load'
      if (onError) onError(e)
    } finally {
      if (id === requestId) loading.value = false
    }
  }

  onMounted(reload)
  watch(() => tenantStore.currentSlug, reload)

  return { loading, error, reload }
}
