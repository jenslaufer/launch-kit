<script setup>
import { ref, computed } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  CheckIcon,
  ChevronDownIcon,
  MagnifyingGlassIcon,
  TrashIcon,
  UserCircleIcon,
} from '@heroicons/vue/24/outline'
import PageHeader from '../components/PageHeader.vue'
import RoleBadge from '../components/RoleBadge.vue'
import AdminTable from '../components/AdminTable.vue'
import EmptyState from '../components/EmptyState.vue'
import LoadError from '../components/LoadError.vue'
import RowMenu from '../components/RowMenu.vue'
import { fieldClasses } from '../components/field.js'
import { rowActionClasses } from '../components/rowAction.js'
import { getUsers, updateUser, deleteUser } from '../api/users.js'
import { useToastStore } from '../stores/toast.js'
import { useTenantStore } from '../stores/tenant.js'
import { useCrudResource } from '../composables/useCrudResource.js'
import { useTenantData } from '../composables/useTenantData.js'
import { formatLocalDate } from '../utils/formatDate.js'

// Users sign up themselves, so there is no create action. Name and role are
// edited inline in the row: one click on the name, two clicks for a role (the
// Role button, then the role). On phones and touch screens the role change and
// delete sit in the RowMenu.
const ROLES = ['user', 'admin']

const { t, locale } = useI18n()
const route = useRoute()
const toast = useToastStore()
const tenantStore = useTenantStore()
const { remove: runDelete } = useCrudResource()

const users = ref([])
const search = ref('')
const openDropdown = ref(null)
const editingName = ref(null)
const editNameValue = ref('')

const columns = computed(() => [
  { label: t('users.columns.email'), skeleton: 'w-40' },
  { label: t('users.columns.name'), skeleton: 'w-24' },
  { label: t('users.columns.role'), skeleton: 'w-16' },
  { label: t('users.columns.created'), skeleton: 'w-20' },
  { label: '' },
])

const { loading, error, reload } = useTenantData(() => getUsers().then((u) => u || []), {
  apply: (u) => {
    users.value = u
  },
  onError: () => toast.add('error', t('users.toast.loadFailed')),
})

const filtered = computed(() => {
  const q = search.value.toLowerCase()
  if (!q) return users.value
  return users.value.filter(
    (u) => u.email.toLowerCase().includes(q) || u.name?.toLowerCase().includes(q),
  )
})

const noUsers = computed(() => !loading.value && !error.value && users.value.length === 0)
const noResults = computed(() => !loading.value && !noUsers.value && filtered.value.length === 0)
const context = computed(() =>
  tenantStore.currentSlug ? t('users.context', { tenant: tenantStore.currentSlug }) : '',
)

function rowActions(user) {
  return [
    ...ROLES.filter((role) => role !== user.role).map((role) => ({
      label: t('users.setRole', { role }),
      icon: UserCircleIcon,
      onSelect: () => changeRole(user, role),
    })),
    { label: t('common.delete'), icon: TrashIcon, danger: true, onSelect: () => remove(user) },
  ]
}

function toggleDropdown(id) {
  openDropdown.value = openDropdown.value === id ? null : id
}

function closeDropdown(event) {
  openDropdown.value = null
  event.currentTarget.querySelector('[data-testid="role-btn"]')?.focus()
}

function replaceUser(updated) {
  const idx = users.value.findIndex((u) => u.id === updated.id)
  if (idx !== -1) users.value[idx] = updated
}

function startEditName(user) {
  editingName.value = user.id
  editNameValue.value = user.name || ''
}

function cancelEditName() {
  editingName.value = null
  editNameValue.value = ''
}

async function saveEditName(user) {
  const newName = editNameValue.value.trim()
  editingName.value = null
  if (!newName || newName === user.name) return
  try {
    replaceUser(await updateUser(user.id, { name: newName, role: user.role }))
    toast.add('success', t('users.toast.nameUpdated'))
  } catch {
    toast.add('error', t('users.toast.nameFailed'))
  }
}

async function changeRole(user, role) {
  openDropdown.value = null
  if (user.role === role) return
  try {
    replaceUser(await updateUser(user.id, { role }))
    toast.add('success', t('users.toast.roleUpdated', { role }))
  } catch {
    toast.add('error', t('users.toast.roleFailed'))
  }
}

async function remove(user) {
  const ok = await runDelete(() => deleteUser(user.id), {
    confirm: {
      title: t('users.deleteConfirm.title', { email: user.email }),
      description: t('users.deleteConfirm.text'),
    },
    success: t('users.toast.deleted'),
    error: t('users.toast.deleteFailed'),
  })
  if (!ok) return
  users.value = users.value.filter((u) => u.id !== user.id)
}
</script>

