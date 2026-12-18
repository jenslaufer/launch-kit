<script setup>
import { nextTick, onMounted, onUnmounted, ref, useId, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { useConfirm } from '../composables/useConfirm.js'
import { trapTab } from './focusTrap.js'
import BaseButton from './BaseButton.vue'

// The destructive (or otherwise final) confirm behind useConfirm(). Esc and
// Cancel resolve false; focus starts on Cancel and returns to the opener.
const { visible, title, description, confirmLabel, cancelLabel, variant, onConfirm, onCancel, cancelPending } =
  useConfirm()
const { t } = useI18n()
const ids = { title: useId(), text: useId() }
const panel = ref(null)
const cancel = ref(null)
let opener = null

// A dialog left open across navigation (or teardown) would orphan its caller's
// promise. Resolve it as false instead.
const route = useRoute()
watch(() => route.fullPath, () => cancelPending())

watch(visible, async (open) => {
  if (!open) {
    if (opener?.isConnected) opener.focus()
    opener = null
    return
  }
  opener = document.activeElement
  await nextTick()
  cancel.value?.$el.focus()
})

function onKeydown(e) {
  if (!visible.value) return
  if (e.key === 'Escape') onCancel()
  else trapTab(e, panel.value)
}
onMounted(() => window.addEventListener('keydown', onKeydown))
onUnmounted(() => {
  window.removeEventListener('keydown', onKeydown)
  cancelPending()
})
</script>

<template>
  <Teleport to="body">
    <Transition name="modal">
      <div v-if="visible" class="fixed inset-0 z-50 grid place-items-center overflow-y-auto bg-scrim p-4">
        <div
          ref="panel"
          role="alertdialog"
          aria-modal="true"
          :aria-labelledby="ids.title"
          :aria-describedby="description ? ids.text : undefined"
          class="w-full max-w-[30rem] rounded-(--radius) bg-surface p-8 text-text shadow-overlay max-md:p-6"
        >
          <h2 :id="ids.title" class="text-xl leading-snug font-semibold tracking-tight wrap-break-word">
            {{ title || t('confirm.title') }}
          </h2>
          <p v-if="description" :id="ids.text" class="mt-3 text-muted wrap-break-word">{{ description }}</p>
          <div class="mt-8 flex justify-end gap-2 max-md:flex-col-reverse">
            <BaseButton ref="cancel" variant="secondary" @click="onCancel">{{ cancelLabel || t('common.cancel') }}</BaseButton>
            <BaseButton :variant="variant" @click="onConfirm">{{ confirmLabel || t('common.delete') }}</BaseButton>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.modal-enter-active,
.modal-leave-active {
  transition: opacity 0.2s ease;
}
.modal-enter-from,
.modal-leave-to {
  opacity: 0;
}
@media (prefers-reduced-motion: reduce) {
  .modal-enter-active,
  .modal-leave-active {
    transition: none;
  }
}
</style>
