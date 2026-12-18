<script setup>
import { ArrowPathIcon } from '@heroicons/vue/24/outline'

defineProps({
  variant: { type: String, default: 'primary' }, // primary | secondary | ghost | danger
  size: { type: String, default: 'md' }, // sm | md | lg (lg: 48 px, login)
  loading: Boolean,
  disabled: Boolean,
  type: { type: String, default: 'button' },
})

// in-data-[preview=…] lets the styleguide pin hover and focus.
const variantClasses = {
  primary:
    'border-transparent bg-primary text-on-primary enabled:hover:bg-primary-hover in-data-[preview=hover]:bg-primary-hover',
  secondary:
    'border-border-strong bg-surface text-text enabled:hover:bg-surface-subtle in-data-[preview=hover]:bg-surface-subtle',
  ghost:
    'border-transparent bg-transparent text-text enabled:hover:bg-surface-subtle in-data-[preview=hover]:bg-surface-subtle',
  danger:
    'border-transparent bg-danger text-on-danger enabled:hover:bg-[color-mix(in_srgb,var(--color-danger)_86%,var(--color-text))] in-data-[preview=hover]:bg-[color-mix(in_srgb,var(--color-danger)_86%,var(--color-text))]',
}

const sizeClasses = {
  sm: 'min-h-8 px-3 py-1 text-xs',
  md: 'min-h-10 px-4 py-1.5 text-sm',
  lg: 'min-h-12 px-5 py-2 text-base',
}
</script>

<template>
  <button
    :type="type"
    :disabled="disabled || loading"
    :aria-busy="loading ? 'true' : undefined"
    :class="[
      'inline-flex min-w-0 max-w-full items-center justify-center gap-2 rounded-(--radius) border text-center font-semibold leading-tight',
      'transition-[color,background-color,border-color,translate] duration-150 motion-reduce:transition-none enabled:active:translate-y-px',
      'outline-offset-2 outline-link focus-visible:outline-2 in-data-[preview=focus]:outline-2',
      sizeClasses[size],
      variantClasses[variant],
      loading ? 'cursor-progress' : 'disabled:cursor-not-allowed disabled:opacity-40',
    ]"
  >
    <ArrowPathIcon v-if="loading" class="size-4 shrink-0 animate-spin motion-reduce:animate-none" aria-hidden="true" />
    <span class="inline-flex min-w-0 items-center gap-2 wrap-break-word"><slot /></span>
  </button>
</template>
