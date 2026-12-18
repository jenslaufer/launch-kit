<script setup>
import { ref, reactive, computed, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { PencilSquareIcon, EnvelopeIcon, TrashIcon } from '@heroicons/vue/24/outline'
import css from '../style.css?raw'
import { applyTheme, getThemeChoice } from '../theme.js'
import BaseButton from '../components/BaseButton.vue'
import BaseInput from '../components/BaseInput.vue'
import BaseSelect from '../components/BaseSelect.vue'
import BaseTextarea from '../components/BaseTextarea.vue'
import BaseToggle from '../components/BaseToggle.vue'
import StatusBadge from '../components/StatusBadge.vue'
import RoleBadge from '../components/RoleBadge.vue'
import Chip from '../components/Chip.vue'
import PageHeader from '../components/PageHeader.vue'
import AdminTable from '../components/AdminTable.vue'
import RowMenu from '../components/RowMenu.vue'
import EmptyState from '../components/EmptyState.vue'
import LoadError from '../components/LoadError.vue'
import DetailPageState from '../components/DetailPageState.vue'
import StatRow from '../components/StatRow.vue'
import BaseModal from '../components/BaseModal.vue'
import SidePanel from '../components/SidePanel.vue'
import ToastItem from '../components/ToastItem.vue'
import { useToastStore } from '../stores/toast.js'
import { useConfirm } from '../composables/useConfirm.js'

// Living reference of the design system (spec, "Styleguide page"). Static
// sample data only; platform admins reach it at /styleguide.
const { t, locale } = useI18n()

// Token values come straight from style.css, so the table cannot drift.
// The dark values sit on :root[data-theme="dark"], which a wrapper element
// cannot pick up; the dark column therefore paints its own values inline.
const source = css.replace(/\/\*[\s\S]*?\*\//g, '')
const declarations = (block) =>
  Object.fromEntries(
    [...(source.match(block)?.[1] ?? '').matchAll(/(--[\w-]+)\s*:\s*([^;]+);/g)].map(([, name, value]) => [
      name,
      value.replace(/\s+/g, ' ').trim(),
    ]),
  )
const LIGHT = { ...declarations(/@theme\s*\{([^}]*)\}/), ...declarations(/:root\s*\{([^}]*)\}/) }
const DARK = { ...LIGHT, ...declarations(/:root\[data-theme="dark"\]\s*\{([^}]*)\}/) }
const THEMES = [LIGHT, DARK]

/** `var(--x)` replaced by the theme's own value, so a swatch shows that theme. */
const resolve = (theme, value) => value.replace(/var\((--[\w-]+)\)/g, (ref, name) => theme[name] ?? ref)

function swatch(name, theme) {
  const value = resolve(theme, theme[name])
  const frame = { border: `1px solid ${theme['--color-border']}` }
  if (name.startsWith('--color-')) return { ...frame, background: value }
  if (name.startsWith('--shadow-')) return { ...frame, background: theme['--color-surface'], boxShadow: value }
  if (name === '--radius') return { border: `2px solid ${theme['--color-border-strong']}`, borderRadius: value }
  return null
}

const cell = (theme) => ({ background: theme['--color-bg'], color: theme['--color-text'] })

// Theme preview: applies without storing; leaving the page restores the stored choice.
const themeChoice = ref(getThemeChoice())
function preview(choice) {
  themeChoice.value = choice
  applyTheme(choice)
}
onUnmounted(() => applyTheme())

const BUTTON_STATES = ['default', 'hover', 'focus', 'disabled', 'loading']
const PINNED = ['hover', 'focus']
const pinned = (state) => (PINNED.includes(state) ? state : undefined)
const buttonRows = [
  { variant: 'primary', label: 'save' },
  { variant: 'secondary', label: 'import' },
  { variant: 'ghost', label: 'cancel' },
  { variant: 'danger', label: 'deleteForever' },
]
const sizes = [
  { size: 'sm', state: 'small' },
  { size: 'md', state: 'medium' },
  { size: 'lg', state: 'large' },
]

