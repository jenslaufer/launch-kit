<script setup>
import { ref, computed } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  ChevronRightIcon,
  PencilSquareIcon,
  PlusIcon,
  TrashIcon,
} from '@heroicons/vue/24/outline'
import PageHeader from '../components/PageHeader.vue'
import BaseButton from '../components/BaseButton.vue'
import BaseInput from '../components/BaseInput.vue'
import BaseTextarea from '../components/BaseTextarea.vue'
import SidePanel from '../components/SidePanel.vue'
import AdminTable from '../components/AdminTable.vue'
import EmptyState from '../components/EmptyState.vue'
import LoadError from '../components/LoadError.vue'
import RowMenu from '../components/RowMenu.vue'
import { rowActionClasses } from '../components/rowAction.js'
import {
  listSegments,
  getSegment,
  createSegment,
  updateSegment,
  deleteSegment,
  removeContactFromSegment,
} from '../api/segments.js'
import { useToastStore } from '../stores/toast.js'
import { useTenantStore } from '../stores/tenant.js'
import { useConfirm } from '../composables/useConfirm.js'
import { useCrudResource } from '../composables/useCrudResource.js'
import { useTenantData } from '../composables/useTenantData.js'
import { formatLocalDate } from '../utils/formatDate.js'

// Segments on the table design (plan, Task 6): a click on a row expands its
// contacts, create and edit run in one SidePanel.
const { t, locale } = useI18n()
const route = useRoute()
const toast = useToastStore()
const tenantStore = useTenantStore()
const { confirm } = useConfirm()
const { saving, submit, remove: runDelete } = useCrudResource()

const segments = ref([])
const expandedId = ref(null)
const expandedContacts = ref([])
const expandLoading = ref(false)

// One panel for create and edit: `form.id` is empty while creating.
const showPanel = ref(false)
const form = ref({ id: '', name: '', description: '' })
const editing = computed(() => Boolean(form.value.id))

const columns = computed(() => [
  { label: t('segments.columns.name'), skeleton: 'w-32' },
  { label: t('segments.columns.description'), skeleton: 'w-48' },
  { label: t('segments.columns.contacts'), skeleton: 'w-10' },
  { label: t('segments.columns.created'), skeleton: 'w-20' },
  { label: '' },
])

const { loading, error, reload } = useTenantData(() => listSegments().then((s) => s || []), {
  apply: (s) => {
    // Collapse any expanded row so contacts from the previous tenant don't linger.
    expandedId.value = null
    expandedContacts.value = []
    segments.value = s
  },
  onError: () => toast.add('error', t('segments.toast.loadFailed')),
})

const noSegments = computed(() => !loading.value && !error.value && segments.value.length === 0)
const context = computed(() =>
  tenantStore.currentSlug ? t('segments.context', { tenant: tenantStore.currentSlug }) : '',
)

function rowActions(segment) {
  return [
    { label: t('common.edit'), icon: PencilSquareIcon, onSelect: () => openEdit(segment) },
    { label: t('common.delete'), icon: TrashIcon, danger: true, onSelect: () => remove(segment) },
  ]
}

// Each expand or collapse starts a new request; an answer for an older one
// (another row, or a row closed since) is dropped, toast included.
let expandRequest = 0

async function toggleExpand(segment) {
  const request = ++expandRequest
  if (expandedId.value === segment.id) {
    expandedId.value = null
    expandedContacts.value = []
    expandLoading.value = false
    return
  }
  expandedId.value = segment.id
  expandedContacts.value = []
  expandLoading.value = true
  try {
    const detail = await getSegment(segment.id)
    if (request === expandRequest) expandedContacts.value = detail.contacts || []
  } catch {
    if (request === expandRequest) toast.add('error', t('segments.toast.contactsFailed'))
  } finally {
    if (request === expandRequest) expandLoading.value = false
  }
}

function openCreate() {
  form.value = { id: '', name: '', description: '' }
  showPanel.value = true
}

function openEdit(segment) {
  form.value = { id: segment.id, name: segment.name, description: segment.description || '' }
  showPanel.value = true
}

// While a save runs the panel stays open: its answer belongs to this form.
function setPanel(show) {
  if (!saving.value) showPanel.value = show
}

