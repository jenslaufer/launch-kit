<script setup>
import { useId } from 'vue'
import { ChevronDownIcon, ExclamationCircleIcon } from '@heroicons/vue/20/solid'
import { fieldClasses } from './field.js'

// Select counterpart to BaseInput. Options are provided via the default slot
// so callers keep full control over <option> rendering. Replaces the
// hand-rolled <select> controls in the admin forms.
defineProps({
  label: String,
  modelValue: [String, Number],
  error: String,
  required: Boolean,
  disabled: Boolean,
})

const emit = defineEmits(['update:modelValue', 'change'])

const inputId = useId()
const errorId = `${inputId}-error`

function onChange(e) {
  emit('update:modelValue', e.target.value)
  emit('change', e)
}
</script>

<template>
  <div class="flex flex-col gap-1">
    <label v-if="label" :for="inputId" class="mb-1 text-sm font-medium">
      {{ label }}<span v-if="required" class="ml-0.5 text-danger" aria-hidden="true">*</span>
    </label>
    <div class="relative">
      <select
        :id="inputId"
        :value="modelValue"
        :required="required"
        :disabled="disabled"
        :aria-invalid="error ? 'true' : 'false'"
        :aria-describedby="error ? errorId : undefined"
        :class="[fieldClasses(error), 'min-h-11 cursor-pointer appearance-none py-2 pl-3.5 pr-10 text-base']"
        @change="onChange"
      >
        <slot />
      </select>
      <ChevronDownIcon class="pointer-events-none absolute right-3 top-1/2 size-5 -translate-y-1/2 text-muted" aria-hidden="true" />
    </div>
    <p v-if="error" :id="errorId" class="flex items-start gap-1.5 text-sm text-danger">
      <ExclamationCircleIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
      <span>{{ error }}</span>
    </p>
  </div>
</template>