const email = t('styleguide.sample.email')
const emailValue = t('styleguide.sample.emailValue')
const inputs = reactive([
  { state: 'default', value: '' },
  { state: 'hover', value: emailValue },
  { state: 'focus', value: emailValue },
  { state: 'error', value: t('styleguide.sample.slugValue'), label: t('styleguide.sample.slug'), mono: true, error: t('styleguide.sample.slugError') },
  { state: 'disabled', value: emailValue, disabled: true },
  { state: 'hint', value: '', hint: t('styleguide.sample.emailHint') },
])
const selects = reactive([
  { state: 'default', value: 'newsletter' },
  { state: 'hover', value: 'newsletter' },
  { state: 'focus', value: 'customers' },
  { state: 'error', value: '', error: t('styleguide.sample.segmentError') },
  { state: 'disabled', value: 'customers', disabled: true },
])
const noteValue = t('styleguide.sample.noteValue')
const textareas = reactive([
  { state: 'default', value: noteValue },
  { state: 'hover', value: noteValue },
  { state: 'focus', value: noteValue },
  { state: 'error', value: noteValue, error: t('styleguide.sample.noteError') },
  { state: 'disabled', value: noteValue, disabled: true },
])
const toggles = reactive([
  { state: 'off', value: false },
  { state: 'on', value: true },
  { state: 'focus', value: true },
  { state: 'disabled', value: false, disabled: true },
])
const statuses = [
  { tone: 'success', label: 'confirmed' },
  { tone: 'warning', label: 'pending' },
  { tone: 'danger', label: 'bounced' },
  { tone: 'neutral', label: 'unsubscribed' },
]

// Table: one sample list, drawn on the desktop and in a 390 px frame. The first
// e-mail has 60 characters (Review Focus 1, e2e/styleguide.spec.js).
const contacts = [
  {
    email: 'annemarie.hohenberger-schmidt.stadtverwaltung.mus@example.de',
    name: 'Annemarie Hohenberger-Schmidt',
    segments: ['segmentNewsletter', 'segmentCustomers'],
    status: statuses[0],
    created: '2026-11-21',
  },
  { email: 'anna.becker@example.de', name: 'Anna Becker', segments: ['segmentNewsletter'], status: statuses[1], created: '2026-11-20' },
  { email: 't.schaefer@example.de', name: 'Tobias Schäfer', segments: [], status: statuses[3], created: '2026-11-18' },
]
const columns = computed(() => [
  { label: t('styleguide.table.email'), skeleton: 'w-48' },
  { label: t('styleguide.table.name'), skeleton: 'w-28' },
  { label: t('styleguide.table.segments'), skeleton: 'w-24' },
  { label: t('styleguide.table.status'), skeleton: 'w-20' },
  { label: t('styleguide.table.created'), skeleton: 'w-20' },
  { label: '' },
])
const FRAMES = ['desktop', 'phone']
const DETAIL_STATES = ['loading', 'notFound', 'error']
const date = (iso) =>
  new Intl.DateTimeFormat(locale.value, { day: '2-digit', month: '2-digit', year: 'numeric' }).format(new Date(iso))

const toast = useToastStore()
const chosen = (action) => toast.add('success', t('styleguide.table.chosen', { action }))
const rowActions = computed(() => [
  { label: t('common.edit'), icon: PencilSquareIcon },
  { label: t('styleguide.table.resend'), icon: EnvelopeIcon },
  { label: t('common.delete'), icon: TrashIcon, danger: true },
].map((item) => ({ ...item, onSelect: () => chosen(item.label) })))

const stats = computed(() => [
  { label: t('styleguide.stats.users'), value: 1284 },
  { label: t('styleguide.stats.contacts'), value: 8931 },
  { label: t('styleguide.stats.activeFlows'), value: 4 },
  { label: t('styleguide.stats.campaigns'), value: 3 },
])

