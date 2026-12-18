<script setup>
import { ref, computed } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ArrowLeftIcon } from '@heroicons/vue/24/outline'
import PageHeader from '../components/PageHeader.vue'
import BaseButton from '../components/BaseButton.vue'
import BaseSelect from '../components/BaseSelect.vue'
import DetailPageState from '../components/DetailPageState.vue'
import StatRow from '../components/StatRow.vue'
import StatusBadge from '../components/StatusBadge.vue'
import MailPreview from '../components/MailPreview.vue'
import { getCampaign, createCampaign, updateCampaign } from '../api/campaigns.js'
import { listSegments } from '../api/segments.js'
import { listMails } from '../api/mails.js'
import { useToastStore } from '../stores/toast.js'
import { useCrudResource, apiErrorMessage } from '../composables/useCrudResource.js'
import { campaignStatus, useCampaignSend } from '../composables/useCampaignSend.js'
import { useDetailPage } from '../composables/useDetailPage.js'
import { useUnsavedChanges } from '../composables/useUnsavedChanges.js'

// One campaign on its own page. /campaigns/new and a draft open as the
// editor; a campaign that is sending, sent or failed opens read-only with
// its stats and the mail it went out with.
const { t, n, locale } = useI18n()
const route = useRoute()
const router = useRouter()
const toast = useToastStore()
const { saving, submit } = useCrudResource()
const { confirmAndSend } = useCampaignSend()

const campaign = ref(null)
const stats = ref(null)
const mails = ref([])
const segments = ref([])
const form = ref({ mail_id: '', segment_ids: [] })
const mailIdError = ref(false)
const sending = ref(false)

const { id, isNew, state, left, load } = useDetailPage({
  listPath: '/campaigns',
  fetch: (campaignId) => Promise.all([campaignId ? getCampaign(campaignId) : null, listMails(), listSegments()]),
  apply: ([detail, m, s]) => {
    campaign.value = detail?.campaign ?? null
    stats.value = detail?.stats ?? {}
    mails.value = m || []
    segments.value = s || []
    form.value = {
      mail_id: campaign.value?.mail_id || '',
      segment_ids: [...(campaign.value?.segment_ids || [])],
    }
    mailIdError.value = false
    markClean()
  },
  onError: () => toast.add('error', t('campaigns.toast.loadDetailFailed')),
})

const editable = computed(() => isNew.value || campaign.value?.status === 'draft')
const status = computed(() => campaign.value && campaignStatus(campaign.value.status))

// Segment order follows the clicks; only the set counts as a change.
const { markClean } = useUnsavedChanges(
  () => ({ mail_id: form.value.mail_id, segment_ids: [...form.value.segment_ids].sort() }),
  { active: () => state.value === 'ready' && editable.value },
)

const mail = computed(() => {
  const c = campaign.value
  if (!editable.value) return c ? (c.status === 'sent' && c.mail_snapshot) || c.mail || null : null
  return mails.value.find((m) => m.id === form.value.mail_id) || (c?.mail_id === form.value.mail_id && c.mail) || null
})
const showsSnapshot = computed(() => campaign.value?.status === 'sent' && Boolean(campaign.value.mail_snapshot))

const date = (iso) => (iso ? new Intl.DateTimeFormat(locale.value, { dateStyle: 'long' }).format(new Date(iso)) : '—')

const title = computed(() => {
  if (state.value !== 'ready') return t(route.meta.titleKey)
  return isNew.value ? t('campaigns.new') : mail.value?.subject || t(route.meta.titleKey)
})

const context = computed(() => {
  if (state.value !== 'ready') return ''
  const c = campaign.value
  if (!c) return t('campaigns.detail.contextNew')
  if (c.status === 'draft') return t('campaigns.detail.contextDraft', { date: date(c.created_at) })
  if (c.status === 'sending') return t('campaigns.detail.contextSending')
  if (c.status === 'sent') return t('campaigns.detail.contextSent', { date: date(c.sent_at) })
  return t('campaigns.detail.contextFailed')
})

// --- Editor --------------------------------------------------------------

const busy = computed(() => saving.value || sending.value)

const dirty = computed(() => {
  const stored = [...(campaign.value?.segment_ids || [])].sort()
  const chosen = [...form.value.segment_ids].sort()
  return stored.join() !== chosen.join()
})

