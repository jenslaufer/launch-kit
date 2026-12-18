<script setup>
import { ref, computed } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ArrowLeftIcon } from '@heroicons/vue/24/outline'
import PageHeader from '../components/PageHeader.vue'
import BaseButton from '../components/BaseButton.vue'
import BaseInput from '../components/BaseInput.vue'
import BaseTextarea from '../components/BaseTextarea.vue'
import AdminTable from '../components/AdminTable.vue'
import DetailPageState from '../components/DetailPageState.vue'
import StatusBadge from '../components/StatusBadge.vue'
import { getFlow, createFlow, updateFlow } from '../api/flows.js'
import { useToastStore } from '../stores/toast.js'
import { useCrudResource } from '../composables/useCrudResource.js'
import { useDetailPage } from '../composables/useDetailPage.js'
import { useUnsavedChanges } from '../composables/useUnsavedChanges.js'
import { formatLocalDate } from '../utils/formatDate.js'
import { flowStatus } from '../utils/flowStatus.js'

// One flow on its own page. Every saved flow shows its name, trigger, steps
// and enrollments read-only; a draft or paused flow also shows the editor
// (description and YAML). /flows/new shows only the editor.
const { t, te, locale } = useI18n()
const route = useRoute()
const router = useRouter()
const toast = useToastStore()
const { saving, submit } = useCrudResource()

const flow = ref(null)
const enrollments = ref([])
const form = ref({ description: '', yaml_definition: '' })
const yamlError = ref('')

const { id, isNew, state, left, load } = useDetailPage({
  listPath: '/flows',
  fetch: (flowId) => (flowId ? getFlow(flowId) : null),
  apply: (data) => {
    flow.value = data?.flow ?? null
    enrollments.value = data?.enrollments || []
    form.value = { description: flow.value?.description || '', yaml_definition: flow.value?.yaml_definition || '' }
    yamlError.value = ''
    markClean()
  },
  onError: () => toast.add('error', t('flows.toast.loadDetailFailed')),
})

const editable = computed(() => isNew.value || (flow.value && flow.value.status !== 'active'))
const status = computed(() => flow.value && flowStatus(flow.value.status))

const { markClean } = useUnsavedChanges(() => form.value, {
  active: () => state.value === 'ready' && editable.value,
})

const title = computed(() => {
  if (state.value !== 'ready') return t(route.meta.titleKey)
  return flow.value?.name || t(isNew.value ? 'flows.new' : route.meta.titleKey)
})

// --- Steps (from the saved YAML) ----------------------------------------------

// The one-line steps of the backend's flow parser; `if` and `webhook` span
// several lines and are not listed.
const STEP_PREFIXES = ['send', 'wait', 'move_to', 'move', 'add', 'remove', 'set', 'notify', 'goto']

const steps = computed(() => {
  const result = []
  for (const line of (flow.value?.yaml_definition || '').split('\n')) {
    const trimmed = line.trim()
    if (trimmed === '- stop') {
      result.push({ type: 'stop', value: '' })
      continue
    }
    const type = STEP_PREFIXES.find((p) => trimmed.startsWith(`- ${p}:`))
    if (type) result.push({ type, value: trimmed.slice(type.length + 3).trim() })
  }
  return result
})

// The backend flattens `if` (condition, then, jump, else) and `webhook` into
// internal steps, so the list's numbers would not match an enrollment's
// current_step. A flow with either is listed without numbers.
const branches = computed(() => /^\s*-\s*(if|webhook)\s*:/m.test(flow.value?.yaml_definition || ''))

// --- Enrollments -----------------------------------------------------------

const enrollmentColumns = computed(() => [
  { label: t('flows.detail.enrollmentColumns.contact') },
  { label: t('flows.detail.enrollmentColumns.step') },
  { label: t('flows.detail.enrollmentColumns.status') },
  { label: t('flows.detail.enrollmentColumns.enrolled') },
])

const ENROLLMENT_TONES = { active: 'success', completed: 'neutral', stopped: 'neutral', failed: 'danger' }

function enrollmentStatus(value) {
  const key = `flows.detail.enrollmentStatus.${value}`
  return {
    tone: ENROLLMENT_TONES[value] ?? 'neutral',
    label: Object.hasOwn(ENROLLMENT_TONES, value) && te(key) ? t(key) : value,
  }
}

// --- Save ------------------------------------------------------------------

function onYamlInput(value) {
  form.value.yaml_definition = value
  yamlError.value = ''
}

// The backend rejects an empty definition; anything else (syntax, unknown
// mail slugs, a name that exists) comes back as its own text in a toast.
async function save() {
  if (left.value) return
  if (!form.value.yaml_definition.trim()) {
    yamlError.value = t('flows.detail.yamlRequired')
    return
  }
  const payload = { ...form.value }
  const creating = isNew.value
  const flowId = id.value
  const { ok } = await submit(() => (creating ? createFlow(payload) : updateFlow(flowId, payload)), {
    success: t(creating ? 'flows.toast.created' : 'flows.toast.updated'),
    error: t('flows.toast.saveFailed'),
  })
  if (ok && !left.value) {
    markClean()
    router.push('/flows')
  }
}

const legend = 'mb-4 text-xs font-semibold tracking-widest text-muted uppercase'
</script>

