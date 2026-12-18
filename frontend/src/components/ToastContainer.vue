<script setup>
import { useToastStore } from '../stores/toast.js'
import ToastItem from './ToastItem.vue'

const store = useToastStore()
</script>

<template>
  <Teleport to="body">
    <div
      data-toasts
      class="pointer-events-none fixed right-6 bottom-6 z-[60] grid w-[min(24rem,calc(100%-2rem))] gap-2 max-md:inset-x-4 max-md:bottom-4 max-md:w-auto"
    >
      <TransitionGroup name="toast">
        <ToastItem v-for="t in store.toasts" :key="t.id" :toast="t" />
      </TransitionGroup>
    </div>
  </Teleport>
</template>

<style scoped>
.toast-enter-active,
.toast-leave-active {
  transition:
    opacity 0.2s ease,
    transform 0.2s cubic-bezier(0.2, 0, 0, 1);
}
.toast-enter-from,
.toast-leave-to {
  opacity: 0;
  transform: translateY(0.5rem);
}
@media (prefers-reduced-motion: reduce) {
  .toast-enter-active,
  .toast-leave-active {
    transition: none;
  }
}
</style>
