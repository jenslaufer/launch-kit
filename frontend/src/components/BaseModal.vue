<script setup>
import { nextTick, onMounted, onUnmounted, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { XMarkIcon } from '@heroicons/vue/24/outline'
import { focusables, trapTab } from './focusTrap.js'

// Dialog for short actions that are not a record (spec, "Dialogs that stay").
// `persistent`: Esc and the scrim do not close it, only its own buttons do
// (one-time secrets). Focus moves in on open, stays in, and returns on close.
const props = defineProps({
  show: Boolean,
  title: String,
  persistent: Boolean,
})
const emit = defineEmits(['update:show'])

const { t } = useI18n()
const titleId = useId()
const panel = ref(null)
const body = ref(null)

let opener = null

function close() {
  emit('update:show', false)
}

function dismiss() {
  if (!props.persistent) close()
}

function onKeydown(e) {
  if (!props.show) return
  if (e.key === 'Escape') dismiss()
  else trapTab(e, panel.value)
}

function restoreFocus() {
  if (opener?.isConnected) opener.focus()
  opener = null
}

watch(
  () => props.show,
  async (show) => {
    if (!show) return restoreFocus()
    opener = document.activeElement
    await nextTick()
    const target = (body.value && focusables(body.value)[0]) || panel.value
    target?.focus()
  },
  { immediate: true },
)

onMounted(() => window.addEventListener('keydown', onKeydown))
onUnmounted(() => {
  window.removeEventListener('keydown', onKeydown)
  if (props.show) restoreFocus()
})
</script>

<template>
  <Teleport to="body">
    <Transition name="modal">
      <div
        v-if="show"
        class="fixed inset-0 z-50 grid place-items-center overflow-y-auto bg-scrim p-4"
        @click.self="dismiss"
      >
        <div
          ref="panel"
          role="dialog"
          aria-modal="true"
          :aria-labelledby="titleId"
          tabindex="-1"
          class="modal-panel w-full max-w-[30rem] rounded-(--radius) bg-surface p-8 text-text shadow-overlay outline-none max-md:p-6"
        >
          <div class="flex items-start justify-between gap-4">
            <h2 :id="titleId" class="min-w-0 text-xl leading-snug font-semibold tracking-tight wrap-break-word">
              {{ title }}
            </h2>
            <button
              v-if="!persistent"
              type="button"
              :aria-label="t('common.close')"
              class="-my-2.5 -mr-2.5 grid size-11 shrink-0 place-items-center rounded-(--radius) text-muted transition-colors duration-150 hover:bg-surface-subtle hover:text-text focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link motion-reduce:transition-none"
              @click="close"
            >
              <XMarkIcon class="size-5" aria-hidden="true" />
            </button>
          </div>
          <div ref="body" class="mt-4">
            <slot />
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
.modal-enter-active .modal-panel,
.modal-leave-active .modal-panel {
  transition: transform 0.2s cubic-bezier(0.32, 0.72, 0, 1);
}
.modal-enter-from .modal-panel {
  transform: translateY(0.5rem) scale(0.98);
}
@media (prefers-reduced-motion: reduce) {
  .modal-enter-active,
  .modal-leave-active,
  .modal-enter-active .modal-panel,
  .modal-leave-active .modal-panel {
    transition: none;
  }
}
</style>
