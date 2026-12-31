<script setup>
import { ref, computed, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  ArrowPathIcon,
  ClipboardDocumentIcon,
  ExclamationTriangleIcon,
  KeyIcon,
  PencilSquareIcon,
  PlusIcon,
  TrashIcon,
  XMarkIcon,
} from '@heroicons/vue/24/outline'
import PageHeader from '../components/PageHeader.vue'
import BaseButton from '../components/BaseButton.vue'
import BaseInput from '../components/BaseInput.vue'
import BaseTextarea from '../components/BaseTextarea.vue'
import BaseToggle from '../components/BaseToggle.vue'
import SidePanel from '../components/SidePanel.vue'
import AdminTable from '../components/AdminTable.vue'
import EmptyState from '../components/EmptyState.vue'
import LoadError from '../components/LoadError.vue'
import RowMenu from '../components/RowMenu.vue'
import Chip from '../components/Chip.vue'
import { rowActionClasses } from '../components/rowAction.js'
import { getClients, createClient, updateClient, deleteClient, rotateClientSecret } from '../api/clients.js'
import { useToastStore } from '../stores/toast.js'
import { useTenantStore } from '../stores/tenant.js'
import { useCrudResource } from '../composables/useCrudResource.js'
import { useTenantData } from '../composables/useTenantData.js'
import { formatLocalDate } from '../utils/formatDate.js'

// OAuth2 clients on the table design (plan, Task 6): create and edit in one
// SidePanel; the one-time secret after a create, a rotation or a switch to
// confidential shows in a banner above the table until the admin dismisses it.
const { t, locale } = useI18n()
const route = useRoute()
const toast = useToastStore()
const tenantStore = useTenantStore()
const { saving, submit, remove: runConfirmed } = useCrudResource()

const clients = ref([])
const newSecret = ref(null)

const showPanel = ref(false)
const editTarget = ref(null)
const form = ref(emptyForm())

function emptyForm() {
  return { name: '', redirectUris: '', postLogoutUris: '', confidential: true, canCreateTenants: false, canUseAdminAPI: false, apiKeyScopes: '' }
}

// For a platform admin, the login token's tid is the platform tenant's id.
// Tenant admins have no tenant list, so the lookup never matches for them.
const inPlatformTenant = computed(() => {
  const selected = tenantStore.tenants.find((t) => t.slug === tenantStore.currentSlug)
  return !!selected && !!tenantStore.platformTenantId && selected.id === tenantStore.platformTenantId
})

// tenant:create only works for confidential clients of the platform tenant.
const showCapability = computed(() => form.value.confidential && inPlatformTenant.value)

// Without the tenant list the platform tenant is unknown; say so instead of
// hiding the capability toggle silently.
const showLoadNotice = computed(() => form.value.confidential && tenantStore.loadError)

// The edit form turns a confidential client public: its secret stops working.
const turnsPublic = computed(() => !!editTarget.value && !editTarget.value.public && !form.value.confidential)
const turnsConfidential = computed(() => !!editTarget.value?.public && form.value.confidential)

const columns = computed(() => [
  { label: t('clients.columns.clientId'), skeleton: 'w-32' },
  { label: t('clients.columns.name'), skeleton: 'w-24' },
  { label: t('clients.columns.type'), skeleton: 'w-20' },
  { label: t('clients.columns.redirectUris'), skeleton: 'w-48' },
  { label: t('clients.columns.created'), skeleton: 'w-20' },
  { label: '' },
])

const { loading, error, reload } = useTenantData(() => getClients().then((c) => c || []), {
  apply: (c) => {
    clients.value = c
  },
  onError: () => toast.add('error', t('clients.toast.loadFailed')),
})

// The one-time secret belongs to the tenant it was minted under: drop it the
// moment the tenant changes, not when (or if) the new list arrives.
watch(
  () => tenantStore.currentSlug,
  () => {
    newSecret.value = null
  },
)

// True once the tenant has changed since `slug` was read: an answer sent under
// the old tenant must not show its secret, row or toast under the new one.
function switchedFrom(slug) {
  return tenantStore.currentSlug !== slug
}

