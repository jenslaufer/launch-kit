<script setup>
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  Squares2X2Icon,
  UsersIcon,
  CpuChipIcon,
  ArrowRightStartOnRectangleIcon,
  Cog6ToothIcon,
  EnvelopeIcon,
  TagIcon,
  InboxIcon,
  MegaphoneIcon,
  BuildingOfficeIcon,
  BoltIcon,
  SwatchIcon,
  ChevronUpDownIcon,
  XMarkIcon,
} from '@heroicons/vue/24/outline'
import { ExclamationTriangleIcon } from '@heroicons/vue/16/solid'
import { useAuthStore } from '../stores/auth.js'
import { useTenantStore } from '../stores/tenant.js'
import { getBackendCommit } from '../api/version.js'

// The sidebar on the page background. Below 48rem it is the
// drawer that AppLayout opens through `open`.
const props = defineProps({ open: Boolean })
const emit = defineEmits(['close'])

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const tenantStore = useTenantStore()

const SECTIONS = [
  {
    key: 'iam',
    items: [
      { key: 'dashboard', to: '/dashboard', icon: Squares2X2Icon },
      { key: 'users', to: '/users', icon: UsersIcon },
      { key: 'clients', to: '/clients', icon: CpuChipIcon },
      { key: 'branding', to: '/branding', icon: SwatchIcon },
    ],
  },
  {
    key: 'marketing',
    items: [
      { key: 'contacts', to: '/contacts', icon: EnvelopeIcon },
      { key: 'segments', to: '/segments', icon: TagIcon },
      { key: 'mails', to: '/mails', icon: InboxIcon },
      { key: 'campaigns', to: '/campaigns', icon: MegaphoneIcon },
      { key: 'flows', to: '/flows', icon: BoltIcon },
    ],
  },
  { key: 'platform', platformOnly: true, items: [{ key: 'tenants', to: '/tenants', icon: BuildingOfficeIcon }] },
]
const sections = computed(() => SECTIONS.filter((s) => !s.platformOnly || tenantStore.isPlatformAdmin))

// A list item stays marked on its detail pages (/tenants/:id).
const isActive = (path) => route.path === path || route.path.startsWith(`${path}/`)

const itemClass = (active) => [
  'relative flex min-h-9 items-center gap-3 rounded-md px-3 text-sm max-md:min-h-11 max-md:text-base',
  'transition-colors duration-150 hover:bg-surface hover:text-text motion-reduce:transition-none',
  'focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary',
  active
    ? 'font-semibold text-text before:absolute before:top-1/2 before:-left-3 before:h-4 before:w-[3px] before:-translate-y-1/2 before:rounded-r-sm before:bg-primary'
    : 'text-muted',
]

const currentTenantName = computed(() => {
  const slug = tenantStore.currentSlug
  return tenantStore.tenants.find((tenant) => tenant.slug === slug)?.name || slug
})

// Build commits, so an admin sees at a glance which code runs and whether
// frontend and backend come from the same deploy.
const frontendCommit = import.meta.env.VITE_COMMIT || 'dev'
const backendCommit = ref('')
// An unreachable backend is not a partial deploy, so 'unknown' is never flagged.
const commitsDiffer = computed(
  () => !['', 'unknown'].includes(backendCommit.value) && backendCommit.value !== frontendCommit,
)
onMounted(async () => {
  try {
    backendCommit.value = (await getBackendCommit()) || 'unknown'
  } catch {
    backendCommit.value = 'unknown'
  }
})

// Opening the drawer moves focus into it; AppLayout returns it on close.
const closeButton = ref(null)
watch(
  () => props.open,
  async (open) => {
    if (!open) return
    await nextTick()
    closeButton.value?.focus()
  },
)

function logout() {
  emit('close')
  auth.logout()
  router.push('/login')
}
</script>