const dialogOpen = ref(false)
const persistentOpen = ref(false)
const SECRET = 'lk_EXAMPLE_not_a_real_secret'
const panelOpen = ref(false)
const panelForm = reactive({ email: contacts[1].email, name: contacts[1].name })
const { confirm } = useConfirm()
const confirmDelete = () =>
  confirm({
    title: t('styleguide.dialogs.confirmTitle'),
    description: t('styleguide.dialogs.confirmText'),
    confirmLabel: t('styleguide.sample.deleteForever'),
  })
const sampleToasts = computed(() => [
  { id: -1, type: 'success', message: t('styleguide.toasts.success') },
  { id: -2, type: 'error', message: t('styleguide.toasts.error') },
])
</script>

<template>
  <div>
    <PageHeader :title="t('styleguide.title')" :context="t('styleguide.intro')">
      <template #actions>
        <div role="group" :aria-label="t('styleguide.theme.label')" class="flex gap-2">
          <BaseButton
            v-for="choice in ['system', 'light', 'dark']"
            :key="choice"
            size="sm"
            :variant="themeChoice === choice ? 'primary' : 'secondary'"
            :aria-pressed="themeChoice === choice ? 'true' : 'false'"
            @click="preview(choice)"
          >
            {{ t(`styleguide.theme.${choice}`) }}
          </BaseButton>
        </div>
      </template>
    </PageHeader>

    <section aria-labelledby="sg-tokens" class="sg-section">
      <h2 id="sg-tokens" class="sg-heading">{{ t('styleguide.sections.tokens') }}</h2>
      <div class="min-w-0 overflow-x-auto">
        <table class="w-full max-w-4xl text-left text-sm">
          <thead class="text-xs text-muted uppercase tracking-wider">
            <tr>
              <th scope="col" class="py-2 pr-4 font-semibold">{{ t('styleguide.token.name') }}</th>
              <th scope="col" class="px-3 py-2 font-semibold">{{ t('styleguide.token.light') }}</th>
              <th scope="col" class="px-3 py-2 font-semibold">{{ t('styleguide.token.dark') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="name in Object.keys(LIGHT)" :key="name" class="border-t border-border">
              <th scope="row" class="py-2 pr-4 font-mono text-xs font-normal whitespace-nowrap">{{ name }}</th>
              <td v-for="(theme, i) in THEMES" :key="i" class="px-3 py-2" :style="cell(theme)">
                <span class="flex items-center gap-3">
                  <span v-if="swatch(name, theme)" data-swatch class="size-6 shrink-0 rounded-sm" :style="swatch(name, theme)"></span>
                  <code class="font-mono text-xs break-all">{{ theme[name] }}</code>
                </span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <section aria-labelledby="sg-header" class="sg-section">
      <h2 id="sg-header" class="sg-heading">{{ t('styleguide.sections.header') }}</h2>
      <div class="grid min-w-0 gap-8">
        <div class="min-w-0 rounded-(--radius) border border-border p-6">
          <PageHeader :title="t('styleguide.sample.pageTitle')" :context="t('styleguide.sample.pageContext')">
            <template #actions>
              <BaseButton>{{ t('styleguide.sample.pageAction') }}</BaseButton>
            </template>
          </PageHeader>
        </div>
        <div>
          <h3 class="sg-row">{{ t('styleguide.rows.longTitle') }}</h3>
          <div class="w-80 max-w-full rounded-(--radius) border border-border p-6">
            <PageHeader :title="t('styleguide.sample.pageTitleLong')" />
          </div>
        </div>
      </div>
    </section>

    <section aria-labelledby="sg-buttons" class="sg-section">
      <h2 id="sg-buttons" class="sg-heading">{{ t('styleguide.sections.buttons') }}</h2>
      <div class="grid gap-8">
        <div v-for="row in buttonRows" :key="row.variant">
          <h3 class="sg-row">{{ t(`styleguide.rows.${row.variant}`) }}</h3>
          <div class="sg-items">
            <div v-for="state in BUTTON_STATES" :key="state" class="sg-item" :data-preview="pinned(state)">
              <BaseButton :variant="row.variant" :disabled="state === 'disabled'" :loading="state === 'loading'">
                {{ state === 'loading' ? t('styleguide.sample.saving') : t(`styleguide.sample.${row.label}`) }}
              </BaseButton>
              <small class="sg-caption">{{ t(`styleguide.states.${state}`) }}</small>
            </div>
          </div>
        </div>
        <div>
          <h3 class="sg-row">{{ t('styleguide.rows.sizes') }}</h3>
          <div class="sg-items items-end">
            <div v-for="s in sizes" :key="s.size" class="sg-item">
              <BaseButton :size="s.size">{{ t('styleguide.sample.save') }}</BaseButton>
              <small class="sg-caption">{{ t(`styleguide.states.${s.state}`) }}</small>
            </div>
          </div>
        </div>
        <div>
          <h3 class="sg-row">{{ t('styleguide.rows.longLabel') }}</h3>
          <div data-long-label class="w-48 rounded-(--radius) border border-dashed border-border-strong p-2">
            <BaseButton variant="secondary">{{ t('styleguide.sample.longLabel') }}</BaseButton>
          </div>
        </div>
      </div>
    </section>

    <section aria-labelledby="sg-inputs" class="sg-section">
      <h2 id="sg-inputs" class="sg-heading">{{ t('styleguide.sections.inputs') }}</h2>
      <div class="sg-items">
        <div v-for="item in inputs" :key="item.state" class="sg-item w-56" :data-preview="pinned(item.state)">
          <BaseInput
            v-model="item.value"
            class="w-full"
            :label="item.label ?? email"
            :placeholder="t('styleguide.sample.emailValue')"
            :mono="item.mono"
            :error="item.error"
            :hint="item.hint"
            :disabled="item.disabled"
          />
          <small class="sg-caption">{{ t(`styleguide.states.${item.state}`) }}</small>
        </div>
      </div>
    </section>

    <section aria-labelledby="sg-select" class="sg-section">
      <h2 id="sg-select" class="sg-heading">{{ t('styleguide.sections.select') }}</h2>
      <div class="sg-items">
        <div v-for="item in selects" :key="item.state" class="sg-item w-56" :data-preview="pinned(item.state)">
          <BaseSelect
            v-model="item.value"
            class="w-full"
            :label="t('styleguide.sample.segment')"
            :error="item.error"
            :disabled="item.disabled"
          >
            <option value="">{{ t('styleguide.sample.segmentNone') }}</option>
            <option value="newsletter">{{ t('styleguide.sample.segmentNewsletter') }}</option>
            <option value="customers">{{ t('styleguide.sample.segmentCustomers') }}</option>
          </BaseSelect>
          <small class="sg-caption">{{ t(`styleguide.states.${item.state}`) }}</small>
        </div>
      </div>
    </section>

    <section aria-labelledby="sg-textarea" class="sg-section">
      <h2 id="sg-textarea" class="sg-heading">{{ t('styleguide.sections.textarea') }}</h2>
      <div class="sg-items">
        <div v-for="item in textareas" :key="item.state" class="sg-item w-56" :data-preview="pinned(item.state)">
          <BaseTextarea
            v-model="item.value"
            class="w-full"
            :label="t('styleguide.sample.note')"
            :error="item.error"
            :disabled="item.disabled"
          />
          <small class="sg-caption">{{ t(`styleguide.states.${item.state}`) }}</small>
        </div>
      </div>
    </section>

    <section aria-labelledby="sg-toggle" class="sg-section">
      <h2 id="sg-toggle" class="sg-heading">{{ t('styleguide.sections.toggle') }}</h2>
      <div class="sg-items">
        <div v-for="item in toggles" :key="item.state" class="sg-item" :data-preview="pinned(item.state)">
          <BaseToggle v-model="item.value" :label="t('styleguide.sample.registration')" :disabled="item.disabled" />
          <small class="sg-caption">{{ t(`styleguide.states.${item.state}`) }}</small>
        </div>
      </div>
    </section>

    <section aria-labelledby="sg-badges" class="sg-section">
      <h2 id="sg-badges" class="sg-heading">{{ t('styleguide.sections.badges') }}</h2>
      <div class="grid gap-8">
        <div>
          <h3 class="sg-row">{{ t('styleguide.rows.status') }}</h3>
          <div class="sg-items">
            <StatusBadge v-for="s in statuses" :key="s.tone" :tone="s.tone">
              {{ t(`styleguide.sample.${s.label}`) }}
            </StatusBadge>
          </div>
        </div>
        <div>
          <h3 class="sg-row">{{ t('styleguide.rows.roles') }}</h3>
          <div class="sg-items">
            <RoleBadge role="admin" />
            <RoleBadge role="user" />
          </div>
        </div>
        <div>
          <h3 class="sg-row">{{ t('styleguide.rows.chips') }}</h3>
          <div class="flex w-56 flex-wrap gap-1">
            <Chip>{{ t('styleguide.sample.segmentNewsletter') }}</Chip>
            <Chip>{{ t('styleguide.sample.segmentCustomers') }}</Chip>
            <Chip :title="t('styleguide.sample.chipLong')">{{ t('styleguide.sample.chipLong') }}</Chip>
          </div>
        </div>
      </div>
    </section>

    <section aria-labelledby="sg-table" class="sg-section">
      <h2 id="sg-table" class="sg-heading">{{ t('styleguide.sections.table') }}</h2>
      <div class="grid min-w-0 gap-10">
        <div v-for="frame in FRAMES" :key="frame" class="min-w-0">
          <h3 class="sg-row">{{ t(`styleguide.rows.${frame}`) }}</h3>
          <div
            :data-frame="frame"
            :class="frame === 'phone' && 'w-[390px] max-w-full rounded-(--radius) border border-border px-5 pt-4 pb-2'"
          >
            <AdminTable :columns="columns">
              <tr v-for="c in contacts" :key="c.email" class="group">
                <td data-phone="title" class="font-medium">{{ c.email }}</td>
                <td data-phone="meta" class="text-muted">{{ c.name }}</td>
                <td>
                  <div class="flex flex-wrap gap-1">
                    <Chip v-for="seg in c.segments" :key="seg">{{ t(`styleguide.sample.${seg}`) }}</Chip>
                  </div>
                </td>
                <td data-phone="meta">
                  <StatusBadge :tone="c.status.tone">{{ t(`styleguide.sample.${c.status.label}`) }}</StatusBadge>
                </td>
                <td class="whitespace-nowrap text-muted tabular-nums">{{ date(c.created) }}</td>
                <td data-phone="actions">
                  <div class="inline-flex gap-1 @max-3xl:hidden [@media(hover:none)]:hidden">
                    <button
                      v-for="action in rowActions"
                      :key="action.label"
                      type="button"
                      :aria-label="action.label"
                      :title="action.label"
                      :class="[
                        'grid size-9 place-items-center rounded-(--radius) text-border-strong transition-colors duration-150 group-hover:text-muted group-focus-within:text-muted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link motion-reduce:transition-none',
                        action.danger ? 'hover:text-danger' : 'hover:text-text',
                      ]"
                      @click="action.onSelect"
                    >
                      <component :is="action.icon" class="size-4" aria-hidden="true" />
                    </button>
                  </div>
                  <RowMenu :label="t('styleguide.table.actionsFor', { email: c.email })" :items="rowActions" />
                </td>
              </tr>
            </AdminTable>
          </div>
        </div>
        <div class="grid min-w-0 gap-10 lg:grid-cols-2">
          <div class="min-w-0">
            <h3 class="sg-row">{{ t('styleguide.rows.loading') }}</h3>
            <AdminTable :columns="columns.slice(0, 3)" loading :skeleton-rows="2" />
          </div>
          <div class="min-w-0">
            <h3 class="sg-row">{{ t('styleguide.rows.emptyTable') }}</h3>
            <AdminTable :columns="columns.slice(0, 3)" empty :empty-text="t('styleguide.table.empty')" />
          </div>
        </div>
      </div>
    </section>

    <section aria-labelledby="sg-rowmenu" class="sg-section">
      <h2 id="sg-rowmenu" class="sg-heading">{{ t('styleguide.sections.rowMenu') }}</h2>
      <div>
        <h3 class="sg-row">{{ t('styleguide.rows.touch') }}</h3>
        <div class="@container w-[390px] max-w-full rounded-(--radius) border border-border px-5 py-2">
          <div class="flex items-center justify-between gap-3">
            <span class="min-w-0 truncate font-medium">{{ contacts[1].email }}</span>
            <RowMenu :label="t('styleguide.table.actionsFor', { email: contacts[1].email })" :items="rowActions" />
          </div>
        </div>
      </div>
    </section>

    <section aria-labelledby="sg-empty" class="sg-section">
      <h2 id="sg-empty" class="sg-heading">{{ t('styleguide.sections.empty') }}</h2>
      <div class="min-w-0 border-t border-text">
        <EmptyState :title="t('styleguide.empty.title')" :text="t('styleguide.empty.text')">
          <template #action>
            <BaseButton>{{ t('styleguide.sample.import') }}</BaseButton>
            <BaseButton variant="secondary">{{ t('styleguide.empty.add') }}</BaseButton>
          </template>
        </EmptyState>
      </div>
    </section>

    <section aria-labelledby="sg-loaderror" class="sg-section">
      <h2 id="sg-loaderror" class="sg-heading">{{ t('styleguide.sections.loadError') }}</h2>
      <div class="min-w-0">
        <LoadError :text="t('styleguide.loadError.text')" />
      </div>
    </section>

    <section aria-labelledby="sg-detailstate" class="sg-section">
      <h2 id="sg-detailstate" class="sg-heading">{{ t('styleguide.sections.detailState') }}</h2>
      <div class="grid min-w-0 gap-10">
        <div v-for="state in DETAIL_STATES" :key="state" class="min-w-0">
          <h3 class="sg-row">{{ t(`styleguide.states.${state}`) }}</h3>
          <DetailPageState
            :state="state"
            :not-found-title="t('styleguide.detailState.notFoundTitle')"
            :not-found-text="t('styleguide.detailState.notFoundText')"
            back-to="/styleguide"
            :back-label="t('styleguide.detailState.back')"
            :error-text="t('styleguide.detailState.errorText')"
          />
        </div>
      </div>
    </section>

    <section aria-labelledby="sg-stats" class="sg-section">
      <h2 id="sg-stats" class="sg-heading">{{ t('styleguide.sections.stats') }}</h2>
      <div class="grid min-w-0 gap-10">
        <div v-for="frame in FRAMES" :key="frame" class="min-w-0">
          <h3 class="sg-row">{{ t(`styleguide.rows.${frame}`) }}</h3>
          <div :class="frame === 'phone' && 'w-[390px] max-w-full rounded-(--radius) border border-border p-5'">
            <StatRow :items="stats" />
          </div>
        </div>
      </div>
    </section>

    <section aria-labelledby="sg-dialogs" class="sg-section">
      <h2 id="sg-dialogs" class="sg-heading">{{ t('styleguide.sections.dialogs') }}</h2>
      <div class="sg-items">
        <BaseButton variant="secondary" @click="dialogOpen = true">{{ t('styleguide.dialogs.open') }}</BaseButton>
        <BaseButton variant="secondary" @click="persistentOpen = true">{{ t('styleguide.dialogs.openPersistent') }}</BaseButton>
        <BaseButton variant="danger" @click="confirmDelete">{{ t('styleguide.dialogs.openConfirm') }}</BaseButton>
      </div>
      <BaseModal v-model:show="dialogOpen" :title="t('styleguide.dialogs.title')">
        <p class="text-muted">{{ t('styleguide.dialogs.text') }}</p>
        <div class="mt-8 flex justify-end gap-2 max-md:flex-col-reverse">
          <BaseButton variant="secondary" @click="dialogOpen = false">{{ t('styleguide.sample.cancel') }}</BaseButton>
          <BaseButton @click="dialogOpen = false">{{ t('styleguide.sample.import') }}</BaseButton>
        </div>
      </BaseModal>
      <BaseModal v-model:show="persistentOpen" :title="t('styleguide.dialogs.persistentTitle')" persistent>
        <p class="text-muted">{{ t('styleguide.dialogs.persistentText') }}</p>
        <code class="mt-4 block rounded-md bg-surface-subtle px-3 py-2 font-mono text-xs break-all">{{ SECRET }}</code>
        <div class="mt-8 flex justify-end">
          <BaseButton @click="persistentOpen = false">{{ t('styleguide.dialogs.done') }}</BaseButton>
        </div>
      </BaseModal>
    </section>

    <section aria-labelledby="sg-panel" class="sg-section">
      <h2 id="sg-panel" class="sg-heading">{{ t('styleguide.sections.panel') }}</h2>
      <div class="sg-items">
        <BaseButton variant="secondary" @click="panelOpen = true">{{ t('styleguide.panel.open') }}</BaseButton>
      </div>
      <SidePanel
        v-model:show="panelOpen"
        :title="t('styleguide.panel.title')"
        :submit-label="t('styleguide.panel.save')"
        @submit="panelOpen = false"
      >
        <BaseInput v-model="panelForm.email" :label="email" type="email" required />
        <BaseInput v-model="panelForm.name" :label="t('styleguide.table.name')" />
        <template #footer-start>
          <BaseButton variant="ghost" @click="panelOpen = false">
            <TrashIcon class="size-4 shrink-0" aria-hidden="true" />{{ t('common.delete') }}
          </BaseButton>
        </template>
      </SidePanel>
    </section>

    <section aria-labelledby="sg-toasts" class="sg-section">
      <h2 id="sg-toasts" class="sg-heading">{{ t('styleguide.sections.toasts') }}</h2>
      <div class="grid min-w-0 gap-6">
        <div class="grid w-96 max-w-full gap-2">
          <ToastItem v-for="sample in sampleToasts" :key="sample.id" :toast="sample" />
        </div>
        <div class="sg-items">
          <BaseButton variant="secondary" @click="toast.add('success', t('styleguide.toasts.success'))">
            {{ t('styleguide.toasts.showSuccess') }}
          </BaseButton>
          <BaseButton variant="secondary" @click="toast.add('error', t('styleguide.toasts.error'))">
            {{ t('styleguide.toasts.showError') }}
          </BaseButton>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
@reference "../style.css";

.sg-section {
  @apply grid gap-6 border-t border-border py-8 md:grid-cols-[10rem_minmax(0,1fr)];
}
.sg-heading {
  @apply pt-2 text-xs font-semibold tracking-widest text-muted uppercase;
}
.sg-row {
  @apply mb-3 text-sm font-medium;
}
.sg-items {
  @apply flex flex-wrap items-start gap-6;
}
.sg-item {
  @apply grid justify-items-start gap-2;
}
.sg-caption {
  @apply font-mono text-[0.6875rem] text-muted;
}
</style>
