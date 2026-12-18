<script setup>
import { useId } from 'vue'
import { ExclamationCircleIcon } from '@heroicons/vue/20/solid'
import { fieldClasses } from './field.js'

// Multi-line counterpart to BaseInput. Replaces the hand-rolled textareas
// duplicated across the admin forms (description, redirect URIs, import,
// YAML, HTML body). `mono` switches to a monospace font; `resize` toggles
// between a fixed height ('none') and vertical resizing ('y').
defineProps({
  label: String,
  modelValue: String,
  rows: { type: [String, Number], default: 3 },
  placeholder: String,
  error: String,
  required: Boolean,
  disabled: Boolean,
  mono: Boolean,
  resize: { type: String, default: 'none' },
})

defineEmits(['update:modelValue'])

const inputId = useId()
const errorId = `${inputId}-error`
</script>

<template>
  <div class="flex flex-col gap-1">
    <label v-if="label" :for="inputId" class="mb-1 text-sm font-medium">
      {{ label }}<span v-if="required" class="ml-0.5 text-danger" aria-hidden="true">*</span>
    </label>
    <textarea
      :id="inputId"
      :value="modelValue"
      :rows="rows"
      :placeholder="placeholder"
      :required="required"
      :disabled="disabled"
      :aria-invalid="error ? 'true' : 'false'"
      :aria-describedby="error ? errorId : undefined"
      :class="[
        fieldClasses(error),
        'px-3.5 py-2.5 text-base',
        resize === 'y' ? 'resize-y' : 'resize-none',
        mono && 'font-mono',
      ]"
      @input="$emit('update:modelValue', $event.target.value)"
    ></textarea>
    <p v-if="error" :id="errorId" class="flex items-start gap-1.5 text-sm text-danger">
      <ExclamationCircleIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
      <span>{{ error }}</span>
    </p>
    <slot name="hint" />
  </div>
</template>
