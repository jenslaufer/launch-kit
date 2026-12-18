<script setup>
import { ref, computed, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  ArrowUpTrayIcon,
  MagnifyingGlassIcon,
  PencilSquareIcon,
  PlusIcon,
  TrashIcon,
} from '@heroicons/vue/24/outline'
import PageHeader from '../components/PageHeader.vue'
import BaseButton from '../components/BaseButton.vue'
import BaseInput from '../components/BaseInput.vue'
import BaseSelect from '../components/BaseSelect.vue'
import BaseTextarea from '../components/BaseTextarea.vue'
import BaseModal from '../components/BaseModal.vue'
import SidePanel from '../components/SidePanel.vue'
import AdminTable from '../components/AdminTable.vue'
import EmptyState from '../components/EmptyState.vue'
import LoadError from '../components/LoadError.vue'
import RowMenu from '../components/RowMenu.vue'
import Chip from '../components/Chip.vue'
import StatusBadge from '../components/StatusBadge.vue'
import { fieldClasses } from '../components/field.js'
import { rowActionClasses } from '../components/rowAction.js'
import { listContacts, createContact, updateContact, deleteContact, importContacts } from '../api/contacts.js'
import { listSegments } from '../api/segments.js'
import { useToastStore } from '../stores/toast.js'
import { useTenantStore } from '../stores/tenant.js'
import { useCrudResource } from '../composables/useCrudResource.js'
import { useTenantData } from '../composables/useTenantData.js'
import { formatLocalDate } from '../utils/formatDate.js'

// Reference view for the table views (plan, Task 5): PageHeader, AdminTable
// with phone-row cells, create/edit in a SidePanel, EmptyState before the
// first record. The CSV import stays a dialog; the search stays client-side.
const { t, locale } = useI18n()
const route = useRoute()
const toast = useToastStore()
const tenantStore = useTenantStore()
const { saving, submit, remove: runDelete } = useCrudResource()

const contacts = ref([])
const segments = ref([])
const search = ref('')

// One panel for create and edit: `form.id` is empty while creating.
const showPanel = ref(false)
const form = ref({ id: '', email: '', name: '' })
const editing = computed(() => Boolean(form.value.id))

const showImportModal = ref(false)
const importText = ref('')
const importSegmentId = ref('')

const columns = computed(() => [
  { label: t('contacts.columns.email'), skeleton: 'w-40' },
  { label: t('contacts.columns.name'), skeleton: 'w-24' },
  { label: t('contacts.columns.segments'), skeleton: 'w-32' },
  { label: t('contacts.columns.status'), skeleton: 'w-20' },
  { label: t('contacts.columns.consent'), skeleton: 'w-20' },
  { label: t('contacts.columns.created'), skeleton: 'w-20' },
  { label: '' },
])

const { loading, error, reload } = useTenantData(() => Promise.all([listContacts(), listSegments()]), {
  apply: ([c, s]) => {
    contacts.value = c || []
    segments.value = s || []
  },
  onError: () => toast.add('error', t('contacts.toast.loadFailed')),
})

const filtered = computed(() => {
  const q = search.value.toLowerCase()
  if (!q) return contacts.value
  return contacts.value.filter(
    (c) => c.email.toLowerCase().includes(q) || c.name?.toLowerCase().includes(q),
  )
})

// Render a page of rows at a time: thousands of rows froze the browser for
// over a second. The search still covers every contact.
const PAGE = 100
const limit = ref(PAGE)
watch(search, () => (limit.value = PAGE))
const visible = computed(() => filtered.value.slice(0, limit.value))
const remaining = computed(() => filtered.value.length - visible.value.length)

// The tenant has no contacts at all: EmptyState instead of search and table.
const noContacts = computed(() => !loading.value && !error.value && contacts.value.length === 0)
const noResults = computed(() => !loading.value && !noContacts.value && filtered.value.length === 0)

const context = computed(() => {
  const tenant = tenantStore.currentSlug
  if (!tenant) return ''
  return t(noContacts.value ? 'contacts.contextEmpty' : 'contacts.context', { tenant })
})

function rowActions(contact) {
  return [
    { label: t('common.edit'), icon: PencilSquareIcon, onSelect: () => openEdit(contact) },
    { label: t('common.delete'), icon: TrashIcon, danger: true, onSelect: () => remove(contact) },
  ]
}

function openCreate() {
  form.value = { id: '', email: '', name: '' }
  showPanel.value = true
}

function openEdit(contact) {
  form.value = { id: contact.id, email: contact.email, name: contact.name || '' }
  showPanel.value = true
}

