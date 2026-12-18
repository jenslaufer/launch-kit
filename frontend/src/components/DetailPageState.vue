<script setup>
// What a routed detail page shows before its record is ready: a loading line,
// a not-found state with a link back to the list, or the load error with a
// retry. Any other state ('ready', 'left') renders nothing. Texts and the back
// target come from the view.
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import EmptyState from './EmptyState.vue'
import LoadError from './LoadError.vue'

defineProps({
  state: { type: String, required: true }, // loading | notFound | error, else nothing
  notFoundTitle: { type: String, required: true },
  notFoundText: { type: String, required: true },
  backTo: { type: String, required: true },
  backLabel: { type: String, required: true },
  errorText: { type: String, required: true },
})
defineEmits(['retry'])

const { t } = useI18n()
</script>

<template>
  <p v-if="state === 'loading'" role="status" class="border-t border-text py-6 text-muted">{{ t('common.loading') }}</p>

  <div v-else-if="state === 'notFound'" class="border-t border-text">
    <EmptyState :title="notFoundTitle" :text="notFoundText">
      <template #action>
        <RouterLink
          :to="backTo"
          class="inline-flex min-h-10 items-center rounded-(--radius) border border-border-strong bg-surface px-4 text-sm font-semibold hover:bg-surface-subtle focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link"
        >
          {{ backLabel }}
        </RouterLink>
      </template>
    </EmptyState>
  </div>

  <LoadError v-else-if="state === 'error'" :text="errorText" @retry="$emit('retry')" />
</template>
