<script setup>
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { CheckCircleIcon, ExclamationCircleIcon, XMarkIcon } from '@heroicons/vue/24/outline'
import { useToastStore } from '../stores/toast.js'

// One notice: icon plus text on the surface; colour marks only the icon.
// A success is a polite status, anything else an alert.
const props = defineProps({
  toast: Object,
})

const { t } = useI18n()
const store = useToastStore()
const success = computed(() => props.toast.type === 'success')
</script>

<template>
  <div
    :role="success ? 'status' : 'alert'"
    class="pointer-events-auto grid grid-cols-[auto_minmax(0,1fr)_auto] items-start gap-3 rounded-(--radius) border border-border bg-surface py-4 pr-3 pl-4 text-sm leading-snug text-text shadow-overlay"
  >
    <CheckCircleIcon v-if="success" class="size-5 text-success" aria-hidden="true" />
    <ExclamationCircleIcon v-else class="size-5 text-danger" aria-hidden="true" />
    <p class="min-w-0 self-center wrap-break-word">{{ toast.message }}</p>
    <button
      type="button"
      :aria-label="t('toast.dismiss')"
      class="-my-1.5 grid size-8 place-items-center rounded-(--radius) text-muted transition-colors duration-150 hover:bg-surface-subtle hover:text-text focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link motion-reduce:transition-none"
      @click="store.remove(toast.id)"
    >
      <XMarkIcon class="size-4" aria-hidden="true" />
    </button>
  </div>
</template>
