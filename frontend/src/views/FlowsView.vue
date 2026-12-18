<script setup>
import { ref, computed } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { PauseIcon, PencilSquareIcon, PlayIcon, PlusIcon, TrashIcon } from '@heroicons/vue/24/outline'
import PageHeader from '../components/PageHeader.vue'
import BaseButton from '../components/BaseButton.vue'
import AdminTable from '../components/AdminTable.vue'
import EmptyState from '../components/EmptyState.vue'
import LoadError from '../components/LoadError.vue'
import RowMenu from '../components/RowMenu.vue'
import StatusBadge from '../components/StatusBadge.vue'
import { rowActionClasses } from '../components/rowAction.js'
import { listFlows, deleteFlow, activateFlow, pauseFlow } from '../api/flows.js'
import { useToastStore } from '../stores/toast.js'
import { useTenantStore } from '../stores/tenant.js'
import { useCrudResource } from '../composables/useCrudResource.js'
import { useTenantData } from '../composables/useTenantData.js'
import { formatLocalDate } from '../utils/formatDate.js'
import { flowStatus } from '../utils/flowStatus.js'

// The flow list. A flow is edited and inspected on its own page
// (FlowDetailView); the row keeps activate, pause and delete.
const { t, locale } = useI18n()
const route = useRoute()
const router = useRouter()
const toast = useToastStore()
const tenantStore = useTenantStore()
const { remove: runDelete } = useCrudResource()

const flows = ref([])

const columns = computed(() => [
  { label: t('flows.columns.name'), skeleton: 'w-32' },
  { label: t('flows.columns.trigger'), skeleton: 'w-40' },
  { label: t('flows.columns.status'), skeleton: 'w-16' },
  { label: t('flows.columns.enrollments'), skeleton: 'w-12' },
  { label: t('flows.columns.created'), skeleton: 'w-20' },
  { label: '' },
])

const { loading, error, reload } = useTenantData(listFlows, {
  apply: (f) => {
    flows.value = f || []
  },
  onError: () => toast.add('error', t('flows.toast.loadFailed')),
})

const noFlows = computed(() => !loading.value && !error.value && flows.value.length === 0)

const context = computed(() => {
  const tenant = tenantStore.currentSlug
  return tenant ? t('flows.context', { tenant }) : ''
})

const pageOf = (flow) => `/flows/${flow.id}`
const openNew = () => router.push('/flows/new')
// Only a draft or paused flow can be edited or deleted; an active one is paused first.
const isActive = (flow) => flow.status === 'active'

function rowActions(flow) {
  if (isActive(flow)) return [{ label: t('flows.pause'), icon: PauseIcon, onSelect: () => pause(flow) }]
  return [
    { label: t('flows.activate'), icon: PlayIcon, onSelect: () => activate(flow) },
    { label: t('common.edit'), icon: PencilSquareIcon, onSelect: () => router.push(pageOf(flow)) },
    { label: t('common.delete'), icon: TrashIcon, danger: true, onSelect: () => remove(flow) },
  ]
}

async function setStatus(flow, call, status, done, failed) {
  try {
    await call(flow.id)
    flow.status = status
    toast.add('success', t(done))
  } catch {
    toast.add('error', t(failed))
  }
}

const activate = (flow) => setStatus(flow, activateFlow, 'active', 'flows.toast.activated', 'flows.toast.activateFailed')
const pause = (flow) => setStatus(flow, pauseFlow, 'paused', 'flows.toast.paused', 'flows.toast.pauseFailed')

async function remove(flow) {
  const ok = await runDelete(() => deleteFlow(flow.id), {
    confirm: {
      title: t('flows.deleteConfirm.title', { name: flow.name }),
      description: t('flows.deleteConfirm.text'),
    },
    success: t('flows.toast.deleted'),
    error: t('flows.toast.deleteFailed'),
    extract: true,
  })
  if (ok) flows.value = flows.value.filter((f) => f.id !== flow.id)
}
</script>

<template>
  <div class="max-w-6xl">
    <PageHeader :title="t(route.meta.titleKey)" :context="context">
      <template v-if="!noFlows && !error" #actions>
        <BaseButton data-testid="new-flow-btn" @click="openNew">
          <PlusIcon class="size-4 shrink-0 max-md:hidden" aria-hidden="true" />{{ t('flows.new') }}
        </BaseButton>
      </template>
    </PageHeader>

    <LoadError v-if="error" :text="t('flows.loadError')" @retry="reload" />

    <div v-else-if="noFlows" class="border-t border-text">
      <EmptyState :title="t('flows.empty.title')" :text="t('flows.empty.text')">
        <template #action>
          <BaseButton data-testid="new-flow-btn" @click="openNew">
            <PlusIcon class="size-4 shrink-0" aria-hidden="true" />{{ t('flows.new') }}
          </BaseButton>
        </template>
      </EmptyState>
    </div>

    <AdminTable v-else :columns="columns" :loading="loading" :skeleton-rows="4">
      <tr v-for="flow in flows" :key="flow.id" class="group">
        <td data-phone="title" class="wrap-anywhere">
          <RouterLink
            :to="pageOf(flow)"
            class="rounded-sm font-medium underline-offset-4 hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link"
          >
            {{ flow.name }}
          </RouterLink>
          <span v-if="flow.description" class="mt-0.5 block text-xs text-muted">{{ flow.description }}</span>
        </td>
        <td data-phone="meta" class="font-mono text-xs text-muted">
          <span class="block max-w-64 truncate" :title="flow.trigger_event">{{ flow.trigger_event }}</span>
        </td>
        <td data-phone="meta">
          <StatusBadge :tone="flowStatus(flow.status).tone">{{ t(flowStatus(flow.status).key) }}</StatusBadge>
        </td>
        <td class="text-muted tabular-nums">{{ flow.enrollment_count ?? 0 }}</td>
        <td class="whitespace-nowrap text-muted tabular-nums">{{ formatLocalDate(flow.created_at, locale) }}</td>
        <td data-phone="actions">
          <div class="inline-flex gap-1 @max-3xl:hidden [@media(hover:none)]:hidden">
            <button
              v-if="isActive(flow)"
              type="button"
              :aria-label="t('flows.pauseFlow', { name: flow.name })"
              :title="t('flows.pause')"
              :class="rowActionClasses()"
              @click="pause(flow)"
            >
              <PauseIcon class="size-4" aria-hidden="true" />
            </button>
            <template v-else>
              <button
                type="button"
                :aria-label="t('flows.activateFlow', { name: flow.name })"
                :title="t('flows.activate')"
                :class="rowActionClasses()"
                @click="activate(flow)"
              >
                <PlayIcon class="size-4" aria-hidden="true" />
              </button>
              <RouterLink
                :to="pageOf(flow)"
                :aria-label="t('flows.editFlow', { name: flow.name })"
                :title="t('common.edit')"
                :class="rowActionClasses()"
              >
                <PencilSquareIcon class="size-4" aria-hidden="true" />
              </RouterLink>
              <button
                type="button"
                :aria-label="t('flows.deleteFlow', { name: flow.name })"
                :title="t('common.delete')"
                :class="rowActionClasses(true)"
                @click="remove(flow)"
              >
                <TrashIcon class="size-4" aria-hidden="true" />
              </button>
            </template>
          </div>
          <RowMenu :label="t('flows.actionsFor', { name: flow.name })" :items="rowActions(flow)" />
        </td>
      </tr>
    </AdminTable>
  </div>
</template>