const noClients = computed(() => !loading.value && !error.value && clients.value.length === 0)
const context = computed(() =>
  tenantStore.currentSlug ? t('clients.context', { tenant: tenantStore.currentSlug }) : '',
)

function rowActions(client) {
  return [
    { label: t('common.edit'), icon: PencilSquareIcon, onSelect: () => openEdit(client) },
    ...(client.public ? [] : [{ label: t('clients.rotate'), icon: ArrowPathIcon, onSelect: () => rotateSecret(client) }]),
    { label: t('common.delete'), icon: TrashIcon, danger: true, onSelect: () => remove(client) },
  ]
}

function openCreate() {
  editTarget.value = null
  form.value = emptyForm()
  showPanel.value = true
}

function openEdit(client) {
  editTarget.value = client
  form.value = {
    ...emptyForm(),
    name: client.name,
    redirectUris: (client.redirect_uris || []).join('\n'),
    postLogoutUris: (client.post_logout_redirect_uris || []).join('\n'),
    confidential: !client.public,
    canCreateTenants: !!client.can_create_tenants,
    canUseAdminAPI: !!client.can_use_admin_api,
    apiKeyScopes: (client.api_key_scopes || []).join('\n'),
  }
  showPanel.value = true
}

// While a save runs the panel stays open: its answer belongs to this form.
function setPanel(show) {
  if (!saving.value) showPanel.value = show
}

// One URI or scope per line.
function lines(text) {
  return text
    .split('\n')
    .map((u) => u.trim())
    .filter(Boolean)
}

async function submitForm() {
  const slug = tenantStore.currentSlug
  const body = {
    name: form.value.name,
    redirect_uris: lines(form.value.redirectUris),
    post_logout_redirect_uris: lines(form.value.postLogoutUris),
  }
  if (editTarget.value) {
    const target = editTarget.value
    // Send type and capability only when changed: omitted keeps the stored value.
    if (form.value.confidential === !!target.public) body.public = !form.value.confidential
    // A public client cannot create tenants; the hidden toggle keeps its value
    // so switching back to confidential restores it.
    const canCreateTenants = form.value.confidential && form.value.canCreateTenants
    if (canCreateTenants !== !!target.can_create_tenants) body.can_create_tenants = canCreateTenants
    // Turning a client public drops the grant on the server.
    const canUseAdminAPI = form.value.confidential && form.value.canUseAdminAPI
    if (form.value.confidential && canUseAdminAPI !== !!target.can_use_admin_api) body.can_use_admin_api = canUseAdminAPI
    // So does it with the API key scopes.
    const scopes = lines(form.value.apiKeyScopes)
    if (form.value.confidential && scopes.join() !== (target.api_key_scopes || []).join()) body.api_key_scopes = scopes
    const { ok, data } = await submit(() => updateClient(target.client_id, body), {
      error: t('clients.toast.updateFailed'),
      onError: () => switchedFrom(slug),
    })
    if (switchedFrom(slug)) {
      showPanel.value = false // the form belongs to the old tenant
      return
    }
    if (!ok) return
    toast.add('success', t('clients.toast.updated'))
    // A minted secret lives only in the banner, never in the list state.
    const { client_secret: secret, ...updated } = data
    const idx = clients.value.findIndex((c) => c.client_id === target.client_id)
    if (idx !== -1) clients.value[idx] = { ...clients.value[idx], ...updated }
    if (secret) {
      newSecret.value = { id: target.client_id, name: updated.name ?? target.name, secret }
    } else if (body.public === false) {
      toast.add('error', t('clients.toast.noSecretUpdate'))
    } else if (body.public && newSecret.value?.id === target.client_id) {
      newSecret.value = null
    }
  } else {
    if (!form.value.confidential) body.public = true
    if (showCapability.value) body.can_create_tenants = form.value.canCreateTenants
    if (form.value.confidential && form.value.canUseAdminAPI) body.can_use_admin_api = true
    const scopes = lines(form.value.apiKeyScopes)
    if (form.value.confidential && scopes.length) body.api_key_scopes = scopes
    const { ok, data } = await submit(() => createClient(body), {
      error: t('clients.toast.createFailed'),
      onError: () => switchedFrom(slug),
    })
    if (switchedFrom(slug)) {
      showPanel.value = false // the form belongs to the old tenant
      return
    }
    if (!ok) return
    toast.add('success', t('clients.toast.created'))
    // The one-time secret lives only in the banner, never in the list state.
    const { client_secret: secret, ...listed } = data
    clients.value.push(listed)
    newSecret.value = secret ? { id: data.client_id, name: data.name, secret } : null
    if (!body.public && !data.client_secret) {
      toast.add('error', t('clients.toast.noSecretCreate'))
    }
  }
  showPanel.value = false
}

