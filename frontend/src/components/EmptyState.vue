<script setup>
// What a list shows before it has records: a headline, one sentence and the
// action that fills it.
defineProps({
  title: String,
  text: String,
})
</script>

<template>
  <div class="grid max-w-2xl justify-items-start gap-2 py-12 text-left max-md:py-8">
    <h2 class="text-xl leading-snug font-semibold tracking-tight wrap-break-word">{{ title }}</h2>
    <p v-if="text" class="text-muted">{{ text }}</p>
    <div v-if="$slots.action" data-action class="mt-4 flex flex-wrap gap-2">
      <slot name="action" />
    </div>
  </div>
</template>
