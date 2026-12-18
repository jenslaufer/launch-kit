<!-- A short name in a table cell, e.g. a segment. Long names truncate; pass
     title="…" so the full name stays reachable. -->
<template>
  <span
    class="inline-block max-w-full truncate rounded-full border border-border bg-surface-subtle px-2 py-px align-middle text-xs text-text"
  >
    <slot />
  </span>
</template>
