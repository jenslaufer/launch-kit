import { ref } from 'vue'

const visible = ref(false)
const title = ref('')
const description = ref('')
const confirmLabel = ref('')
const cancelLabel = ref('')
const variant = ref('danger')
let resolvePromise = null

// Settle any pending confirm exactly once, then clear the slot.
function settle(value) {
  if (resolvePromise) {
    const resolve = resolvePromise
    resolvePromise = null
    resolve(value)
  }
}

export function useConfirm() {
  function confirm(opts) {
    // A confirm opened while another is still pending would otherwise orphan the
    // first promise forever. Resolve it as false before taking over the slot.
    settle(false)
    // An empty title or label leaves the translated default to ConfirmDialog.
    title.value = opts.title || ''
    description.value = opts.description || ''
    confirmLabel.value = opts.confirmLabel || ''
    cancelLabel.value = opts.cancelLabel || ''
    variant.value = opts.variant || 'danger'
    visible.value = true
    return new Promise((resolve) => {
      resolvePromise = resolve
    })
  }

  function onConfirm() {
    visible.value = false
    settle(true)
  }

  function onCancel() {
    visible.value = false
    settle(false)
  }

  // Close and resolve (as false) any open confirm — used on unmount / route change
  // so a navigated-away dialog never leaves its caller awaiting.
  function cancelPending() {
    if (!resolvePromise) return
    visible.value = false
    settle(false)
  }

  return {
    visible,
    title,
    description,
    confirmLabel,
    cancelLabel,
    variant,
    confirm,
    onConfirm,
    onCancel,
    cancelPending,
  }
}
