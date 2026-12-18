<script setup>
import { computed, onMounted, ref, useId } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  ArrowDownTrayIcon,
  ArrowUpTrayIcon,
  KeyIcon,
  TrashIcon,
} from '@heroicons/vue/24/outline'
import PageHeader from '../components/PageHeader.vue'
import BaseButton from '../components/BaseButton.vue'
import BaseModal from '../components/BaseModal.vue'
import AdminTable from '../components/AdminTable.vue'
import EmptyState from '../components/EmptyState.vue'
import LoadError from '../components/LoadError.vue'
import RowMenu from '../components/RowMenu.vue'
import { getTenants, deleteTenant, exportTenant, importTenant } from '../api/tenants.js'
import { useToastStore } from '../stores/toast.js'
import { useCrudResource } from '../composables/useCrudResource.js'
import { useTenantStore } from '../stores/tenant.js'
import { rowActionClasses } from '../components/rowAction.js'
import { formatLocalDate } from '../utils/formatDate.js'

// Platform list of tenants, built like ContactsView. No create form: a tenant
// comes in through the import dialog only. The client secrets an import
// returns are one-time values: they live in `secrets` while their persistent
// dialog is open and nowhere else (no toast, log, URL or storage).
const { t, locale } = useI18n()
const route = useRoute()
const toast = useToastStore()
const tenantStore = useTenantStore()
const { saving, submit, remove: runDelete } = useCrudResource()

const tenants = ref([])
const loading = ref(true)
const loadError = ref(false)

const showImportModal = ref(false)
const importFile = ref(null)
const fileId = useId()

const secrets = ref(null)

const columns = computed(() => [
  { label: t('tenants.columns.name'), skeleton: 'w-32' },
  { label: t('tenants.columns.slug'), skeleton: 'w-24' },
  { label: t('tenants.columns.created'), skeleton: 'w-20' },
  { label: '' },
])

const noTenants = computed(() => !loading.value && !loadError.value && tenants.value.length === 0)

async function load() {
  loading.value = true
  try {
    tenants.value = (await getTenants()) || []
    loadError.value = false
  } catch {
    loadError.value = true
  } finally {
    loading.value = false
  }
}

onMounted(load)

function rowActions(tenant) {
  return [
    { label: t('tenants.export'), icon: ArrowDownTrayIcon, onSelect: () => doExport(tenant) },
    { label: t('common.delete'), icon: TrashIcon, danger: true, onSelect: () => remove(tenant) },
  ]
}

function openImportModal() {
  importFile.value = null
  showImportModal.value = true
}

function onFileChange(e) {
  importFile.value = e.target.files[0] || null
}

async function submitImport() {
  if (!importFile.value) return
  const file = importFile.value
  const { ok, data } = await submit(async () => importTenant(JSON.parse(await file.text())), {
    error: t('tenants.toast.importFailed'),
  })
  if (!ok) return
  showImportModal.value = false
  toast.add('success', t('tenants.toast.imported', { slug: data.slug }))
  // Show the secrets before reloading: a failed reload must not lose them.
  const minted = (data.clients || [])
    .filter((c) => c.client_secret)
    .map(({ name, client_id, client_secret }) => ({ name, client_id, client_secret }))
  if (minted.length) secrets.value = minted
  await Promise.all([load(), tenantStore.loadTenants()])
}

function closeSecrets() {
  secrets.value = null
}

async function doExport(tenant) {
  try {
    const data = await exportTenant(tenant.id)
    const blob = new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `${tenant.slug}.json`
    a.click()
    URL.revokeObjectURL(url)
  } catch {
    toast.add('error', t('tenants.toast.exportFailed'))
  }
}

async function remove(tenant) {
  const ok = await runDelete(() => deleteTenant(tenant.id), {
    confirm: {
      title: t('tenants.deleteConfirm.title', { name: tenant.name }),
      description: t('tenants.deleteConfirm.text'),
    },
    success: t('tenants.toast.deleted'),
    error: t('tenants.toast.deleteFailed'),
  })
  if (!ok) return
  tenants.value = tenants.value.filter((x) => x.id !== tenant.id)
  await tenantStore.loadTenants()
}
</script>