function toggleSegment(segmentId, checked) {
  const ids = form.value.segment_ids.filter((x) => x !== segmentId)
  form.value.segment_ids = checked ? [...ids, segmentId] : ids
}

async function save() {
  if (!form.value.mail_id) {
    mailIdError.value = true
    return
  }
  const { mail_id, segment_ids } = form.value
  const creating = isNew.value
  const { ok } = await submit(
    () => (creating ? createCampaign({ mail_id, segment_ids }) : updateCampaign(id.value, { segment_ids })),
    {
      success: t(creating ? 'campaigns.toast.created' : 'campaigns.toast.updated'),
      error: t('campaigns.toast.saveFailed'),
      onError: (e) => {
        if (!apiErrorMessage(e, '').includes('mail not found')) return false
        mailIdError.value = true
        toast.add('error', t('campaigns.toast.mailNotFound'))
        return true
      },
    },
  )
  if (ok && !left.value) {
    markClean()
    router.push('/campaigns')
  }
}

async function send() {
  const names = segments.value
    .filter((s) => form.value.segment_ids.includes(s.id))
    .map((s) => s.name)
    .join(', ')
  const segmentIds = form.value.segment_ids
  const changed = dirty.value
  const ok = await confirmAndSend({
    id: id.value,
    subject: mail.value?.subject,
    segments: names || t('campaigns.sendConfirm.selectedSegments'),
    // Busy only once confirmed. Unsaved segment changes go out with the send.
    before: () => {
      sending.value = true
      return changed ? updateCampaign(id.value, { segment_ids: segmentIds }) : undefined
    },
  })
  sending.value = false
  if (ok && !left.value) load()
}

// --- Results -------------------------------------------------------------

// Opens are only recorded for contacts with tracking consent, so the rate is
// measured against consenting recipients; without any, there is no rate.
const consented = computed(() => stats.value?.tracking_consented ?? 0)

const statItems = computed(() => [
  { label: t('campaigns.detail.stats.total'), value: stats.value?.total ?? 0 },
  { label: t('campaigns.detail.stats.sent'), value: stats.value?.sent ?? 0 },
  { label: t('campaigns.detail.stats.opened'), value: consented.value ? stats.value.opened ?? 0 : '—' },
  { label: t('campaigns.detail.stats.failed'), value: stats.value?.failed ?? 0 },
])

const openRate = computed(() =>
  consented.value
    ? new Intl.NumberFormat(locale.value, { style: 'percent', minimumFractionDigits: 1, maximumFractionDigits: 1 }).format(
        (stats.value.opened ?? 0) / consented.value,
      )
    : '—',
)

const legend = 'mb-4 text-xs font-semibold tracking-widest text-muted uppercase'
</script>