async function remove(client) {
  const ok = await runConfirmed(() => deleteClient(client.client_id), {
    confirm: {
      title: t('clients.deleteConfirm.title', { name: client.name }),
      description: t('clients.deleteConfirm.text'),
    },
    success: t('clients.toast.deleted'),
    error: t('clients.toast.deleteFailed'),
  })
  if (!ok) return
  clients.value = clients.value.filter((c) => c.client_id !== client.client_id)
  if (newSecret.value?.id === client.client_id) newSecret.value = null
}

async function rotateSecret(client) {
  const slug = tenantStore.currentSlug
  let data
  const ok = await runConfirmed(
    async () => {
      data = await rotateClientSecret(client.client_id)
    },
    {
      confirm: {
        title: t('clients.rotateConfirm.title', { name: client.name }),
        description: [
          t('clients.rotateConfirm.text'),
          ...(client.can_create_tenants ? [t('clients.rotateConfirm.provisioning')] : []),
        ].join(' '),
        confirmLabel: t('clients.rotate'),
      },
      error: t('clients.toast.rotateFailed'),
      extract: true,
      onError: () => switchedFrom(slug),
    },
  )
  if (!ok || switchedFrom(slug)) return
  // Like a create, the new secret lives only in the banner, never in the list.
  if (!data?.client_secret) {
    toast.add('error', t('clients.toast.noSecretRotate'))
    return
  }
  newSecret.value = { id: client.client_id, name: client.name, secret: data.client_secret }
  toast.add('success', t('clients.toast.rotated'))
}

async function copySecret() {
  if (!newSecret.value) return
  try {
    await navigator.clipboard.writeText(newSecret.value.secret)
    toast.add('success', t('clients.toast.copied'))
  } catch {
    // clipboard API rejects in non-secure contexts (plain http, some embeds).
    toast.add('error', t('clients.toast.copyFailed'))
  }
}

function truncate(str, n = 16) {
  return str.length > n ? str.slice(0, n) + '…' : str
}

const bannerButton =
  'grid size-11 shrink-0 place-items-center rounded-(--radius) text-muted transition-colors duration-150 hover:bg-surface hover:text-text focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link motion-reduce:transition-none md:size-9'
</script>

