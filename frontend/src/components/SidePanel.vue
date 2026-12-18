<script setup>
import { inject, nextTick, onMounted, onUnmounted, ref, useId, watch } from 'vue'
import { routeLocationKey } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { XMarkIcon } from '@heroicons/vue/24/outline'
import BaseButton from './BaseButton.vue'
import { focusables, trapTab } from './focusTrap.js'

// Create/edit form for a simple record (spec, "SidePanel"). It slides in from
// the right over a scrim, so the list stays in view; below 48rem it fills the
// screen. The panel owns the <form> and emits `submit`; the fields go in the
// default slot, a secondary action (e.g. delete) in `footer-start`. Esc, the scrim,
// the close and cancel buttons and a route change close it without `submit`.
// Focus moves to the first field, stays inside and returns to the opener.
const props = defineProps({
  show: Boolean,
  title: String,
  submitLabel: String,
  cancelLabel: String, // defaults to common.cancel
  busy: Boolean,
})
const emit = defineEmits(['update:show', 'submit'])

const { t } = useI18n()
const titleId = useId()
const panel = ref(null)
const body = ref(null)
// Optional, so the panel also works outside a router (unit tests).
const route = inject(routeLocationKey, null)

let opener = null

function close() {
  if (props.show) emit('update:show', false)
}

function onKeydown(e) {
  if (!props.show) return
  if (e.key === 'Escape') close()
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

watch(() => route?.fullPath, close)

onMounted(() => window.addEventListener('keydown', onKeydown))
onUnmounted(() => {
  window.removeEventListener('keydown', onKeydown)
  if (props.show) restoreFocus()
})
</script>

<template>
  <Teleport to="body">
    <Transition name="side-panel">
      <div v-if="show" class="fixed inset-0 z-50 bg-scrim" @click.self="close">
        <div
          ref="panel"
          role="dialog"
          aria-modal="true"
          :aria-labelledby="titleId"
          tabindex="-1"
          class="side-panel fixed inset-y-0 right-0 flex w-full flex-col bg-surface text-text shadow-overlay outline-none md:max-w-md md:border-l md:border-border"
        >
          <div class="flex items-start gap-4 border-b border-border py-3 pr-3 pl-6 max-md:pl-4">
            <h2 :id="titleId" class="min-w-0 flex-1 py-2 text-xl leading-snug font-semibold tracking-tight wrap-break-word">
              {{ title }}
            </h2>
            <button
              type="button"
              :aria-label="t('common.close')"
              class="grid size-11 shrink-0 place-items-center rounded-(--radius) text-muted transition-colors duration-150 hover:bg-surface-subtle hover:text-text focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link motion-reduce:transition-none"
              @click="close"
            >
              <XMarkIcon class="size-5" aria-hidden="true" />
            </button>
          </div>
          <form class="flex min-h-0 flex-1 flex-col" @submit.prevent="emit('submit')">
            <div ref="body" class="grid flex-1 content-start gap-5 overflow-y-auto overscroll-contain p-6 max-md:p-4">
              <slot />
            </div>
            <div
              class="flex flex-wrap items-center gap-2 border-t border-border px-6 pt-4 pb-[max(1rem,env(safe-area-inset-bottom))] max-md:px-4"
            >
              <slot name="footer-start" />
              <div class="ml-auto flex gap-2 max-md:w-full max-md:*:min-h-11 max-md:*:flex-1">
                <BaseButton variant="secondary" :disabled="busy" @click="close">
                  {{ cancelLabel || t('common.cancel') }}
                </BaseButton>
                <BaseButton type="submit" :loading="busy">{{ submitLabel }}</BaseButton>
              </div>
            </div>
          </form>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.side-panel-enter-active,
.side-panel-leave-active {
  transition: opacity 0.24s ease;
}
.side-panel-enter-from,
.side-panel-leave-to {
  opacity: 0;
}
.side-panel-enter-active .side-panel,
.side-panel-leave-active .side-panel {
  transition: transform 0.28s cubic-bezier(0.32, 0.72, 0, 1);
}
.side-panel-enter-from .side-panel,
.side-panel-leave-to .side-panel {
  transform: translateX(100%);
}
@media (prefers-reduced-motion: reduce) {
  .side-panel-enter-active,
  .side-panel-leave-active,
  .side-panel-enter-active .side-panel,
  .side-panel-leave-active .side-panel {
    transition: none;
  }
}
</style>
