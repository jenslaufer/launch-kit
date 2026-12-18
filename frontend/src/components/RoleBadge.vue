<script setup>
import StatusBadge from './StatusBadge.vue'

// A role is not a status, so it stays neutral: colour carries status only.
defineProps({ role: String })
</script>

<template>
  <StatusBadge tone="neutral">{{ role }}</StatusBadge>
</template>
