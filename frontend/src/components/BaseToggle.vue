<script setup>
defineProps({
  label: String,
  modelValue: Boolean,
  disabled: Boolean,
})

defineEmits(['update:modelValue'])
</script>

<template>
  <label :class="['inline-flex min-h-10 items-center gap-3', disabled ? 'cursor-not-allowed opacity-50' : 'cursor-pointer']">
    <span class="relative inline-flex shrink-0 items-center">
      <input
        type="checkbox"
        class="peer sr-only"
        :checked="modelValue"
        :aria-label="label"
        :disabled="disabled"
        @change="$emit('update:modelValue', $event.target.checked)"
      />
      <!-- in-data-[preview=focus] lets the styleguide pin the focus ring. -->
      <span
        aria-hidden="true"
        class="block h-5 w-9 rounded-full bg-border-strong outline-offset-2 outline-link transition-colors duration-150 motion-reduce:transition-none peer-checked:bg-primary peer-focus-visible:outline-2 in-data-[preview=focus]:outline-2 after:absolute after:left-0.5 after:top-0.5 after:size-4 after:rounded-full after:bg-surface after:transition-transform after:duration-150 after:content-[''] motion-reduce:after:transition-none peer-checked:after:translate-x-4"
      ></span>
    </span>
    <span class="text-sm">{{ label }}</span>
  </label>
</template>
