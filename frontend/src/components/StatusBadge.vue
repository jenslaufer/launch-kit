<script setup>
// Status as a dot plus a word, never colour alone.
defineProps({
  tone: {
    type: String,
    default: 'neutral',
    validator: (t) => ['success', 'warning', 'danger', 'neutral'].includes(t),
  },
})

const dotClasses = {
  success: 'bg-current text-success',
  warning: 'bg-current text-warning',
  danger: 'bg-current text-danger',
  neutral: 'ring-[1.5px] ring-current ring-inset',
}
</script>

<template>
  <span
    :data-tone="tone"
    :class="['inline-flex items-center gap-2 whitespace-nowrap text-sm', tone === 'neutral' && 'text-muted']"
  >
    <span data-dot aria-hidden="true" :class="['size-2 shrink-0 rounded-full', dotClasses[tone]]"></span>
    <slot />
  </span>
</template>