async function submitPanel() {
  const { id, name, description } = form.value
  const payload = { name, description }
  if (id) {
    const { ok, data } = await submit(() => updateSegment(id, payload), {
      success: t('segments.toast.updated'),
      error: t('segments.toast.updateFailed'),
    })
    if (!ok) return
    const idx = segments.value.findIndex((s) => s.id === id)
    if (idx !== -1) segments.value[idx] = { ...segments.value[idx], ...data }
  } else {
    const { ok, data } = await submit(() => createSegment(payload), {
      success: t('segments.toast.created'),
      error: t('segments.toast.createFailed'),
    })
    if (!ok) return
    segments.value.push(data)
  }
  showPanel.value = false
}

async function remove(segment) {
  const ok = await runDelete(() => deleteSegment(segment.id), {
    confirm: {
      title: t('segments.deleteConfirm.title', { name: segment.name }),
      description:
        segment.contact_count > 0
          ? t('segments.deleteConfirm.withContacts', { count: segment.contact_count })
          : t('segments.deleteConfirm.text'),
    },
    success: t('segments.toast.deleted'),
    error: t('segments.toast.deleteFailed'),
  })
  if (!ok) return
  segments.value = segments.value.filter((s) => s.id !== segment.id)
  if (expandedId.value === segment.id) expandedId.value = null
}

async function removeContact(contact) {
  const ok = await confirm({
    title: t('segments.removeConfirm.title', { email: contact.email }),
    description: t('segments.removeConfirm.text'),
  })
  if (!ok) return
  try {
    await removeContactFromSegment(expandedId.value, contact.id)
    expandedContacts.value = expandedContacts.value.filter((c) => c.id !== contact.id)
    const seg = segments.value.find((s) => s.id === expandedId.value)
    if (seg) seg.contact_count = Math.max(0, (seg.contact_count || 1) - 1)
    toast.add('success', t('segments.toast.contactRemoved'))
  } catch {
    toast.add('error', t('segments.toast.removeFailed'))
  }
}
</script>