<template>
  <div class="max-w-6xl">
    <div class="mb-4 flex min-h-8 flex-wrap items-center justify-between gap-4">
      <RouterLink
        to="/campaigns"
        class="inline-flex min-h-8 items-center gap-2 rounded-(--radius) text-sm font-medium text-muted transition-colors duration-150 hover:text-text focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link motion-reduce:transition-none"
      >
        <ArrowLeftIcon class="size-4" aria-hidden="true" />{{ t('campaigns.detail.back') }}
      </RouterLink>
      <StatusBadge v-if="state === 'ready' && status" :tone="status.tone">{{ t(status.key) }}</StatusBadge>
    </div>

    <PageHeader :title="title" :context="context" />

    <DetailPageState
      v-if="state !== 'ready'"
      :state="state"
      :not-found-title="t('campaigns.detail.notFound.title')"
      :not-found-text="t('campaigns.detail.notFound.text')"
      back-to="/campaigns"
      :back-label="t('campaigns.detail.notFound.back')"
      :error-text="t('campaigns.detail.loadError')"
      @retry="load"
    />

    <!-- Editor: a new campaign or a draft -->
    <div v-else-if="state === 'ready' && editable" class="grid items-start gap-12 xl:grid-cols-[minmax(0,34rem)_minmax(0,1fr)] xl:gap-16">
      <form novalidate @submit.prevent="save">
        <div>
          <BaseSelect
            v-model="form.mail_id"
            :label="t('campaigns.detail.mail')"
            required
            :disabled="busy || !isNew"
            :error="mailIdError ? t('campaigns.detail.mailRequired') : ''"
            @change="mailIdError = false"
          >
            <option value="">{{ t('campaigns.detail.selectMail') }}</option>
            <option v-for="m in mails" :key="m.id" :value="m.id">{{ m.slug }} — {{ m.subject }}</option>
          </BaseSelect>
          <RouterLink
            v-if="isNew"
            to="/mails"
            class="mt-2 inline-block rounded-sm text-sm text-link underline underline-offset-4 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link"
          >
            {{ t('campaigns.detail.createMail') }}
          </RouterLink>
        </div>

        <fieldset class="mt-6 border-t border-border pt-6">
          <legend class="float-left w-full" :class="legend">{{ t('campaigns.detail.segments') }}</legend>
          <ul v-if="segments.length" class="clear-both max-h-80 divide-y divide-border overflow-y-auto border-y border-border">
            <li v-for="seg in segments" :key="seg.id">
              <label class="flex min-h-11 cursor-pointer items-center gap-3 py-2 text-sm has-disabled:cursor-not-allowed">
                <input
                  type="checkbox"
                  :checked="form.segment_ids.includes(seg.id)"
                  :disabled="busy"
                  class="size-4 shrink-0 accent-primary"
                  @change="toggleSegment(seg.id, $event.target.checked)"
                />
                <span class="min-w-0 wrap-anywhere">{{ seg.name }}</span>
                <span class="ml-auto shrink-0 text-muted tabular-nums">
                  {{ t('campaigns.detail.contactCount', { count: seg.contact_count ?? 0 }) }}
                </span>
              </label>
            </li>
          </ul>
          <p v-else class="clear-both text-sm text-muted">{{ t('campaigns.detail.noSegments') }}</p>
        </fieldset>

        <div class="mt-6 flex flex-wrap items-center gap-2 border-t border-border pt-6 max-md:flex-col max-md:items-stretch">
          <BaseButton type="submit" :loading="saving" :disabled="sending">
            {{ isNew ? t('campaigns.detail.create') : t('campaigns.detail.save') }}
          </BaseButton>
          <BaseButton v-if="!isNew" variant="secondary" :loading="sending" :disabled="saving" @click="send">
            {{ t('campaigns.send') }}
          </BaseButton>
          <BaseButton variant="ghost" :disabled="busy" @click="router.push('/campaigns')">
            {{ t('common.cancel') }}
          </BaseButton>
        </div>
      </form>

      <aside aria-labelledby="campaign-preview" class="xl:sticky xl:top-6">
        <h2 id="campaign-preview" :class="legend">{{ t('campaigns.detail.preview') }}</h2>
        <MailPreview v-if="mail" :mail="mail" />
        <p v-else class="rounded-(--radius) border border-dashed border-border-strong px-5 py-12 text-center text-sm text-muted">
          {{ t('campaigns.detail.previewEmpty') }}
        </p>
        <p class="mt-3 text-xs text-muted">{{ t('campaigns.detail.previewNote') }}</p>
      </aside>
    </div>

    <!-- Read-only: sending, sent or failed -->
    <div v-else-if="state === 'ready'" class="grid gap-12">
      <section aria-labelledby="campaign-results">
        <h2 id="campaign-results" class="sr-only">{{ t('campaigns.detail.results') }}</h2>
        <StatRow :items="statItems" />
        <div v-if="stats?.sent > 0" class="mt-4 grid gap-1 text-sm text-muted">
          <i18n-t keypath="campaigns.detail.openRate" tag="p">
            <template #rate><span class="font-semibold text-text tabular-nums">{{ openRate }}</span></template>
          </i18n-t>
          <p>{{ t('campaigns.detail.trackingConsent', { count: n(consented), sent: n(stats.sent) }) }}</p>
          <p v-if="!consented">{{ t('campaigns.detail.trackingOff') }}</p>
        </div>
      </section>

      <section v-if="mail" aria-labelledby="campaign-mail" class="max-w-3xl">
        <h2 id="campaign-mail" :class="legend">{{ t('campaigns.detail.mail') }}</h2>
        <p v-if="showsSnapshot" class="mb-3 text-sm text-muted">{{ t('campaigns.detail.snapshot') }}</p>
        <MailPreview :mail="mail" />
      </section>
    </div>
  </div>
</template>