async function submitPanel() {
  const { id, email, name } = form.value
  if (id) {
    const { ok, data } = await submit(() => updateContact(id, { email, name }), {
      success: t('contacts.toast.updated'),
      error: t('contacts.toast.updateFailed'),
    })
    if (!ok) return
    const idx = contacts.value.findIndex((c) => c.id === id)
    if (idx !== -1) contacts.value[idx] = { ...contacts.value[idx], ...data }
  } else {
    const { ok, data } = await submit(() => createContact({ email, name: name || undefined }), {
      success: t('contacts.toast.added'),
      error: t('contacts.toast.addFailed'),
    })
    if (!ok) return
    contacts.value.unshift(data) // newest first, like the server order
  }
  showPanel.value = false
}

function openImportModal() {
  importText.value = ''
  importSegmentId.value = ''
  showImportModal.value = true
}

async function submitImport() {
  const { ok, data } = await submit(
    async () => {
      const lines = importText.value.split('\n').map((l) => l.trim()).filter(Boolean)
      let parsed
      try {
        parsed = JSON.parse(importText.value)
        if (!Array.isArray(parsed)) throw new Error()
      } catch {
        parsed = lines.map((line) => {
          const parts = line.split(',')
          const entry = { email: parts[0].trim() }
          if (parts[1]) entry.name = parts[1].trim()
          return entry
        })
      }
      // Add the chosen segment exactly once, for both CSV and JSON input.
      if (importSegmentId.value) {
        parsed = parsed.map((c) => ({ ...c, segments: [...(c.segments || []), importSegmentId.value] }))
      }
      const result = await importContacts({ contacts: parsed })
      const [fresh, segs] = await Promise.all([listContacts(), listSegments()])
      contacts.value = fresh
      segments.value = segs
      return result
    },
    { error: t('contacts.toast.importFailed') },
  )
  if (!ok) return
  showImportModal.value = false
  toast.add('success', t('contacts.toast.imported', { imported: data.imported, skipped: data.skipped }))
}

async function remove(contact) {
  const ok = await runDelete(() => deleteContact(contact.id), {
    confirm: {
      title: t('contacts.deleteConfirm.title', { email: contact.email }),
      description: t('contacts.deleteConfirm.text'),
    },
    success: t('contacts.toast.deleted'),
    error: t('contacts.toast.deleteFailed'),
  })
  if (!ok) return
  contacts.value = contacts.value.filter((c) => c.id !== contact.id)
}
</script>

