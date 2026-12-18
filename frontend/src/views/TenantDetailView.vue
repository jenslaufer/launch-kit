<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { RouterLink, useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ArrowLeftIcon } from '@heroicons/vue/24/outline'
import PageHeader from '../components/PageHeader.vue'
import BaseButton from '../components/BaseButton.vue'
import BaseInput from '../components/BaseInput.vue'
import BaseToggle from '../components/BaseToggle.vue'
import DetailPageState from '../components/DetailPageState.vue'
import { getTenant, updateTenant } from '../api/tenants.js'
import { useToastStore } from '../stores/toast.js'

// One tenant's settings on a full page, grouped by hairlines like
// SettingsView. Tenants are platform records, so a tenant switch in the
// sidebar does not touch this page.
const { t, locale } = useI18n()
const route = useRoute()
const toast = useToastStore()

const state = ref('loading') // loading | ready | notFound | error
const saving = ref(false)
const tenant = ref(null)

const form = ref({
  name: '',
  registration_enabled: false,
  smtp_host: '',
  smtp_port: '',
  smtp_user: '',
  smtp_password: '',
  smtp_from: '',
  smtp_from_name: '',
  smtp_rate_ms: '',
})

const passwordChanged = ref(false)
const hasPassword = ref(false)

const sectionClass = 'mb-10 grid gap-6 border-t border-border pt-6'
const headingClass = 'text-xs font-semibold tracking-widest text-muted uppercase'

let left = false
onBeforeUnmount(() => {
  left = true
})

async function load() {
  state.value = 'loading'
  try {
    const data = await getTenant(route.params.id)
    if (left) return
    tenant.value = data
    form.value = {
      name: data.name,
      registration_enabled: data.registration_enabled,
      smtp_host: data.smtp?.smtp_host || '',
      smtp_port: data.smtp?.smtp_port || '',
      smtp_user: data.smtp?.smtp_user || '',
      smtp_password: '',
      smtp_from: data.smtp?.smtp_from || '',
      smtp_from_name: data.smtp?.smtp_from_name || '',
      smtp_rate_ms: data.smtp?.smtp_rate_ms ? String(data.smtp.smtp_rate_ms) : '',
    }
    // If any SMTP field is set, the password is configured
    hasPassword.value = !!(data.smtp?.smtp_host || data.smtp?.smtp_user)
    state.value = 'ready'
  } catch (e) {
    if (left) return
    // 400 is the backend's answer to an id that is not a UUID.
    state.value = [400, 404].includes(e?.response?.status) ? 'notFound' : 'error'
  }
}

onMounted(load)

const title = computed(() => (state.value === 'ready' && tenant.value.name) || t(route.meta.titleKey))

const created = computed(() =>
  tenant.value?.created_at
    ? new Intl.DateTimeFormat(locale.value, { dateStyle: 'medium', timeStyle: 'short' }).format(new Date(tenant.value.created_at))
    : '—',
)

function onPasswordInput(val) {
  form.value.smtp_password = val
  passwordChanged.value = true
}