<template>
  <div class="max-w-5xl">
    <PageHeader :title="t(route.meta.titleKey)" :context="context" />

    <LoadError v-if="error" :text="t('users.loadError')" @retry="reload" />

    <div v-else-if="noUsers" class="border-t border-text">
      <EmptyState :title="t('users.empty.title')" :text="t('users.empty.text')" />
    </div>

    <template v-else>
      <div class="relative mb-4 max-w-sm max-md:max-w-none">
        <MagnifyingGlassIcon
          class="pointer-events-none absolute top-1/2 left-3.5 size-4 -translate-y-1/2 text-muted"
          aria-hidden="true"
        />
        <input
          v-model="search"
          type="search"
          :aria-label="t('users.searchLabel')"
          :placeholder="t('users.searchPlaceholder')"
          :class="[fieldClasses(), 'min-h-11 py-2 pr-3.5 pl-10 text-base md:text-sm']"
        />
      </div>

      <p v-if="noResults" data-testid="no-results" role="status" class="border-t border-text py-4 text-muted">
        {{ t('users.noResults', { query: search }) }}
      </p>

      <!-- overflow visible: the role dropdown must escape the table. -->
      <AdminTable v-else :columns="columns" :loading="loading" :skeleton-rows="4" :overflow-hidden="false">
        <tr v-for="user in filtered" :key="user.id" class="group">
          <td data-phone="title" class="font-medium wrap-anywhere">{{ user.email }}</td>
          <td data-phone="meta" class="text-muted" @click="editingName !== user.id && startEditName(user)">
            <input
              v-if="editingName === user.id"
              v-model="editNameValue"
              type="text"
              :aria-label="t('users.nameLabel', { email: user.email })"
              :class="[fieldClasses(), 'min-h-9 px-2.5 py-1 text-base md:text-sm']"
              @keydown.enter="saveEditName(user)"
              @keydown.escape="cancelEditName"
              @blur="saveEditName(user)"
              @vue:mounted="({ el }) => el.focus()"
            />
            <button
              v-else
              type="button"
              :aria-label="t('users.editName', { email: user.email, name: user.name || '—' })"
              class="cursor-text rounded-sm text-left wrap-anywhere decoration-border-strong underline-offset-4 hover:text-text hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link"
            >
              {{ user.name || '—' }}
            </button>
          </td>
          <td data-phone="meta"><RoleBadge :role="user.role" /></td>
          <td class="whitespace-nowrap text-muted tabular-nums">{{ formatLocalDate(user.created_at, locale) }}</td>
          <td data-phone="actions">
            <div data-inline-actions class="inline-flex items-center gap-1 @max-3xl:hidden [@media(hover:none)]:hidden">
              <div class="relative" @keydown.escape="closeDropdown">
                <button
                  type="button"
                  data-testid="role-btn"
                  :aria-label="t('users.roleFor', { email: user.email })"
                  aria-haspopup="menu"
                  :aria-expanded="openDropdown === user.id ? 'true' : 'false'"
                  :aria-controls="openDropdown === user.id ? `role-menu-${user.id}` : undefined"
                  class="inline-flex min-h-9 items-center gap-1 rounded-(--radius) border border-border-strong bg-surface px-3 text-sm transition-colors duration-150 hover:border-muted focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link motion-reduce:transition-none"
                  @click="toggleDropdown(user.id)"
                >
                  {{ t('users.role') }}
                  <ChevronDownIcon class="size-3.5 shrink-0 text-muted" aria-hidden="true" />
                </button>
                <div
                  v-if="openDropdown === user.id"
                  :id="`role-menu-${user.id}`"
                  role="menu"
                  :aria-label="t('users.roleFor', { email: user.email })"
                  :class="[
                    'absolute right-0 z-10 grid w-36 gap-px rounded-(--radius) border border-border bg-surface p-1 text-left text-text shadow-overlay',
                    user === filtered[filtered.length - 1] ? 'bottom-full mb-1' : 'top-full mt-1',
                  ]"
                >
                  <button
                    v-for="role in ROLES"
                    :key="role"
                    type="button"
                    role="menuitemradio"
                    :aria-checked="user.role === role ? 'true' : 'false'"
                    :class="[
                      'flex min-h-10 w-full items-center justify-between gap-2 rounded-md px-3 text-sm transition-colors duration-150 hover:bg-bg focus-visible:bg-bg focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-link motion-reduce:transition-none',
                      user.role === role && 'font-semibold',
                    ]"
                    @click="changeRole(user, role)"
                  >
                    {{ role }}
                    <CheckIcon v-if="user.role === role" class="size-4 shrink-0" aria-hidden="true" />
                  </button>
                </div>
              </div>
              <button
                type="button"
                data-testid="delete-btn"
                :aria-label="t('users.deleteUser', { email: user.email })"
                :title="t('common.delete')"
                :class="rowActionClasses(true)"
                @click="remove(user)"
              >
                <TrashIcon class="size-4" aria-hidden="true" />
              </button>
            </div>
            <RowMenu :label="t('users.actionsFor', { email: user.email })" :items="rowActions(user)" />
          </td>
        </tr>
      </AdminTable>
    </template>
  </div>
</template>