<template>
  <div class="max-w-5xl">
    <PageHeader :title="t(route.meta.titleKey)" :context="context">
      <template v-if="!noSegments && !error" #actions>
        <BaseButton data-testid="add-segment-btn" @click="openCreate">
          <PlusIcon class="size-4 shrink-0 max-md:hidden" aria-hidden="true" />{{ t('segments.add') }}
        </BaseButton>
      </template>
    </PageHeader>

    <LoadError v-if="error" :text="t('segments.loadError')" @retry="reload" />

    <div v-else-if="noSegments" class="border-t border-text">
      <EmptyState :title="t('segments.empty.title')" :text="t('segments.empty.text')">
        <template #action>
          <BaseButton data-testid="add-segment-btn" @click="openCreate">
            <PlusIcon class="size-4 shrink-0" aria-hidden="true" />{{ t('segments.add') }}
          </BaseButton>
        </template>
      </EmptyState>
    </div>

    <AdminTable v-else :columns="columns" :loading="loading" :skeleton-rows="4">
      <template v-for="segment in segments" :key="segment.id">
        <tr class="group cursor-pointer" @click="toggleExpand(segment)">
          <td data-phone="title">
            <!-- No handler of its own: its click reaches the row's. -->
            <button
              type="button"
              data-testid="expand-btn"
              :aria-expanded="expandedId === segment.id ? 'true' : 'false'"
              :aria-controls="expandedId === segment.id ? `segment-contacts-${segment.id}` : undefined"
              class="-ml-1 inline-flex max-w-full items-center gap-2 rounded-sm px-1 py-1 text-left font-medium focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link"
            >
              <ChevronRightIcon
                :class="[
                  'size-4 shrink-0 text-muted transition-transform duration-150 motion-reduce:transition-none',
                  expandedId === segment.id && 'rotate-90',
                ]"
                aria-hidden="true"
              />
              <span class="min-w-0 wrap-anywhere">{{ segment.name }}</span>
            </button>
          </td>
          <td data-phone="meta" class="text-muted wrap-anywhere">{{ segment.description || '—' }}</td>
          <td data-phone="meta" data-testid="contact-count" class="tabular-nums">
            <span class="@max-3xl:hidden">{{ segment.contact_count ?? 0 }}</span>
            <span class="hidden text-muted @max-3xl:inline">
              {{ t('segments.contactCount', segment.contact_count ?? 0) }}
            </span>
          </td>
          <td class="whitespace-nowrap text-muted tabular-nums">{{ formatLocalDate(segment.created_at, locale) }}</td>
          <td data-phone="actions" @click.stop>
            <div class="inline-flex gap-1 @max-3xl:hidden [@media(hover:none)]:hidden">
              <button
                type="button"
                data-testid="edit-btn"
                :aria-label="t('segments.editSegment', { name: segment.name })"
                :title="t('common.edit')"
                :class="rowActionClasses()"
                @click="openEdit(segment)"
              >
                <PencilSquareIcon class="size-4" aria-hidden="true" />
              </button>
              <button
                type="button"
                data-testid="delete-btn"
                :aria-label="t('segments.deleteSegment', { name: segment.name })"
                :title="t('common.delete')"
                :class="rowActionClasses(true)"
                @click="remove(segment)"
              >
                <TrashIcon class="size-4" aria-hidden="true" />
              </button>
            </div>
            <RowMenu :label="t('segments.actionsFor', { name: segment.name })" :items="rowActions(segment)" />
          </td>
        </tr>

        <!-- The segment's contacts. No data-phone cells: on a phone it stays one block. -->
        <tr v-if="expandedId === segment.id" class="border-b border-border bg-surface @max-3xl:block">
          <td
            :id="`segment-contacts-${segment.id}`"
            data-testid="segment-contacts"
            colspan="5"
            class="px-4 pt-1 pb-4 pl-11 @max-3xl:block @max-3xl:px-0 @max-3xl:pl-6"
          >
            <div v-if="expandLoading" class="grid gap-2 py-2" role="status" :aria-label="t('segments.members.loading')">
              <div
                v-for="i in 3"
                :key="i"
                class="h-2.5 w-48 animate-pulse rounded-sm bg-border motion-reduce:animate-none"
              ></div>
            </div>
            <p v-else-if="expandedContacts.length === 0" class="py-2 text-muted">
              {{ t('segments.members.none') }}
            </p>
            <table v-else class="w-full text-sm">
              <thead>
                <tr>
                  <th scope="col" class="py-2 pr-4 text-left text-xs font-semibold tracking-wider text-muted uppercase">
                    {{ t('segments.members.email') }}
                  </th>
                  <th
                    scope="col"
                    class="py-2 pr-4 text-left text-xs font-semibold tracking-wider text-muted uppercase @max-3xl:hidden"
                  >
                    {{ t('segments.members.name') }}
                  </th>
                  <th scope="col" class="py-2"></th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="contact in expandedContacts" :key="contact.id" class="border-t border-border">
                  <td class="py-1 pr-4 wrap-anywhere">{{ contact.email }}</td>
                  <td class="py-1 pr-4 text-muted @max-3xl:hidden">{{ contact.name || '—' }}</td>
                  <td class="py-1 text-right">
                    <button
                      type="button"
                      data-testid="remove-contact-btn"
                      :aria-label="t('segments.members.removeContact', { email: contact.email })"
                      class="min-h-11 rounded-sm px-2 text-danger underline-offset-2 hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link md:min-h-9"
                      @click="removeContact(contact)"
                    >
                      {{ t('segments.members.remove') }}
                    </button>
                  </td>
                </tr>
              </tbody>
            </table>
          </td>
        </tr>
      </template>
    </AdminTable>

    <SidePanel
      :show="showPanel"
      :title="editing ? t('segments.panel.editTitle') : t('segments.panel.addTitle')"
      :submit-label="editing ? t('segments.panel.save') : t('segments.panel.create')"
      :busy="saving"
      @update:show="setPanel"
      @submit="submitPanel"
    >
      <BaseInput
        v-model="form.name"
        :label="t('segments.panel.name')"
        :placeholder="t('segments.panel.namePlaceholder')"
        required
        :disabled="saving"
      />
      <BaseTextarea
        v-model="form.description"
        :label="t('segments.panel.description')"
        :rows="3"
        :placeholder="t('segments.panel.descriptionPlaceholder')"
        :disabled="saving"
      />
    </SidePanel>
  </div>
</template>
