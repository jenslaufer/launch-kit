<script setup>
import { computed, onUnmounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ArrowUpTrayIcon, ExclamationTriangleIcon } from '@heroicons/vue/24/outline'
import PageHeader from '../components/PageHeader.vue'
import BaseButton from '../components/BaseButton.vue'
import BaseInput from '../components/BaseInput.vue'
import BaseSelect from '../components/BaseSelect.vue'
import BaseModal from '../components/BaseModal.vue'
import BaseTextarea from '../components/BaseTextarea.vue'
import { getBranding, updateBranding, uploadLogo, deleteLogo, parseTheme, previewBranding } from '../api/branding.js'
import { useTenantData } from '../composables/useTenantData.js'
import { apiErrorMessage } from '../composables/useCrudResource.js'
import { useToastStore } from '../stores/toast.js'
import { useTenantStore } from '../stores/tenant.js'

// The form is the admin UI; the preview is the tenant's hosted page, drawn
// with the tenant's theme inside a sandboxed frame. No admin token reaches it.
const { t } = useI18n()
const route = useRoute()

// Roles of the hosted pages' theme (spec "Theme roles"), with their locale
// key under branding.roles. Empty = not set.
const COLOR_ROLES = [
  ['primary', 'primary'],
  ['primary-hover', 'primaryHover'],
  ['bg', 'bg'],
  ['surface', 'surface'],
  ['text', 'text'],
  ['muted', 'muted'],
  ['border', 'border'],
  ['danger', 'danger'],
]
// Font names are proper names; only the two generic choices are translated.
const FONT_NAMES = ['Inter', 'Nunito', 'Space Grotesk', 'IBM Plex Sans', 'Barlow', 'Barlow Condensed']
const FONTS = computed(() => [
  ['', t('branding.default')],
  ...FONT_NAMES.map((f) => [f, f]),
  ['system-ui', t('branding.systemFont')],
])
// Barlow Condensed ships only bold (700): headings only
const BODY_FONTS = computed(() => FONTS.value.filter(([v]) => v !== 'Barlow Condensed'))
const ROLES = [...COLOR_ROLES.map(([r]) => r), 'radius', 'font-sans', 'font-display']
const PREVIEW_DELAY = 300

// One page, groups divided by hairlines (as SettingsView).
const sectionClass = 'mb-10 grid gap-6 border-t border-border pt-6'
const headingClass = 'text-xs font-semibold tracking-widest text-muted uppercase'

const toast = useToastStore()
const tenantStore = useTenantStore()
const context = computed(() =>
  tenantStore.currentSlug ? t('branding.context', { tenant: tenantStore.currentSlug }) : '',
)

const form = ref(emptyForm())
const logoUrl = ref('')
const errors = ref({})
const warnings = ref([])
const saving = ref(false)
const previewHtml = ref('')
const pasteOpen = ref(false)
const pasteText = ref('')
const pasteResult = ref(null)
// loaded guards saving: after a failed load the form still holds the
// previous tenant's values.
const loaded = ref(false)

function emptyForm() {
  return { app_name: '', imprint_url: '', privacy_url: '', terms_url: '', locale: '', theme: Object.fromEntries(ROLES.map((r) => [r, ''])) }
}

const { loading } = useTenantData(getBranding, {
  apply(data) {
    const f = emptyForm()
    f.app_name = data.app_name || ''
    f.imprint_url = data.imprint_url || ''
    f.privacy_url = data.privacy_url || ''
    // No fields for these yet; PUT replaces every setting, so carry them along.
    f.terms_url = data.terms_url || ''
    f.locale = data.locale || ''
    for (const [role, value] of Object.entries(data.theme || {})) if (role in f.theme) f.theme[role] = value
    form.value = f
    logoUrl.value = data.logo_url || ''
    errors.value = {}
    warnings.value = []
    loaded.value = true
  },
  onError: (e) => {
    loaded.value = false
    toast.add('error', apiErrorMessage(e, t('branding.toast.loadFailed')))
  },
})

// settings is the request body: roles left empty are omitted.
const settings = computed(() => ({
  app_name: form.value.app_name,
  imprint_url: form.value.imprint_url,
  privacy_url: form.value.privacy_url,
  terms_url: form.value.terms_url,
  locale: form.value.locale,
  theme: Object.fromEntries(Object.entries(form.value.theme).filter(([, v]) => v.trim() !== '')),
}))

function fieldErrors(e) {
  const fields = e?.response?.data?.fields
  if (!Array.isArray(fields)) return null
  return Object.fromEntries(fields.map((f) => [f.field, f.message]))
}

// --- live preview: debounced, last request wins ---
let timer = null
let previewSeq = 0
async function refreshPreview() {
  const seq = ++previewSeq
  try {
    const html = await previewBranding(settings.value)
    if (seq !== previewSeq) return
    previewHtml.value = html
    errors.value = {}
  } catch (e) {
    if (seq !== previewSeq) return
    const fe = fieldErrors(e)
    if (fe) errors.value = fe
  }
}
// A tenant switch drops pending and in-flight previews of the old tenant.
watch(
  () => tenantStore.currentSlug,
  () => {
    clearTimeout(timer)
    previewSeq++
    previewHtml.value = ''
    errors.value = {}
    logoUrl.value = ''
    loaded.value = false
  },
)
onUnmounted(() => clearTimeout(timer))