async function save() {
  saving.value = true
  try {
    const body = {
      name: form.value.name,
      registration_enabled: form.value.registration_enabled,
      smtp: {
        smtp_host: form.value.smtp_host,
        smtp_port: form.value.smtp_port,
        smtp_user: form.value.smtp_user,
        smtp_from: form.value.smtp_from,
        smtp_from_name: form.value.smtp_from_name,
        smtp_rate_ms: parseInt(form.value.smtp_rate_ms) || 0,
      },
    }
    // Only send password if user actually changed it
    if (passwordChanged.value) {
      body.smtp.smtp_password = form.value.smtp_password
    }

    const updated = await updateTenant(route.params.id, body)
    tenant.value = updated
    hasPassword.value = !!(updated.smtp?.smtp_host || updated.smtp?.smtp_user)
    passwordChanged.value = false
    form.value.smtp_password = ''
    toast.add('success', t('tenantDetail.toast.saved'))
  } catch (e) {
    toast.add('error', e.response?.data?.error_description || t('tenantDetail.toast.saveFailed'))
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <div class="max-w-2xl">
    <div class="mb-4 flex min-h-8 items-center">
      <RouterLink
        to="/tenants"
        :aria-label="t('tenantDetail.backLabel')"
        class="inline-flex min-h-8 items-center gap-2 rounded-(--radius) text-sm font-medium text-muted transition-colors duration-150 hover:text-text focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link motion-reduce:transition-none"
      >
        <ArrowLeftIcon class="size-4" aria-hidden="true" />{{ t('tenantDetail.back') }}
      </RouterLink>
    </div>

    <PageHeader :title="title" :context="state === 'ready' ? t('tenantDetail.context') : ''" />

    <DetailPageState
      v-if="state !== 'ready'"
      :state="state"
      :not-found-title="t('tenantDetail.notFound.title')"
      :not-found-text="t('tenantDetail.notFound.text')"
      back-to="/tenants"
      :back-label="t('tenantDetail.notFound.back')"
      :error-text="t('tenantDetail.loadError')"
      @retry="load"
    />

    <form v-else novalidate @submit.prevent="save">
      <section aria-labelledby="tenant-general" :class="sectionClass">
        <h2 id="tenant-general" :class="headingClass">{{ t('tenantDetail.general') }}</h2>

        <BaseInput v-model="form.name" :label="t('tenantDetail.name')" :placeholder="t('tenantDetail.namePlaceholder')" />

        <dl class="grid gap-x-6 gap-y-5 sm:grid-cols-2">
          <div class="grid gap-1.5">
            <dt class="text-sm font-medium">{{ t('tenantDetail.slug') }}</dt>
            <dd>
              <code data-testid="tenant-slug" class="font-mono text-sm wrap-anywhere">{{ tenant.slug }}</code>
            </dd>
          </div>
          <div class="grid gap-1.5">
            <dt class="text-sm font-medium">{{ t('tenantDetail.created') }}</dt>
            <dd class="text-sm text-muted tabular-nums">{{ created }}</dd>
          </div>
        </dl>

        <BaseToggle v-model="form.registration_enabled" :label="t('tenantDetail.registration')" />
      </section>

      <section aria-labelledby="tenant-smtp" :class="sectionClass">
        <h2 id="tenant-smtp" :class="headingClass">{{ t('tenantDetail.smtp') }}</h2>

        <div class="grid gap-6 sm:grid-cols-[minmax(0,1fr)_8rem]">
          <BaseInput v-model="form.smtp_host" :label="t('tenantDetail.host')" :placeholder="t('tenantDetail.hostPlaceholder')" />
          <BaseInput v-model="form.smtp_port" :label="t('tenantDetail.port')" placeholder="587" />
        </div>

        <div class="grid gap-6 sm:grid-cols-2">
          <BaseInput v-model="form.smtp_user" :label="t('tenantDetail.user')" :placeholder="t('tenantDetail.userPlaceholder')" />
          <BaseInput
            :label="t('tenantDetail.password')"
            type="password"
            :model-value="form.smtp_password"
            :placeholder="hasPassword ? '••••••••' : ''"
            @update:model-value="onPasswordInput"
          />
        </div>

        <div class="grid gap-6 sm:grid-cols-2">
          <BaseInput v-model="form.smtp_from" :label="t('tenantDetail.from')" :placeholder="t('tenantDetail.fromPlaceholder')" />
          <BaseInput
            v-model="form.smtp_from_name"
            :label="t('tenantDetail.fromName')"
            :placeholder="t('tenantDetail.fromNamePlaceholder')"
          />
        </div>

        <div class="max-w-48">
          <BaseInput v-model="form.smtp_rate_ms" :label="t('tenantDetail.rate')" placeholder="100" />
        </div>
      </section>

      <div class="border-t border-border pt-6 max-md:*:w-full">
        <BaseButton type="submit" :loading="saving">{{ t('common.save') }}</BaseButton>
      </div>
    </form>
  </div>
</template>
