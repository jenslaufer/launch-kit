import { ref } from 'vue'
import { useToastStore } from '../stores/toast.js'
import { useConfirm } from './useConfirm.js'

/**
 * Human-readable message for a failed API call. The Go backend answers errors
 * with a `{ error, error_description }` body, so read `error_description` and
 * fall back to `fallback` when nothing usable is present. (The frontend used to
 * read a `detail` key the backend never sends — always the fallback.)
 */
export function apiErrorMessage(e, fallback = 'Something went wrong') {
  return e?.response?.data?.error_description || fallback
}

/**
 * Shared boilerplate for the admin CRUD views. Wraps the create/update/delete
 * handler pattern that was copy-pasted across ~8 views: a busy flag, a mutation
 * wrapper that toasts success and surfaces backend errors, and a confirm-gated
 * delete. Mirrors the style of useTenantData / useConfirm.
 */
export function useCrudResource() {
  const toast = useToastStore()
  const { confirm } = useConfirm()
  const saving = ref(false)

  // Run a create/update mutation. Flips `busy` (or the shared `saving` ref),
  // toasts `success` on success, and on failure toasts the backend error (or
  // `error`). Pass `onError` to handle specific responses yourself — return a
  // truthy value to suppress the default toast. Resolves to
  // `{ ok: true, data }` or `{ ok: false, error }` so callers can decide
  // whether to close their modal / mutate their list.
  async function submit(action, { busy, success, error, onError } = {}) {
    const flag = busy || saving
    flag.value = true
    try {
      const data = await action()
      if (success) toast.add('success', success)
      return { ok: true, data }
    } catch (e) {
      if (!onError || !onError(e)) toast.add('error', apiErrorMessage(e, error))
      return { ok: false, error: e }
    } finally {
      flag.value = false
    }
  }

  // Confirm, then delete. Resolves to true only when the deletion ran and
  // succeeded. `extract` opts into surfacing the backend error message; by
  // default a fixed `error` string is shown (some views deliberately never
  // echo the server message on delete). `onError` can handle special responses.
  async function remove(action, { confirm: confirmOpts, success, error, extract = false, onError } = {}) {
    const ok = await confirm(confirmOpts)
    if (!ok) return false
    try {
      await action()
      if (success) toast.add('success', success)
      return true
    } catch (e) {
      if (!onError || !onError(e)) toast.add('error', extract ? apiErrorMessage(e, error) : error)
      return false
    }
  }

  return { saving, submit, remove, apiErrorMessage }
}
