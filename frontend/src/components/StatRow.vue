<script setup>
import { useI18n } from 'vue-i18n'

// Numbers set in type, divided by hairlines. One column per
// item; below 48rem of its own width, two columns.
defineProps({
  items: { type: Array, default: () => [] }, // [{ label, value }]
})

const { n } = useI18n()
const format = (value) => (typeof value === 'number' ? n(value) : value)
</script>

<template>
  <div class="@container">
    <dl class="grid grid-cols-2 border-t border-b border-t-text border-b-border @3xl:grid-flow-col @3xl:auto-cols-fr">
      <div
        v-for="(item, i) in items"
        :key="i"
        :class="[
          'min-w-0 border-border px-6 pt-5 pb-6 @3xl:border-l @3xl:first:border-l-0 @3xl:first:pl-0',
          '@max-3xl:p-4 @max-3xl:odd:pl-0 @max-3xl:even:border-l @max-3xl:nth-[n+3]:border-t',
        ]"
      >
        <dt class="text-sm font-medium wrap-break-word">{{ item.label }}</dt>
        <dd class="mt-3 text-[2.5rem] leading-none font-semibold tracking-tight tabular-nums @max-3xl:mt-2 @max-3xl:text-[1.75rem]">
          {{ format(item.value) }}
        </dd>
      </div>
    </dl>
  </div>
</template>
