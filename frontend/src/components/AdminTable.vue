<script setup>
import EmptyState from './EmptyState.vue'

// Shared list table: hairline-ruled header, loading skeleton and empty state.
// Views pass their columns and render the data rows through the default slot.
//
// `columns` is an array of `{ label, skeleton }`. `label` is the header text
// (empty string for the trailing actions column). `skeleton` is the Tailwind
// width class for that column's loading bar (omit it to render an empty cell).
//
// Phone-row contract: a view marks its cells data-phone="title" | "meta" |
// "actions". Below 48rem of the table's width, such a row becomes a two-line
// item (title with the actions at its right, the meta cells below) and its
// unmarked cells are hidden. Rows without any mark keep the view's own classes
// and scroll sideways, as before. The rules live in the <style> block below.
defineProps({
  columns: { type: Array, required: true },
  loading: Boolean,
  empty: Boolean,
  emptyText: { type: String, default: '' },
  skeletonRows: { type: Number, default: 3 },
  // Most tables clip and scroll sideways on narrow screens; the users table
  // keeps overflow visible so its role dropdown can escape the table.
  overflowHidden: { type: Boolean, default: true },
})
</script>

<template>
  <div :class="['@container', overflowHidden && 'overflow-hidden']">
    <div :class="overflowHidden && 'overflow-x-auto'">
      <table class="lk-table w-full text-sm">
        <thead>
          <tr class="border-b border-text">
            <th
              v-for="(col, i) in columns"
              :key="i"
              scope="col"
              class="px-4 pt-2 pb-3 text-left text-xs font-semibold tracking-wider whitespace-nowrap text-muted uppercase"
            >
              {{ col.label }}
            </th>
          </tr>
        </thead>
        <tbody>
          <template v-if="loading">
            <tr v-for="i in skeletonRows" :key="`sk-${i}`" class="border-b border-border">
              <td v-for="(col, j) in columns" :key="j" class="h-15 px-4">
                <div
                  v-if="col.skeleton"
                  :class="['h-2.5 animate-pulse rounded-sm bg-border motion-reduce:animate-none', col.skeleton]"
                ></div>
              </td>
            </tr>
          </template>

          <tr v-else-if="empty">
            <td :colspan="columns.length" class="px-4">
              <EmptyState :title="emptyText" />
            </td>
          </tr>

          <slot v-else />
        </tbody>
      </table>
    </div>
  </div>
</template>

<style>
/* Rows whose cells carry data-phone are drawn by the table. Plain CSS on the
   tokens: the rows come from the views' slot, out of reach of a scoped style. */
.lk-table tr:has(> [data-phone]) > td {
  height: 3.75rem;
  padding: 0 1rem;
  border-bottom: 1px solid var(--color-border);
  vertical-align: middle;
}
.lk-table tr:has(> [data-phone]) > [data-phone="actions"] {
  width: 1%;
  white-space: nowrap;
  text-align: right;
}
@media (hover: hover) {
  .lk-table tr:has(> [data-phone]):hover {
    background: var(--color-surface);
  }
}

@container (width < 48rem) {
  .lk-table:has([data-phone]),
  .lk-table:has([data-phone]) > tbody {
    display: block;
  }
  .lk-table:has([data-phone]) > thead {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
  }
  .lk-table:has([data-phone]) > tbody {
    border-top: 1px solid var(--color-text);
  }
  /* Line 1: title and actions. ::after breaks the line. Line 2: meta cells. */
  .lk-table tr:has(> [data-phone]) {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.125rem 0.75rem;
    padding: 0.75rem 0;
    border-bottom: 1px solid var(--color-border);
  }
  .lk-table tr:has(> [data-phone])::after {
    content: "";
    order: 3;
    flex-basis: 100%;
  }
  .lk-table tr:has(> [data-phone]) > td {
    display: block;
    height: auto;
    padding: 0;
    border: 0;
  }
  .lk-table tr:has(> [data-phone]) > [data-phone="title"] {
    order: 1;
    flex: 1 1 0;
    min-width: 0;
    overflow-wrap: anywhere;
    font-size: 0.9375rem;
  }
  .lk-table tr:has(> [data-phone]) > [data-phone="actions"] {
    order: 2;
    width: auto;
    margin-left: auto;
  }
  .lk-table tr:has(> [data-phone]) > [data-phone="meta"] {
    order: 4;
    min-width: 0;
    overflow-wrap: anywhere;
  }
  .lk-table tr:has(> [data-phone]) > [data-phone="meta"] ~ [data-phone="meta"]::before {
    content: "· ";
  }
  .lk-table tr:has(> [data-phone]) > td:not([data-phone]) {
    display: none;
  }
}
</style>
