<script setup>
import { ref, computed } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ChartBarIcon, PaperAirplaneIcon, PencilSquareIcon, PlusIcon, TrashIcon } from '@heroicons/vue/24/outline'
import PageHeader from '../components/PageHeader.vue'
import BaseButton from '../components/BaseButton.vue'
import AdminTable from '../components/AdminTable.vue'
import EmptyState from '../components/EmptyState.vue'
import LoadError from '../components/LoadError.vue'
import RowMenu from '../components/RowMenu.vue'
import StatusBadge from '../components/StatusBadge.vue'
import { listCampaigns, deleteCampaign } from '../api/campaigns.js'
import { useToastStore } from '../stores/toast.js'
import { useTenantStore } from '../stores/tenant.js'
import { useCrudResource } from '../composables/useCrudResource.js'
import { useTenantData } from '../composables/useTenantData.js'
import { campaignStatus, useCampaignSend } from '../composables/useCampaignSend.js'
import { rowActionClasses } from '../components/rowAction.js'
import { formatLocalDate } from '../utils/formatDate.js'

// The campaign list. Editing and results live on the campaign's own page
// (CampaignDetailView); a draft can still be sent or deleted from its row.
const { t, locale } = useI18n()
const route = useRoute()
const router = useRouter()
const toast = useToastStore()
const tenantStore = useTenantStore()
const { remove: runDelete } = useCrudResource()
const { confirmAndSend } = useCampaignSend()

const campaigns = ref([])

const columns = computed(() => [
  { label: t('campaigns.columns.subject'), skeleton: 'w-40' },
  { label: t('campaigns.columns.from'), skeleton: 'w-32' },
  { label: t('campaigns.columns.status'), skeleton: 'w-16' },
  { label: t('campaigns.columns.recipients'), skeleton: 'w-12' },
  { label: t('campaigns.columns.opened'), skeleton: 'w-12' },
  { label: t('campaigns.columns.sentAt'), skeleton: 'w-20' },
  { label: '' },
])

const { loading, error, reload } = useTenantData(listCampaigns, {
  apply: (c) => {
    campaigns.value = c || []
  },
  onError: () => toast.add('error', t('campaigns.toast.loadFailed')),
})

const noCampaigns = computed(() => !loading.value && !error.value && campaigns.value.length === 0)

const context = computed(() => {
  const tenant = tenantStore.currentSlug
  return tenant ? t('campaigns.context', { tenant }) : ''
})

const pageOf = (campaign) => `/campaigns/${campaign.id}`
const openNew = () => router.push('/campaigns/new')

function rowActions(campaign) {
  const open = () => router.push(pageOf(campaign))
  if (campaign.status !== 'draft') return [{ label: t('campaigns.stats'), icon: ChartBarIcon, onSelect: open }]
  return [
    { label: t('campaigns.send'), icon: PaperAirplaneIcon, onSelect: () => send(campaign) },
    { label: t('common.edit'), icon: PencilSquareIcon, onSelect: open },
    { label: t('common.delete'), icon: TrashIcon, danger: true, onSelect: () => remove(campaign) },
  ]
}

async function send(campaign) {
  // The list endpoint returns no segment ids, so the confirm cannot name them.
  const ok = await confirmAndSend({
    id: campaign.id,
    subject: campaign.subject,
    segments: t('campaigns.sendConfirm.selectedSegments'),
  })
  if (ok) campaign.status = 'sending'
}

async function remove(campaign) {
  const ok = await runDelete(() => deleteCampaign(campaign.id), {
    confirm: {
      title: t('campaigns.deleteConfirm.title', { subject: campaign.subject }),
      description: t('campaigns.deleteConfirm.text'),
    },
    success: t('campaigns.toast.deleted'),
    error: t('campaigns.toast.deleteFailed'),
  })
  if (ok) campaigns.value = campaigns.value.filter((c) => c.id !== campaign.id)
}
</script>

<template>
  <div class="max-w-6xl">
    <PageHeader :title="t(route.meta.titleKey)" :context="context">
      <template v-if="!noCampaigns && !error" #actions>
        <BaseButton data-testid="new-campaign-btn" @click="openNew">
          <PlusIcon class="size-4 shrink-0 max-md:hidden" aria-hidden="true" />{{ t('campaigns.new') }}
        </BaseButton>
      </template>
    </PageHeader>

    <LoadError v-if="error" :text="t('campaigns.loadError')" @retry="reload" />

    <div v-else-if="noCampaigns" class="border-t border-text">
      <EmptyState :title="t('campaigns.empty.title')" :text="t('campaigns.empty.text')">
        <template #action>
          <BaseButton data-testid="new-campaign-btn" @click="openNew">
            <PlusIcon class="size-4 shrink-0" aria-hidden="true" />{{ t('campaigns.new') }}
          </BaseButton>
        </template>
      </EmptyState>
    </div>

    <AdminTable v-else :columns="columns" :loading="loading" :skeleton-rows="4">
      <tr v-for="campaign in campaigns" :key="campaign.id" class="group">
        <td data-phone="title" class="font-medium wrap-anywhere">
          <RouterLink
            :to="pageOf(campaign)"
            class="rounded-sm underline-offset-4 hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link"
          >
            {{ campaign.subject }}
          </RouterLink>
        </td>
        <td class="text-muted">
          <span class="block">{{ campaign.from_name }}</span>
          <span class="block text-xs wrap-anywhere">{{ campaign.from_email }}</span>
        </td>
        <td data-phone="meta">
          <StatusBadge :tone="campaignStatus(campaign.status).tone">
            {{ t(campaignStatus(campaign.status).key) }}
          </StatusBadge>
        </td>
        <td class="text-muted tabular-nums">{{ campaign.total ?? '—' }}</td>
        <td class="text-muted tabular-nums">{{ campaign.tracking_consented ? campaign.opened : '—' }}</td>
        <td data-phone="meta" class="whitespace-nowrap text-muted tabular-nums">{{ formatLocalDate(campaign.sent_at, locale) }}</td>
        <td data-phone="actions">
          <div class="inline-flex gap-1 @max-3xl:hidden [@media(hover:none)]:hidden">
            <template v-if="campaign.status === 'draft'">
              <button
                type="button"
                :aria-label="t('campaigns.sendCampaign', { subject: campaign.subject })"
                :title="t('campaigns.send')"
                :class="rowActionClasses()"
                @click="send(campaign)"
              >
                <PaperAirplaneIcon class="size-4" aria-hidden="true" />
              </button>
              <RouterLink
                :to="pageOf(campaign)"
                :aria-label="t('campaigns.editCampaign', { subject: campaign.subject })"
                :title="t('common.edit')"
                :class="rowActionClasses()"
              >
                <PencilSquareIcon class="size-4" aria-hidden="true" />
              </RouterLink>
              <button
                type="button"
                :aria-label="t('campaigns.deleteCampaign', { subject: campaign.subject })"
                :title="t('common.delete')"
                :class="rowActionClasses(true)"
                @click="remove(campaign)"
              >
                <TrashIcon class="size-4" aria-hidden="true" />
              </button>
            </template>
            <RouterLink
              v-else
              :to="pageOf(campaign)"
              :aria-label="t('campaigns.statsFor', { subject: campaign.subject })"
              :title="t('campaigns.stats')"
              :class="rowActionClasses()"
            >
              <ChartBarIcon class="size-4" aria-hidden="true" />
            </RouterLink>
          </div>
          <RowMenu :label="t('campaigns.actionsFor', { subject: campaign.subject })" :items="rowActions(campaign)" />
        </td>
      </tr>
    </AdminTable>
  </div>
</template>
