<script setup>
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Bars3Icon } from '@heroicons/vue/24/outline'
import { useTenantStore } from '../stores/tenant.js'

// Phone only (< 48rem): menu button, brand and tenant. On wider screens the
// sidebar is always visible and each page shows its own title.
defineProps({ open: Boolean })
defineEmits(['toggle-sidebar'])

const { t } = useI18n()
const tenantStore = useTenantStore()

const menuButton = ref(null)
defineExpose({ focusMenu: () => menuButton.value?.focus() })
</script>

<template>
  <header class="sticky top-0 z-30 flex h-14 shrink-0 items-center gap-2 border-b border-border bg-bg pr-3 pl-1 md:hidden">
    <button
      ref="menuButton"
      type="button"
      :aria-label="t('shell.openNav')"
      :aria-expanded="open ? 'true' : 'false'"
      aria-controls="app-sidebar"
      class="grid size-11 shrink-0 place-items-center rounded-(--radius) text-text transition-colors duration-150 hover:bg-surface focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary motion-reduce:transition-none"
      @click="$emit('toggle-sidebar')"
    >
      <Bars3Icon class="size-6" aria-hidden="true" />
    </button>
    <img src="/favicon.svg" alt="" class="size-6 shrink-0" />
    <span class="shrink-0 font-semibold tracking-tight">{{ t('shell.brand') }}</span>
    <span
      v-if="tenantStore.currentSlug"
      data-testid="topbar-tenant"
      class="min-w-0 truncate text-sm text-muted"
      :title="tenantStore.currentSlug"
    >/ {{ tenantStore.currentSlug }}</span>
  </header>
</template>