watch(
  settings,
  () => {
    clearTimeout(timer)
    timer = setTimeout(refreshPreview, PREVIEW_DELAY)
  },
  { deep: true },
)

async function save() {
  if (!loaded.value) return
  saving.value = true
  try {
    const data = await updateBranding(settings.value)
    errors.value = {}
    warnings.value = data.warnings || []
    toast.add('success', t('branding.toast.saved'))
  } catch (e) {
    const fe = fieldErrors(e)
    if (fe) errors.value = fe
    else toast.add('error', apiErrorMessage(e, t('branding.toast.saveFailed')))
  } finally {
    saving.value = false
  }
}

// The upload went to the tenant of its start; after a switch its answer,
// success or failure, belongs to no tenant on screen.
async function onLogoChange(event) {
  const file = event.target.files?.[0]
  if (!file) return
  const tenant = tenantStore.currentSlug
  try {
    const data = await uploadLogo(file)
    if (tenant !== tenantStore.currentSlug) return
    logoUrl.value = data.logo_url
    clearTimeout(timer)
    refreshPreview()
  } catch (e) {
    if (tenant !== tenantStore.currentSlug) return
    toast.add('error', apiErrorMessage(e, t('branding.toast.uploadFailed')))
  } finally {
    event.target.value = ''
  }
}

async function removeLogo() {
  try {
    await deleteLogo()
    logoUrl.value = ''
    refreshPreview()
  } catch (e) {
    toast.add('error', apiErrorMessage(e, t('branding.toast.removeFailed')))
  }
}

async function applyTheme() {
  try {
    const res = await parseTheme(pasteText.value)
    for (const [role, value] of Object.entries(res.roles || {})) if (role in form.value.theme) form.value.theme[role] = value
    pasteResult.value = res
  } catch (e) {
    toast.add('error', apiErrorMessage(e, t('branding.toast.parseFailed')))
  }
}

function openPaste() {
  pasteText.value = ''
  pasteResult.value = null
  pasteOpen.value = true
}

// <input type="color"> only understands #rrggbb.
function pickerValue(v) {
  return /^#[0-9a-f]{6}$/i.test(v) ? v : '#000000'
}
</script>