<template>
  <aside
    id="app-sidebar"
    :aria-label="t('shell.sidebar')"
    :class="[
      'flex w-60 shrink-0 flex-col overflow-y-auto border-r border-border bg-bg px-3 pt-5 pb-4',
      'max-md:fixed max-md:inset-y-0 max-md:left-0 max-md:z-50 max-md:w-[min(20rem,86%)] max-md:pt-2',
      'max-md:motion-safe:transition-[translate,visibility] max-md:duration-300 max-md:ease-[cubic-bezier(0.32,0.72,0,1)]',
      open ? 'max-md:shadow-overlay' : 'max-md:invisible max-md:-translate-x-full',
    ]"
  >
    <div class="flex items-center gap-1 pb-6 max-md:pt-2">
      <!-- Tenant: a switcher for platform admins, the own tenant for everyone else.
           The native select lies invisibly over the label, so it keeps the
           platform's picker on phones and stays a plain select for tests. -->
      <div
        v-if="tenantStore.isPlatformAdmin || tenantStore.currentSlug"
        :class="[
          'relative flex min-h-12 min-w-0 flex-1 items-center gap-3 rounded-(--radius) px-2 py-1',
          tenantStore.isPlatformAdmin &&
            'transition-colors duration-150 focus-within:outline-2 focus-within:outline-offset-2 focus-within:outline-primary hover:bg-surface motion-reduce:transition-none',
        ]"
      >
        <span
          aria-hidden="true"
          class="grid size-8 shrink-0 place-items-center rounded-md border border-border-strong text-sm font-semibold lowercase"
        >{{ currentTenantName.charAt(0) }}</span>
        <span class="grid min-w-0 flex-1 leading-tight">
          <span data-testid="tenant-name" class="truncate font-semibold tracking-tight" :title="currentTenantName">
            {{ currentTenantName }}
          </span>
          <span class="text-xs text-muted">{{ t('shell.tenant') }}</span>
        </span>
        <template v-if="tenantStore.isPlatformAdmin">
          <ChevronUpDownIcon class="size-4 shrink-0 text-muted" aria-hidden="true" />
          <select
            :value="tenantStore.currentSlug"
            :aria-label="t('shell.switchTenant')"
            :title="currentTenantName"
            class="absolute inset-0 size-full cursor-pointer appearance-none text-base opacity-0"
            @change="tenantStore.select($event.target.value)"
          >
            <option v-for="tenant in tenantStore.tenants" :key="tenant.slug" :value="tenant.slug">
              {{ tenant.name }}
            </option>
          </select>
        </template>
      </div>
      <button
        ref="closeButton"
        type="button"
        :aria-label="t('shell.closeNav')"
        class="ml-auto grid size-11 shrink-0 place-items-center rounded-(--radius) text-text hover:bg-surface focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary md:hidden"
        @click="emit('close')"
      >
        <XMarkIcon class="size-5" aria-hidden="true" />
      </button>
    </div>

    <nav class="grid flex-1 content-start gap-6" :aria-label="t('shell.sections')">
      <div v-for="section in sections" :key="section.key">
        <p :id="`nav-${section.key}`" class="px-3 pb-2 text-xs font-semibold tracking-widest text-muted uppercase">
          {{ t(`nav.${section.key}`) }}
        </p>
        <ul :aria-labelledby="`nav-${section.key}`" class="grid gap-px">
          <li v-for="item in section.items" :key="item.to">
            <RouterLink
              :to="item.to"
              :aria-current="isActive(item.to) ? 'page' : undefined"
              :class="itemClass(isActive(item.to))"
              @click="emit('close')"
            >
              <component :is="item.icon" class="size-5 shrink-0 text-muted" aria-hidden="true" />
              <span class="truncate">{{ t(`nav.${item.key}`) }}</span>
            </RouterLink>
          </li>
        </ul>
      </div>
    </nav>

    <div class="mt-8 grid gap-px border-t border-border pt-4">
      <p data-testid="who" class="grid px-3 pb-3 leading-snug">
        <span class="text-sm font-medium break-all">{{ auth.adminEmail }}</span>
        <span class="text-xs text-muted">
          {{ t(tenantStore.isPlatformAdmin ? 'shell.platformAdmin' : 'shell.tenantAdmin') }}
        </span>
      </p>
      <RouterLink
        to="/settings"
        :aria-current="isActive('/settings') ? 'page' : undefined"
        :class="itemClass(isActive('/settings'))"
        @click="emit('close')"
      >
        <Cog6ToothIcon class="size-5 shrink-0 text-muted" aria-hidden="true" />
        <span class="truncate">{{ t('nav.settings') }}</span>
      </RouterLink>
      <button type="button" :class="[itemClass(false), 'w-full text-left']" @click="logout">
        <ArrowRightStartOnRectangleIcon class="size-5 shrink-0 text-muted" aria-hidden="true" />
        <span class="truncate">{{ t('nav.signOut') }}</span>
      </button>

      <div class="grid gap-1 px-3 pt-3 text-xs text-muted">
        <span class="flex items-center gap-2">
          <img src="/favicon.svg" alt="" class="size-5 shrink-0" />
          {{ t('shell.brand') }}
        </span>
        <!-- Platform admins reach the styleguide through the build commit. -->
        <component
          :is="tenantStore.isPlatformAdmin ? RouterLink : 'p'"
          v-bind="tenantStore.isPlatformAdmin ? { to: '/styleguide' } : {}"
          data-testid="build-commits"
          :title="commitsDiffer ? t('shell.commitsDiffer') : undefined"
          :class="[
            'font-mono text-[0.6875rem] tracking-wide break-all',
            commitsDiffer ? 'text-warning' : 'text-muted',
            tenantStore.isPlatformAdmin &&
              'rounded-sm underline-offset-2 hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary',
          ]"
          @click="tenantStore.isPlatformAdmin && emit('close')"
        >{{ t('shell.commits', { frontend: frontendCommit, backend: backendCommit || '…' }) }}</component>
        <p v-if="commitsDiffer" data-testid="commits-differ" class="flex items-center gap-1 text-warning">
          <ExclamationTriangleIcon class="size-3.5 shrink-0" aria-hidden="true" />
          {{ t('shell.commitsDifferShort') }}
        </p>
      </div>
    </div>
  </aside>
</template>
