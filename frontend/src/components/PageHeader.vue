<script setup>
// Page title, one muted context line and the page's actions.
defineProps({
  title: String,
  context: String,
})
</script>

<template>
  <header class="mb-6 flex flex-wrap items-end justify-between gap-x-8 gap-y-4 md:mb-10">
    <div class="min-w-0 max-w-full">
      <h1 class="text-2xl leading-tight font-semibold tracking-tight text-balance break-words md:text-[1.75rem]">
        {{ title }}
      </h1>
      <p v-if="context" class="mt-2 max-w-2xl text-muted">{{ context }}</p>
    </div>
    <div v-if="$slots.actions" data-actions class="flex flex-wrap gap-2 max-md:w-full max-md:*:flex-1">
      <slot name="actions" />
    </div>
  </header>
</template>
