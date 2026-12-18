<script setup>
import { computed, nextTick, onUnmounted, ref, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import { EllipsisHorizontalIcon } from '@heroicons/vue/24/outline'

// The "More" button for row actions where hover cannot reveal them: below
// 48rem (viewport or table box) and on touch screens. The menu sits fixed on
// <body>, so no table or scroll box clips it, and follows its button when the
// page scrolls.
const props = defineProps({
  label: String, // accessible name, e.g. "Actions for anna@example.com"
  items: { type: Array, default: () => [] }, // [{ label, icon?, danger?, onSelect }]
})

const { t } = useI18n()
const menuId = useId()
const open = ref(false)
const button = ref(null)
const menu = ref(null)
const position = ref({})
const name = computed(() => props.label || t('common.more'))

const entries = () => [...(menu.value?.querySelectorAll('[role="menuitem"]') ?? [])]

/** Below the button, right-aligned; above it when the screen runs out. */
function place() {
  const box = button.value.getBoundingClientRect()
  const below = box.bottom + 4
  const up = window.innerHeight - below < 48 * props.items.length + 16
  position.value = {
    right: `${Math.max(8, window.innerWidth - box.right)}px`,
    ...(up ? { bottom: `${window.innerHeight - box.top + 4}px` } : { top: `${below}px` }),
  }
}

async function show() {
  place()
  open.value = true
  window.addEventListener('pointerdown', onOutside, true)
  window.addEventListener('resize', place)
  window.addEventListener('scroll', place, true)
  await nextTick()
  entries()[0]?.focus()
}

function hide({ refocus = false } = {}) {
  if (!open.value) return
  open.value = false
  window.removeEventListener('pointerdown', onOutside, true)
  window.removeEventListener('resize', place)
  window.removeEventListener('scroll', place, true)
  if (refocus) button.value?.focus()
}
onUnmounted(() => hide())

function onOutside(event) {
  if (!menu.value?.contains(event.target) && !button.value?.contains(event.target)) hide()
}

function toggle() {
  if (open.value) hide({ refocus: true })
  else show()
}

function onButtonKey(event) {
  if (event.key === 'ArrowDown' && !open.value) {
    event.preventDefault()
    show()
  }
}

function run(item) {
  hide({ refocus: true })
  item.onSelect?.()
}

function onMenuKey(event) {
  const list = entries()
  const i = list.indexOf(document.activeElement)
  const moves = { ArrowDown: i + 1, ArrowUp: i - 1, Home: 0, End: list.length - 1 }
  if (event.key in moves) {
    event.preventDefault()
    list.at(moves[event.key] % list.length)?.focus()
  } else if (event.key === 'Enter' || event.key === ' ') {
    event.preventDefault()
    if (i >= 0) run(props.items[i])
  } else if (event.key === 'Escape') {
    event.preventDefault()
    hide({ refocus: true })
  } else if (event.key === 'Tab') {
    hide()
  }
}
</script>

<template>
  <div class="hidden max-md:inline-flex @max-3xl:inline-flex [@media(hover:none)]:inline-flex">
    <button
      ref="button"
      type="button"
      :aria-label="name"
      :title="name"
      aria-haspopup="menu"
      :aria-expanded="open ? 'true' : 'false'"
      :aria-controls="open ? menuId : undefined"
      class="grid size-11 place-items-center rounded-(--radius) text-muted transition-colors duration-150 hover:bg-surface-subtle hover:text-text focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link motion-reduce:transition-none"
      @click="toggle"
      @keydown="onButtonKey"
    >
      <EllipsisHorizontalIcon class="size-5" aria-hidden="true" />
    </button>
    <Teleport to="body">
      <div
        v-if="open"
        :id="menuId"
        ref="menu"
        role="menu"
        :aria-label="name"
        :style="position"
        class="fixed z-50 grid max-w-[calc(100vw-1rem)] min-w-48 gap-px rounded-(--radius) border border-border bg-surface p-1 text-text shadow-overlay"
        @keydown="onMenuKey"
      >
        <button
          v-for="(item, i) in items"
          :key="i"
          type="button"
          role="menuitem"
          tabindex="-1"
          :class="[
            'flex min-h-11 w-full items-center gap-3 rounded-md px-3 text-left text-sm md:min-h-10',
            'transition-colors duration-150 hover:bg-bg focus-visible:bg-bg focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-link motion-reduce:transition-none',
            item.danger ? 'text-danger' : 'text-text',
          ]"
          @click="run(item)"
        >
          <component :is="item.icon" v-if="item.icon" class="size-4 shrink-0" aria-hidden="true" />
          <span class="min-w-0 wrap-break-word">{{ item.label }}</span>
        </button>
      </div>
    </Teleport>
  </div>
</template>
