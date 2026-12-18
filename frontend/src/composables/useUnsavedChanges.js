import { computed, onBeforeUnmount, onMounted, ref, toValue } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { useConfirm } from './useConfirm.js'
import { useAuthStore } from '../stores/auth.js'

/**
 * Asks before a page drops unsaved form changes.
 *
 * - Leaving by route (link, Cancel, browser Back) while dirty opens the
 *   ConfirmDialog; "stay" cancels the navigation.
 * - A tab reload or close while dirty triggers the browser's own prompt.
 * - The form is dirty when its JSON differs from the state taken by
 *   `markClean()` (call it after loading and after a successful save).
 * - An inactive page (read-only, or left on a tenant switch) never asks.
 * - A signed-out admin is never asked on a route change: logout and the 401
 *   handler clear the token first, and "stay" would keep tenant data on screen.
 *
 * @param {() => any} current returns the form state to compare.
 * @param {object} [options]
 * @param {() => boolean} [options.active] whether the form can be edited.
 */
export function useUnsavedChanges(current, { active = () => true } = {}) {
  const { t } = useI18n()
  const { confirm } = useConfirm()
  const auth = useAuthStore()
  const snapshot = () => JSON.stringify(toValue(current))
  const saved = ref(snapshot())
  const dirty = computed(() => toValue(active) && snapshot() !== saved.value)

  const markClean = () => {
    saved.value = snapshot()
  }

  onBeforeRouteLeave(
    () =>
      !dirty.value ||
      !auth.token ||
      confirm({
        title: t('unsaved.title'),
        description: t('unsaved.text'),
        confirmLabel: t('unsaved.leave'),
        cancelLabel: t('unsaved.stay'),
      }),
  )

  function onBeforeUnload(event) {
    if (!dirty.value) return
    event.preventDefault()
    event.returnValue = '' // older browsers show the prompt only with this set
  }
  onMounted(() => window.addEventListener('beforeunload', onBeforeUnload))
  onBeforeUnmount(() => window.removeEventListener('beforeunload', onBeforeUnload))

  return { dirty, markClean }
}