<template>
  <div class="max-w-6xl">
    <PageHeader :title="t(route.meta.titleKey)" :context="context">
      <template v-if="!noClients && !error" #actions>
        <BaseButton data-testid="add-client-btn" @click="openCreate">
          <PlusIcon class="size-4 shrink-0 max-md:hidden" aria-hidden="true" />{{ t('clients.add') }}
        </BaseButton>
      </template>
    </PageHeader>

    <!-- The one-time secret: a warning, so it carries the warning tone plus an icon.
         Only the heading is a live region: a screen reader must not read the secret aloud. -->
    <div
      v-if="newSecret"
      data-testid="secret-banner"
      class="mb-6 flex items-start gap-3 rounded-(--radius) border border-warning/35 bg-warning/8 py-3 pr-2 pl-4 text-sm"
    >
      <KeyIcon class="mt-0.5 size-5 shrink-0 text-warning" aria-hidden="true" />
      <div class="min-w-0 flex-1">
        <p role="status" class="font-semibold">{{ t('clients.secret.title') }}</p>
        <p v-if="newSecret.name" class="mt-0.5 text-muted wrap-anywhere">
          {{ t('clients.secret.client', { name: newSecret.name }) }}
        </p>
        <code class="mt-2 block rounded-sm border border-border bg-surface px-2 py-1.5 font-mono text-xs break-all select-all">{{
          newSecret.secret
        }}</code>
      </div>
      <div class="flex shrink-0 items-center gap-1">
        <button
          type="button"
          :class="bannerButton"
          :title="t('clients.secret.copy')"
          :aria-label="t('clients.secret.copy')"
          @click="copySecret"
        >
          <ClipboardDocumentIcon class="size-5" aria-hidden="true" />
        </button>
        <button
          type="button"
          :class="bannerButton"
          :title="t('clients.secret.dismiss')"
          :aria-label="t('clients.secret.dismiss')"
          @click="newSecret = null"
        >
          <XMarkIcon class="size-5" aria-hidden="true" />
        </button>
      </div>
    </div>

    <LoadError v-if="error" :text="t('clients.loadError')" @retry="reload" />

    <div v-else-if="noClients" class="border-t border-text">
      <EmptyState :title="t('clients.empty.title')" :text="t('clients.empty.text')">
        <template #action>
          <BaseButton data-testid="add-client-btn" @click="openCreate">
            <PlusIcon class="size-4 shrink-0" aria-hidden="true" />{{ t('clients.add') }}
          </BaseButton>
        </template>
      </EmptyState>
    </div>

    <AdminTable v-else :columns="columns" :loading="loading" :skeleton-rows="4">
      <tr v-for="client in clients" :key="client.client_id" class="group">
        <td data-phone="meta">
          <code
            :title="client.client_id"
            class="rounded-sm bg-surface-subtle px-1.5 py-0.5 font-mono text-xs whitespace-nowrap text-muted"
          >{{ truncate(client.client_id) }}</code>
        </td>
        <td data-phone="title" class="font-medium wrap-anywhere">{{ client.name }}</td>
        <td data-phone="meta">
          <div class="inline-flex flex-wrap items-center gap-1 align-middle">
            <Chip>{{ client.public ? t('clients.type.public') : t('clients.type.confidential') }}</Chip>
            <Chip v-if="client.can_create_tenants">{{ t('clients.canCreateTenants') }}</Chip>
            <Chip v-if="client.can_use_admin_api">{{ t('clients.adminApiChip') }}</Chip>
            <Chip v-if="client.api_key_scopes?.length">{{ t('clients.apiKeysChip') }}</Chip>
          </div>
        </td>
        <!-- Hidden on phones: the edit panel shows the URIs there. -->
        <td class="text-xs break-all text-muted">
          <div class="py-2">
            <span v-for="(uri, i) in client.redirect_uris" :key="i" class="block">{{ uri }}</span>
            <div data-testid="post-logout-uris" class="mt-1">
              <span class="font-medium whitespace-nowrap">{{ t('clients.postLogout') }}</span>
              <template v-if="client.post_logout_redirect_uris?.length">
                <span
                  v-for="(uri, i) in client.post_logout_redirect_uris"
                  :key="i"
                  data-testid="post-logout-uri"
                  class="block"
                >{{ uri }}</span>
              </template>
              <span v-else> —</span>
            </div>
          </div>
        </td>
        <td class="whitespace-nowrap text-muted tabular-nums">{{ formatLocalDate(client.created_at, locale) }}</td>
        <td data-phone="actions">
          <div class="inline-flex gap-1 @max-3xl:hidden [@media(hover:none)]:hidden">
            <button
              type="button"
              data-testid="edit-btn"
              :aria-label="t('clients.editClient', { name: client.name })"
              :title="t('common.edit')"
              :class="rowActionClasses()"
              @click="openEdit(client)"
            >
              <PencilSquareIcon class="size-4" aria-hidden="true" />
            </button>
            <button
              v-if="!client.public"
              type="button"
              data-testid="rotate-btn"
              :aria-label="t('clients.rotateClient', { name: client.name })"
              :title="t('clients.rotate')"
              :class="rowActionClasses()"
              @click="rotateSecret(client)"
            >
              <ArrowPathIcon class="size-4" aria-hidden="true" />
            </button>
            <button
              type="button"
              data-testid="delete-btn"
              :aria-label="t('clients.deleteClient', { name: client.name })"
              :title="t('common.delete')"
              :class="rowActionClasses(true)"
              @click="remove(client)"
            >
              <TrashIcon class="size-4" aria-hidden="true" />
            </button>
          </div>
          <RowMenu :label="t('clients.actionsFor', { name: client.name })" :items="rowActions(client)" />
        </td>
      </tr>
    </AdminTable>

    <SidePanel
      :show="showPanel"
      :title="editTarget ? t('clients.panel.editTitle') : t('clients.panel.addTitle')"
      :submit-label="editTarget ? t('common.save') : t('clients.panel.create')"
      :busy="saving"
      @update:show="setPanel"
      @submit="submitForm"
    >
      <BaseInput
        v-model="form.name"
        :label="t('clients.panel.name')"
        :placeholder="t('clients.panel.namePlaceholder')"
        required
        :disabled="saving"
      />
      <BaseTextarea
        v-model="form.redirectUris"
        :label="t('clients.panel.redirectUris')"
        :rows="3"
        :placeholder="t('clients.panel.redirectPlaceholder')"
        mono
        required
        :disabled="saving"
      >
        <template #hint>
          <p class="text-sm text-muted">{{ t('clients.panel.redirectHint') }}</p>
        </template>
      </BaseTextarea>
      <BaseTextarea
        v-model="form.postLogoutUris"
        :label="t('clients.panel.postLogoutUris')"
        :rows="2"
        :placeholder="t('clients.panel.postLogoutPlaceholder')"
        mono
        :disabled="saving"
      >
        <template #hint>
          <p class="text-sm text-muted">{{ t('clients.panel.postLogoutHint') }}</p>
        </template>
      </BaseTextarea>
      <div class="grid gap-1">
        <BaseToggle v-model="form.confidential" :label="t('clients.panel.confidential')" :disabled="saving" />
        <p class="text-sm text-muted">
          {{ form.confidential ? t('clients.panel.confidentialHint') : t('clients.panel.publicHint') }}
        </p>
        <p v-if="turnsPublic" class="flex items-start gap-1.5 text-sm text-warning">
          <ExclamationTriangleIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
          <span>{{ t('clients.panel.turnsPublic') }}</span>
        </p>
        <p v-else-if="turnsConfidential" class="text-sm text-muted">{{ t('clients.panel.turnsConfidential') }}</p>
      </div>
      <p v-if="showLoadNotice" class="flex items-start gap-1.5 text-sm text-warning">
        <ExclamationTriangleIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
        <span>{{ t('clients.panel.loadNotice') }}</span>
      </p>
      <BaseToggle
        v-else-if="showCapability"
        v-model="form.canCreateTenants"
        :label="t('clients.canCreateTenants')"
        :disabled="saving"
      />
      <div v-if="form.confidential" class="grid gap-1">
        <BaseToggle v-model="form.canUseAdminAPI" :label="t('clients.panel.adminApi')" :disabled="saving" />
        <p class="text-sm text-muted">{{ t('clients.panel.adminApiHint') }}</p>
      </div>
      <BaseTextarea
        v-if="form.confidential"
        v-model="form.apiKeyScopes"
        :label="t('clients.panel.apiKeyScopes')"
        :rows="2"
        :placeholder="t('clients.panel.apiKeyScopesPlaceholder')"
        mono
        :disabled="saving"
      >
        <template #hint>
          <p class="text-sm text-muted">{{ t('clients.panel.apiKeyScopesHint') }}</p>
        </template>
      </BaseTextarea>
    </SidePanel>
  </div>
</template>
