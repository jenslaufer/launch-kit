<script setup>
import { ref, computed } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { PencilSquareIcon, PlusIcon, TrashIcon } from '@heroicons/vue/24/outline'
import PageHeader from '../components/PageHeader.vue'
import BaseButton from '../components/BaseButton.vue'
import AdminTable from '../components/AdminTable.vue'
import EmptyState from '../components/EmptyState.vue'
import LoadError from '../components/LoadError.vue'
import RowMenu from '../components/RowMenu.vue'
import { listMails, deleteMail } from '../api/mails.js'
import { useToastStore } from '../stores/toast.js'
import { useTenantStore } from '../stores/tenant.js'
import { useCrudResource } from '../composables/useCrudResource.js'
import { useTenantData } from '../composables/useTenantData.js'
import { rowActionClasses } from '../components/rowAction.js'
import { formatLocalDate } from '../utils/formatDate.js'

// The mail list. A mail is written and edited on its own page with a live
// preview (MailEditorView); the row keeps the delete action.
const { t, locale } = useI18n()
const route = useRoute()
const router = useRouter()
const toast = useToastStore()
const tenantStore = useTenantStore()
const { remove: runDelete } = useCrudResource()

const mails = ref([])

const columns = computed(() => [
  { label: t('mails.columns.subject'), skeleton: 'w-40' },
  { label: t('mails.columns.slug'), skeleton: 'w-32' },
  { label: t('mails.columns.from'), skeleton: 'w-32' },
  { label: t('mails.columns.updated'), skeleton: 'w-20' },
  { label: '' },
])

const { loading, error, reload } = useTenantData(listMails, {
  apply: (m) => {
    mails.value = m || []
  },
  onError: () => toast.add('error', t('mails.toast.loadFailed')),
})

const noMails = computed(() => !loading.value && !error.value && mails.value.length === 0)

const context = computed(() => {
  const tenant = tenantStore.currentSlug
  return tenant ? t('mails.context', { tenant }) : ''
})

function sender(mail) {
  if (mail.from_name && mail.from_email) return `${mail.from_name} <${mail.from_email}>`
  return mail.from_name || mail.from_email || '—'
}

const pageOf = (mail) => `/mails/${mail.id}`
const openNew = () => router.push('/mails/new')

function rowActions(mail) {
  return [
    { label: t('common.edit'), icon: PencilSquareIcon, onSelect: () => router.push(pageOf(mail)) },
    { label: t('common.delete'), icon: TrashIcon, danger: true, onSelect: () => remove(mail) },
  ]
}

async function remove(mail) {
  const ok = await runDelete(() => deleteMail(mail.id), {
    confirm: {
      title: t('mails.deleteConfirm.title', { subject: mail.subject }),
      description: t('mails.deleteConfirm.text'),
    },
    success: t('mails.toast.deleted'),
    error: t('mails.toast.deleteFailed'),
    extract: true,
    // Active flows that send this mail block the delete; name them.
    onError: (e) => {
      const data = e.response?.data
      if (e.response?.status !== 409 || !data?.flow_ids) return false
      toast.add('error', t('mails.toast.usedByFlows', { ids: data.flow_ids.join(', ') }))
      return true
    },
  })
  if (ok) mails.value = mails.value.filter((m) => m.id !== mail.id)
}
</script>

<template>
  <div class="max-w-6xl">
    <PageHeader :title="t(route.meta.titleKey)" :context="context">
      <template v-if="!noMails && !error" #actions>
        <BaseButton data-testid="new-mail-btn" @click="openNew">
          <PlusIcon class="size-4 shrink-0 max-md:hidden" aria-hidden="true" />{{ t('mails.new') }}
        </BaseButton>
      </template>
    </PageHeader>

    <LoadError v-if="error" :text="t('mails.loadError')" @retry="reload" />

    <div v-else-if="noMails" class="border-t border-text">
      <EmptyState :title="t('mails.empty.title')" :text="t('mails.empty.text')">
        <template #action>
          <BaseButton data-testid="new-mail-btn" @click="openNew">
            <PlusIcon class="size-4 shrink-0" aria-hidden="true" />{{ t('mails.new') }}
          </BaseButton>
        </template>
      </EmptyState>
    </div>

    <AdminTable v-else :columns="columns" :loading="loading" :skeleton-rows="4">
      <tr v-for="mail in mails" :key="mail.id" class="group">
        <td data-phone="title" class="font-medium wrap-anywhere">
          <RouterLink
            :to="pageOf(mail)"
            class="rounded-sm underline-offset-4 hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link"
          >
            {{ mail.subject }}
          </RouterLink>
        </td>
        <td data-phone="meta" class="font-mono text-xs text-muted wrap-anywhere">{{ mail.slug }}</td>
        <td class="text-muted wrap-anywhere">{{ sender(mail) }}</td>
        <td data-phone="meta" class="whitespace-nowrap text-muted tabular-nums">{{ formatLocalDate(mail.updated_at, locale) }}</td>
        <td data-phone="actions">
          <div class="inline-flex gap-1 @max-3xl:hidden [@media(hover:none)]:hidden">
            <RouterLink
              :to="pageOf(mail)"
              :aria-label="t('mails.editMail', { subject: mail.subject })"
              :title="t('common.edit')"
              :class="rowActionClasses()"
            >
              <PencilSquareIcon class="size-4" aria-hidden="true" />
            </RouterLink>
            <button
              type="button"
              :aria-label="t('mails.deleteMail', { subject: mail.subject })"
              :title="t('common.delete')"
              :class="rowActionClasses(true)"
              @click="remove(mail)"
            >
              <TrashIcon class="size-4" aria-hidden="true" />
            </button>
          </div>
          <RowMenu :label="t('mails.actionsFor', { subject: mail.subject })" :items="rowActions(mail)" />
        </td>
      </tr>
    </AdminTable>
  </div>
</template>
