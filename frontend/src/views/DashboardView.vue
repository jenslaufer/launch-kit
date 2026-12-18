<script setup>
import { ref, computed } from 'vue'
import { RouterLink, useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ArrowRightIcon } from '@heroicons/vue/20/solid'
import PageHeader from '../components/PageHeader.vue'
import StatRow from '../components/StatRow.vue'
import { getUsers } from '../api/users.js'
import { getClients } from '../api/clients.js'
import { listContacts } from '../api/contacts.js'
import { listSegments } from '../api/segments.js'
import { listCampaigns } from '../api/campaigns.js'
import { useTenantData } from '../composables/useTenantData.js'
import { useTenantStore } from '../stores/tenant.js'

const { t } = useI18n()
const route = useRoute()
const tenantStore = useTenantStore()

const users = ref([])
const clients = ref([])
const contacts = ref([])
const segments = ref([])
const campaigns = ref([])

const { loading, error } = useTenantData(
  () => Promise.all([getUsers(), getClients(), listContacts(), listSegments(), listCampaigns()]),
  {
    apply: ([u, c, ct, s, cp]) => {
      users.value = u || []
      clients.value = c || []
      contacts.value = ct || []
      segments.value = s || []
      campaigns.value = cp || []
    },
  },
)

// "—" sits in the same cell as the number, so nothing shifts when data arrives.
const stats = computed(() =>
  Object.entries({
    users: users.value.length,
    admins: users.value.filter((u) => u.role === 'admin').length,
    clients: clients.value.length,
    contacts: contacts.value.length,
    segments: segments.value.length,
    campaigns: campaigns.value.length,
  }).map(([key, count]) => ({ label: t(`dashboard.stats.${key}`), value: loading.value ? '—' : count })),
)

const LINKS = [
  { key: 'users', to: '/users' },
  { key: 'clients', to: '/clients' },
  { key: 'contacts', to: '/contacts' },
  { key: 'campaigns', to: '/campaigns' },
]
</script>

<template>
  <div class="max-w-5xl">
    <PageHeader :title="t(route.meta.titleKey)" :context="tenantStore.currentSlug" />

    <p
      v-if="error"
      role="alert"
      class="mb-6 rounded-(--radius) border border-danger/35 bg-danger/8 px-4 py-3 text-sm text-danger"
    >
      {{ t('dashboard.loadError') }} <span class="break-words">{{ error }}</span>
    </p>

    <StatRow :items="stats" />

    <section aria-labelledby="dashboard-links" class="mt-12 max-w-2xl">
      <h2 id="dashboard-links" class="mb-3 text-xs font-semibold tracking-widest text-muted uppercase">
        {{ t('dashboard.links.title') }}
      </h2>
      <ul class="border-b border-border">
        <li v-for="link in LINKS" :key="link.key" class="border-t border-border">
          <RouterLink
            :to="link.to"
            class="group flex min-h-11 items-center justify-between gap-4 py-4 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
          >
            <span class="min-w-0">
              <span class="block font-semibold">{{ t(`dashboard.links.${link.key}.title`) }}</span>
              <span class="mt-0.5 block text-sm text-muted">{{ t(`dashboard.links.${link.key}.text`) }}</span>
            </span>
            <ArrowRightIcon
              aria-hidden="true"
              class="size-5 shrink-0 text-muted transition-transform duration-150 group-hover:translate-x-0.5 group-hover:text-text motion-reduce:transition-none"
            />
          </RouterLink>
        </li>
      </ul>
    </section>
  </div>
</template>