<template>
  <div class="max-w-6xl">
    <PageHeader :title="t(route.meta.titleKey)" :context="context" />

    <div class="grid items-start gap-12 lg:grid-cols-[minmax(0,1fr)_minmax(0,28rem)] xl:gap-16">
      <form class="min-w-0" novalidate @submit.prevent="save">
        <section aria-labelledby="branding-app" :class="sectionClass">
          <h2 id="branding-app" :class="headingClass">{{ t('branding.sections.app') }}</h2>
          <BaseInput
            v-model="form.app_name"
            :label="t('branding.appName')"
            :placeholder="t('branding.appNamePlaceholder')"
            :error="errors.app_name"
          />
          <div class="grid gap-6 sm:grid-cols-2">
            <BaseInput
              v-model="form.imprint_url"
              :label="t('branding.imprint')"
              :placeholder="t('branding.urlPlaceholder')"
              :error="errors.imprint_url"
            />
            <BaseInput
              v-model="form.privacy_url"
              :label="t('branding.privacy')"
              :placeholder="t('branding.urlPlaceholder')"
              :error="errors.privacy_url"
            />
          </div>
        </section>

        <section aria-labelledby="branding-logo" :class="sectionClass">
          <h2 id="branding-logo" :class="headingClass">{{ t('branding.sections.logo') }}</h2>
          <div class="flex flex-wrap items-center gap-3">
            <img
              v-if="logoUrl"
              :src="logoUrl"
              :alt="t('branding.logoAlt')"
              class="h-11 w-auto max-w-40 rounded-(--radius) border border-border object-contain p-1"
            />
            <span v-else class="text-sm text-muted">{{ t('branding.noLogo') }}</span>
            <label
              class="inline-flex min-h-10 cursor-pointer items-center gap-2 rounded-(--radius) border border-border-strong bg-surface px-4 text-sm font-semibold transition-colors duration-150 hover:bg-surface-subtle has-focus-visible:outline-2 has-focus-visible:outline-offset-2 has-focus-visible:outline-link motion-reduce:transition-none"
            >
              <ArrowUpTrayIcon class="size-4 shrink-0" aria-hidden="true" />{{ t('branding.uploadLogo') }}
              <input type="file" class="sr-only" accept="image/png,image/jpeg,image/webp,image/svg+xml" @change="onLogoChange" />
            </label>
            <BaseButton v-if="logoUrl" variant="ghost" data-test="remove-logo" @click="removeLogo">
              {{ t('branding.removeLogo') }}
            </BaseButton>
          </div>
          <p class="-mt-3 text-sm text-muted">{{ t('branding.logoHint') }}</p>
        </section>

        <section aria-labelledby="branding-colors" :class="sectionClass">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <h2 id="branding-colors" :class="headingClass">{{ t('branding.sections.colors') }}</h2>
            <BaseButton variant="secondary" size="sm" data-test="paste-theme" @click="openPaste">
              {{ t('branding.paste.open') }}
            </BaseButton>
          </div>
          <div class="grid gap-x-6 gap-y-5 sm:grid-cols-2">
            <div v-for="[role, key] in COLOR_ROLES" :key="role" class="flex items-start gap-2">
              <input
                type="color"
                :aria-label="t('branding.pickColor', { role: t(`branding.roles.${key}`) })"
                :value="pickerValue(form.theme[role])"
                :class="[
                  'mt-7 h-11 w-11 shrink-0 cursor-pointer rounded-(--radius) border border-border-strong bg-surface p-1 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link',
                  !form.theme[role] && 'opacity-25',
                ]"
                @input="form.theme[role] = $event.target.value"
              />
              <div class="min-w-0 flex-1">
                <BaseInput
                  v-model="form.theme[role]"
                  :label="t(`branding.roles.${key}`)"
                  :placeholder="t('branding.default')"
                  mono
                  :error="errors[`theme.${role}`]"
                />
              </div>
            </div>
          </div>
        </section>

        <section aria-labelledby="branding-shape" :class="sectionClass">
          <h2 id="branding-shape" :class="headingClass">{{ t('branding.sections.shape') }}</h2>
          <div class="grid gap-6 sm:grid-cols-3">
            <BaseInput v-model="form.theme.radius" :label="t('branding.radius')" :placeholder="t('branding.radiusPlaceholder')" mono :error="errors['theme.radius']" />
            <BaseSelect v-model="form.theme['font-sans']" :label="t('branding.bodyFont')" :error="errors['theme.font-sans']">
              <option v-for="[v, l] in BODY_FONTS" :key="v" :value="v">{{ l }}</option>
            </BaseSelect>
            <BaseSelect v-model="form.theme['font-display']" :label="t('branding.headingFont')" :error="errors['theme.font-display']">
              <option v-for="[v, l] in FONTS" :key="v" :value="v">{{ l }}</option>
            </BaseSelect>
          </div>
        </section>

        <div
          v-if="warnings.length"
          data-test="warnings"
          role="status"
          class="mb-6 flex items-start gap-3 rounded-(--radius) border border-warning/35 bg-warning/8 px-4 py-3 text-sm"
        >
          <ExclamationTriangleIcon class="mt-0.5 size-5 shrink-0 text-warning" aria-hidden="true" />
          <div class="grid gap-1">
            <p v-for="w in warnings" :key="w">{{ w }}</p>
          </div>
        </div>

        <div class="border-t border-border pt-6 max-md:*:w-full">
          <BaseButton type="submit" data-test="save" :loading="saving" :disabled="loading || !loaded">
            {{ t('common.save') }}
          </BaseButton>
        </div>
      </form>

      <aside aria-labelledby="branding-preview" class="min-w-0 lg:sticky lg:top-6">
        <h2 id="branding-preview" :class="[headingClass, 'border-t border-border pt-6 pb-4']">{{ t('branding.preview') }}</h2>
        <div class="overflow-hidden rounded-(--radius) border border-border">
          <iframe sandbox="" :title="t('branding.previewFrame')" :srcdoc="previewHtml" class="block h-[34rem] w-full"></iframe>
        </div>
        <p class="mt-3 text-xs text-muted">{{ t('branding.previewNote') }}</p>
      </aside>
    </div>

    <BaseModal v-model:show="pasteOpen" :title="t('branding.paste.open')">
      <div class="grid gap-5">
        <BaseTextarea v-model="pasteText" :label="t('branding.paste.label')" rows="8" mono :placeholder="t('branding.paste.placeholder')" />
        <div v-if="pasteResult" role="status" class="grid gap-1 text-sm">
          <p>{{ t('branding.paste.applied', Object.keys(pasteResult.roles || {}).length) }}</p>
          <p v-if="pasteResult.unmapped?.length" class="text-muted wrap-anywhere">
            {{ t('branding.paste.ignored', { list: pasteResult.unmapped.join(', ') }) }}
          </p>
          <p v-for="w in pasteResult.warnings" :key="w" class="flex items-start gap-2">
            <ExclamationTriangleIcon class="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />{{ w }}
          </p>
        </div>
        <div class="mt-3 flex justify-end gap-2 max-md:flex-col-reverse">
          <BaseButton variant="secondary" @click="pasteOpen = false">{{ t('branding.paste.done') }}</BaseButton>
          <BaseButton data-test="apply-theme" @click="applyTheme">{{ t('branding.paste.apply') }}</BaseButton>
        </div>
      </div>
    </BaseModal>
  </div>
</template>