<template>
  <div class="max-w-6xl">
    <PageHeader :title="t(route.meta.titleKey)" :context="context">
      <template v-if="!noContacts && !error" #actions>
        <BaseButton variant="secondary" data-testid="import-btn" @click="openImportModal">
          <ArrowUpTrayIcon class="size-4 shrink-0 max-md:hidden" aria-hidden="true" />{{ t('contacts.import') }}
        </BaseButton>
        <BaseButton data-testid="add-contact-btn" @click="openCreate">
          <PlusIcon class="size-4 shrink-0 max-md:hidden" aria-hidden="true" />{{ t('contacts.add') }}
        </BaseButton>
      </template>
    </PageHeader>

    <LoadError v-if="error" :text="t('contacts.loadError')" @retry="reload" />

    <div v-else-if="noContacts" class="border-t border-text">
      <EmptyState :title="t('contacts.empty.title')" :text="t('contacts.empty.text')">
        <template #action>
          <BaseButton data-testid="import-btn" @click="openImportModal">
            <ArrowUpTrayIcon class="size-4 shrink-0" aria-hidden="true" />{{ t('contacts.import') }}
          </BaseButton>
          <BaseButton variant="secondary" data-testid="add-contact-btn" @click="openCreate">
            <PlusIcon class="size-4 shrink-0" aria-hidden="true" />{{ t('contacts.add') }}
          </BaseButton>
        </template>
      </EmptyState>
    </div>

    <template v-else>
      <div class="relative mb-4 max-w-sm max-md:max-w-none">
        <MagnifyingGlassIcon
          class="pointer-events-none absolute top-1/2 left-3.5 size-4 -translate-y-1/2 text-muted"
          aria-hidden="true"
        />
        <input
          v-model="search"
          type="search"
          :aria-label="t('contacts.searchLabel')"
          :placeholder="t('contacts.searchPlaceholder')"
          :class="[fieldClasses(), 'min-h-11 py-2 pr-3.5 pl-10 text-base md:text-sm']"
        />
      </div>

      <p v-if="noResults" data-testid="no-results" role="status" class="border-t border-text py-4 text-muted">
        {{ t('contacts.noResults', { query: search }) }}
      </p>

      <AdminTable v-else :columns="columns" :loading="loading" :skeleton-rows="4">
        <tr v-for="contact in visible" :key="contact.id" class="group">
          <td data-phone="title" class="font-medium wrap-anywhere">{{ contact.email }}</td>
          <td data-phone="meta" class="text-muted">{{ contact.name || '—' }}</td>
          <td>
            <div v-if="contact.segments?.length" class="flex max-w-56 flex-wrap gap-1">
              <Chip v-for="seg in contact.segments" :key="seg.id" :title="seg.name">{{ seg.name }}</Chip>
            </div>
            <span v-else class="text-muted">—</span>
          </td>
          <td data-phone="meta">
            <StatusBadge :tone="contact.unsubscribed ? 'neutral' : 'success'">
              {{ contact.unsubscribed ? t('contacts.status.unsubscribed') : t('contacts.status.subscribed') }}
            </StatusBadge>
          </td>
          <td class="text-muted">{{ contact.consent_source || '—' }}</td>
          <td class="whitespace-nowrap text-muted tabular-nums">{{ formatLocalDate(contact.created_at, locale) }}</td>
          <td data-phone="actions">
            <div class="inline-flex gap-1 @max-3xl:hidden [@media(hover:none)]:hidden">
              <button
                type="button"
                data-testid="edit-btn"
                :aria-label="t('contacts.editContact', { email: contact.email })"
                :title="t('common.edit')"
                :class="rowActionClasses()"
                @click="openEdit(contact)"
              >
                <PencilSquareIcon class="size-4" aria-hidden="true" />
              </button>
              <button
                type="button"
                data-testid="delete-btn"
                :aria-label="t('contacts.deleteContact', { email: contact.email })"
                :title="t('common.delete')"
                :class="rowActionClasses(true)"
                @click="remove(contact)"
              >
                <TrashIcon class="size-4" aria-hidden="true" />
              </button>
            </div>
            <RowMenu :label="t('contacts.actionsFor', { email: contact.email })" :items="rowActions(contact)" />
          </td>
        </tr>
      </AdminTable>

      <div v-if="remaining > 0" class="mt-4 flex items-center gap-4 max-md:flex-col max-md:items-stretch">
        <p data-testid="shown-count" class="text-sm text-muted tabular-nums">
          {{ t('contacts.shownCount', { shown: visible.length, total: filtered.length }) }}
        </p>
        <BaseButton variant="secondary" data-testid="show-more" @click="limit += PAGE">
          {{ t('contacts.showMore', { count: Math.min(PAGE, remaining) }) }}
        </BaseButton>
      </div>
    </template>

    <SidePanel
      v-model:show="showPanel"
      :title="editing ? t('contacts.panel.editTitle') : t('contacts.panel.addTitle')"
      :submit-label="editing ? t('common.save') : t('contacts.add')"
      :busy="saving"
      @submit="submitPanel"
    >
      <BaseInput
        v-model="form.email"
        :label="t('contacts.panel.email')"
        type="email"
        :placeholder="t('contacts.panel.emailPlaceholder')"
        required
        :disabled="saving"
      />
      <BaseInput
        v-model="form.name"
        :label="t('contacts.panel.name')"
        :placeholder="t('contacts.panel.namePlaceholder')"
        :disabled="saving"
      />
    </SidePanel>

    <BaseModal v-model:show="showImportModal" :title="t('contacts.importDialog.title')">
      <form data-testid="import-form" class="grid gap-5" @submit.prevent="submitImport">
        <BaseTextarea
          v-model="importText"
          :label="t('contacts.importDialog.contacts')"
          :placeholder="t('contacts.importDialog.placeholder')"
          rows="6"
          mono
          required
          :disabled="saving"
          data-testid="import-textarea"
        >
          <template #hint>
            <p class="text-sm text-muted">{{ t('contacts.importDialog.hint') }}</p>
          </template>
        </BaseTextarea>
        <BaseSelect v-model="importSegmentId" :label="t('contacts.importDialog.segment')" :disabled="saving">
          <option value="">{{ t('contacts.importDialog.none') }}</option>
          <option v-for="seg in segments" :key="seg.id" :value="seg.id">{{ seg.name }}</option>
        </BaseSelect>
        <div class="mt-3 flex justify-end gap-2 max-md:flex-col-reverse">
          <BaseButton variant="secondary" :disabled="saving" @click="showImportModal = false">
            {{ t('common.cancel') }}
          </BaseButton>
          <BaseButton type="submit" :loading="saving">{{ t('contacts.importDialog.submit') }}</BaseButton>
        </div>
      </form>
    </BaseModal>
  </div>
</template>
