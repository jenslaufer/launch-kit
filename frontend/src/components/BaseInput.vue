<script setup>
import { computed, useId, useTemplateRef } from 'vue'
import { ExclamationCircleIcon } from '@heroicons/vue/20/solid'
import { fieldClasses } from './field.js'

const props = defineProps({
  label: String,
  modelValue: String,
  type: { type: String, default: 'text' },
  placeholder: String,
  error: String,
  hint: String,
  size: { type: String, default: 'md' }, // md: 44 px; lg: 48 px (login)
  required: Boolean,
  disabled: Boolean,
  mono: Boolean, // slugs, keys, codes
  autocomplete: String,
})

defineEmits(['update:modelValue'])

const input = useTemplateRef('input')
defineExpose({ focus: () => input.value?.focus() })

const inputId = useId()
const errorId = `${inputId}-error`
const hintId = `${inputId}-hint`
const describedBy = computed(
  () => [props.hint && hintId, props.error && errorId].filter(Boolean).join(' ') || undefined,
)
</script>

<template>
  <div class="flex flex-col gap-1">
    <label v-if="label" :for="inputId" :class="[size === 'lg' ? 'text-base' : 'text-sm', 'mb-1 font-medium']">
      {{ label }}<span v-if="required" class="ml-0.5 text-danger" aria-hidden="true">*</span>
    </label>
    <input
      :id="inputId"
      ref="input"
      :type="type"
      :value="modelValue"
      :placeholder="placeholder"
      :autocomplete="autocomplete"
      :required="required"
      :disabled="disabled"
      :aria-invalid="error ? 'true' : 'false'"
      :aria-describedby="describedBy"
      :class="[
        fieldClasses(error),
        size === 'lg' ? 'min-h-12 px-4 py-3' : 'min-h-11 px-3.5 py-2',
        'text-base',
        mono && 'font-mono',
      ]"
      @input="$emit('update:modelValue', $event.target.value)"
    />
    <p v-if="hint" :id="hintId" class="text-sm text-muted">{{ hint }}</p>
    <p v-if="error" :id="errorId" class="flex items-start gap-1.5 text-sm text-danger">
      <ExclamationCircleIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
      <span>{{ error }}</span>
    </p>
  </div>
</template>
