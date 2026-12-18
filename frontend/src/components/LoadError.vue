<script setup>
// The alert after a failed load: what failed, and a button that loads again.
// Each view passes its own text; the retry label is shared.
import { useI18n } from 'vue-i18n'
import { ExclamationTriangleIcon } from '@heroicons/vue/24/outline'

defineProps({
  text: { type: String, required: true },
})
defineEmits(['retry'])

const { t } = useI18n()
</script>

<template>
  <p
    role="alert"
    class="flex flex-wrap items-center gap-x-4 gap-y-2 rounded-(--radius) border border-danger/35 bg-danger/8 px-4 py-3 text-sm text-danger"
  >
    <span class="inline-flex items-center gap-2">
      <ExclamationTriangleIcon class="size-4 shrink-0" aria-hidden="true" />{{ text }}
    </span>
    <button
      type="button"
      class="min-h-11 underline underline-offset-2 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link md:min-h-0"
      @click="$emit('retry')"
    >
      {{ t('common.retry') }}
    </button>
  </p>
</template>