<template>
  <div class="max-w-5xl">
    <PageHeader :title="t(route.meta.titleKey)" :context="t('tenants.context')">
      <template v-if="!noTenants" #actions>
        <BaseButton data-testid="import-btn" @click="openImportModal">
          <ArrowUpTrayIcon class="size-4 shrink-0 max-md:hidden" aria-hidden="true" />{{ t('tenants.import') }}
        </BaseButton>
      </template>
    </PageHeader>

    <LoadError v-if="loadError" :text="t('tenants.loadError')" @retry="load" />

    <div v-else-if="noTenants" class="border-t border-text">
      <EmptyState :title="t('tenants.empty.title')" :text="t('tenants.empty.text')">
        <template #action>
          <BaseButton data-testid="import-btn" @click="openImportModal">
            <ArrowUpTrayIcon class="size-4 shrink-0" aria-hidden="true" />{{ t('tenants.import') }}
          </BaseButton>
        </template>
      </EmptyState>
    </div>

    <AdminTable v-else :columns="columns" :loading="loading" :skeleton-rows="3">
      <tr v-for="tenant in tenants" :key="tenant.id" class="group">
        <td data-phone="title" class="font-medium wrap-anywhere">
          <RouterLink
            :to="`/tenants/${encodeURIComponent(tenant.id)}`"
            class="rounded-sm underline-offset-4 hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link"
          >{{ tenant.name }}</RouterLink>
        </td>
        <td data-phone="meta"><code class="font-mono text-xs text-muted">{{ tenant.slug }}</code></td>
        <td class="whitespace-nowrap text-muted tabular-nums">{{ formatLocalDate(tenant.created_at, locale) }}</td>
        <td data-phone="actions">
          <div class="inline-flex gap-1 @max-3xl:hidden [@media(hover:none)]:hidden">
            <button
              type="button"
              data-testid="export-btn"
              :aria-label="t('tenants.exportTenant', { name: tenant.name })"
              :title="t('tenants.export')"
              :class="rowActionClasses()"
              @click="doExport(tenant)"
            >
              <ArrowDownTrayIcon class="size-4" aria-hidden="true" />
            </button>
            <button
              type="button"
              data-testid="delete-btn"
              :aria-label="t('tenants.deleteTenant', { name: tenant.name })"
              :title="t('common.delete')"
              :class="rowActionClasses(true)"
              @click="remove(tenant)"
            >
              <TrashIcon class="size-4" aria-hidden="true" />
            </button>
          </div>
          <RowMenu :label="t('tenants.actionsFor', { name: tenant.name })" :items="rowActions(tenant)" />
        </td>
      </tr>
    </AdminTable>

    <BaseModal v-model:show="showImportModal" :title="t('tenants.importDialog.title')">
      <form data-testid="import-form" class="grid gap-5" @submit.prevent="submitImport">
        <div class="flex flex-col gap-1">
          <label :for="fileId" class="mb-1 text-sm font-medium">
            {{ t('tenants.importDialog.file') }}<span class="ml-0.5 text-danger" aria-hidden="true">*</span>
          </label>
          <input
            :id="fileId"
            type="file"
            accept=".json"
            required
            :disabled="saving"
            :aria-describedby="`${fileId}-hint`"
            class="block w-full rounded-(--radius) text-sm text-muted file:mr-3 file:min-h-10 file:cursor-pointer file:rounded-(--radius) file:border file:border-border-strong file:bg-surface file:px-4 file:text-sm file:font-semibold file:text-text hover:file:bg-surface-subtle focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link disabled:opacity-50"
            @change="onFileChange"
          />
          <p :id="`${fileId}-hint`" class="text-sm text-muted">{{ t('tenants.importDialog.hint') }}</p>
        </div>
        <div class="mt-3 flex justify-end gap-2 max-md:flex-col-reverse">
          <BaseButton variant="secondary" :disabled="saving" @click="showImportModal = false">
            {{ t('common.cancel') }}
          </BaseButton>
          <BaseButton type="submit" :loading="saving">{{ t('tenants.importDialog.submit') }}</BaseButton>
        </div>
      </form>
    </BaseModal>

    <!-- One-time values: Esc and the scrim do not close it, only "Done" does. -->
    <BaseModal :show="Boolean(secrets)" persistent :title="t('tenants.secrets.title')">
      <div class="grid gap-5">
        <p
          class="flex items-start gap-3 rounded-(--radius) border border-warning/35 bg-warning/8 px-4 py-3 text-sm font-semibold"
        >
          <KeyIcon class="mt-0.5 size-5 shrink-0 text-warning" aria-hidden="true" />{{ t('tenants.secrets.warning') }}
        </p>
        <dl v-for="client in secrets" :key="client.client_id" class="grid gap-2 border-t border-border pt-4 text-sm">
          <dt class="font-semibold wrap-anywhere">{{ client.name || client.client_id }}</dt>
          <dd class="grid gap-1">
            <span class="text-xs text-muted">{{ t('tenants.secrets.clientId') }}</span>
            <code class="block rounded-sm border border-border bg-bg px-2 py-1.5 font-mono text-xs break-all select-all">{{
              client.client_id
            }}</code>
          </dd>
          <dd class="grid gap-1">
            <span class="text-xs text-muted">{{ t('tenants.secrets.clientSecret') }}</span>
            <code class="block rounded-sm border border-border bg-bg px-2 py-1.5 font-mono text-xs break-all select-all">{{
              client.client_secret
            }}</code>
          </dd>
        </dl>
        <div class="flex justify-end max-md:flex-col">
          <BaseButton @click="closeSecrets">{{ t('tenants.secrets.done') }}</BaseButton>
        </div>
      </div>
    </BaseModal>
  </div>
</template>