<template>
  <div class="max-w-6xl">
    <div class="mb-4 flex min-h-8 flex-wrap items-center justify-between gap-4">
      <RouterLink
        to="/flows"
        class="inline-flex min-h-8 items-center gap-2 rounded-(--radius) text-sm font-medium text-muted transition-colors duration-150 hover:text-text focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link motion-reduce:transition-none"
      >
        <ArrowLeftIcon class="size-4" aria-hidden="true" />{{ t('flows.detail.back') }}
      </RouterLink>
      <StatusBadge v-if="state === 'ready' && status" :tone="status.tone">{{ t(status.key) }}</StatusBadge>
    </div>

    <PageHeader :title="title" :context="state === 'ready' && isNew ? t('flows.detail.contextNew') : ''" />

    <DetailPageState
      v-if="state !== 'ready'"
      :state="state"
      :not-found-title="t('flows.detail.notFound.title')"
      :not-found-text="t('flows.detail.notFound.text')"
      back-to="/flows"
      :back-label="t('flows.detail.notFound.back')"
      :error-text="t('flows.detail.loadError')"
      @retry="load"
    />

    <div
      v-else-if="state === 'ready'"
      :class="['grid items-start gap-12', editable && flow && 'xl:grid-cols-[minmax(0,34rem)_minmax(0,1fr)] xl:gap-16']"
    >
      <!-- Editor: a new flow, a draft or a paused flow -->
      <form v-if="editable" novalidate class="max-w-3xl min-w-0" @submit.prevent="save">
        <fieldset>
          <legend class="float-left w-full" :class="legend">{{ t('flows.detail.definition') }}</legend>
          <div class="clear-both grid gap-5">
            <BaseInput
              v-model="form.description"
              :label="t('flows.detail.description')"
              :placeholder="t('flows.detail.descriptionPlaceholder')"
              :disabled="saving"
            />
            <BaseTextarea
              :model-value="form.yaml_definition"
              :label="t('flows.detail.yaml')"
              :placeholder="t('flows.detail.yamlPlaceholder')"
              rows="16"
              mono
              resize="y"
              required
              :disabled="saving"
              :error="yamlError"
              @update:model-value="onYamlInput"
            />
          </div>
        </fieldset>

        <div class="mt-6 flex flex-wrap items-center gap-2 border-t border-border pt-6 max-md:flex-col max-md:items-stretch">
          <BaseButton type="submit" :loading="saving">
            {{ isNew ? t('flows.detail.create') : t('flows.detail.save') }}
          </BaseButton>
          <BaseButton variant="ghost" :disabled="saving" @click="router.push('/flows')">
            {{ t('common.cancel') }}
          </BaseButton>
        </div>
      </form>

      <!-- Read-only: every saved flow -->
      <div v-if="flow" class="grid min-w-0 gap-10">
        <p v-if="!editable" class="text-sm text-muted">{{ t('flows.detail.activeNote') }}</p>

        <dl class="grid gap-x-8 gap-y-3 text-sm sm:grid-cols-[max-content_minmax(0,1fr)]">
          <dt class="text-xs font-semibold tracking-widest text-muted uppercase sm:pt-0.5">{{ t('flows.detail.trigger') }}</dt>
          <dd class="font-mono wrap-anywhere">{{ flow.trigger_event }}</dd>
          <template v-if="!editable && flow.description">
            <dt class="text-xs font-semibold tracking-widest text-muted uppercase sm:pt-0.5">{{ t('flows.detail.description') }}</dt>
            <dd class="wrap-anywhere">{{ flow.description }}</dd>
          </template>
        </dl>

        <section v-if="steps.length" aria-labelledby="flow-steps">
          <h2 id="flow-steps" :class="legend">{{ t('flows.detail.steps') }}</h2>
          <p v-if="branches" data-testid="branch-note" class="mb-4 max-w-prose text-sm text-muted">{{ t('flows.detail.branchNote') }}</p>
          <component :is="branches ? 'ul' : 'ol'" class="divide-y divide-border border-y border-border">
            <li v-for="(step, i) in steps" :key="i" class="flex min-h-11 items-baseline gap-3 py-2.5 text-sm">
              <span v-if="!branches" aria-hidden="true" class="w-5 shrink-0 text-right text-muted tabular-nums">{{ i + 1 }}</span> <span class="w-32 shrink-0 font-medium">{{ t(`flows.detail.stepTypes.${step.type}`) }}</span> <span v-if="step.value" class="min-w-0 font-mono text-muted wrap-anywhere">{{ step.value }}</span>
            </li>
          </component>
        </section>

        <section aria-labelledby="flow-enrollments">
          <h2 id="flow-enrollments" :class="legend">{{ t('flows.detail.enrollments', { count: enrollments.length }) }}</h2>
          <p v-if="enrollments.length === 0" class="text-sm text-muted">{{ t('flows.detail.noEnrollments') }}</p>
          <AdminTable v-else :columns="enrollmentColumns">
            <tr v-for="e in enrollments" :key="e.id">
              <td data-phone="title" class="font-mono">
                <span :title="e.contact_id">{{ (e.contact_id || '').slice(0, 8) }}…</span>
              </td>
              <td data-phone="meta" class="text-muted tabular-nums">
                <!-- The phone row hides the column header; name the number there. -->
                <span class="mr-1 @3xl:hidden">{{ t('flows.detail.enrollmentColumns.step') }}</span>{{ e.current_step }}
              </td>
              <td data-phone="meta">
                <StatusBadge :tone="enrollmentStatus(e.status).tone">{{ enrollmentStatus(e.status).label }}</StatusBadge>
              </td>
              <td data-phone="meta" class="whitespace-nowrap text-muted tabular-nums">{{ formatLocalDate(e.enrolled_at, locale) }}</td>
            </tr>
          </AdminTable>
        </section>
      </div>
    </div>
  </div>
</template>
