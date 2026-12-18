<script setup>
import { ref, computed } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ArrowLeftIcon } from '@heroicons/vue/24/outline'
import PageHeader from '../components/PageHeader.vue'
import BaseButton from '../components/BaseButton.vue'
import BaseInput from '../components/BaseInput.vue'
import BaseTextarea from '../components/BaseTextarea.vue'
import DetailPageState from '../components/DetailPageState.vue'
import MailPreview from '../components/MailPreview.vue'
import { getMail, createMail, updateMail } from '../api/mails.js'
import { useToastStore } from '../stores/toast.js'
import { useCrudResource } from '../composables/useCrudResource.js'
import { useDetailPage } from '../composables/useDetailPage.js'
import { useUnsavedChanges } from '../composables/useUnsavedChanges.js'

// One mail on its own page: the form on the left, the preview on the right,
// updated while the admin types. /mails/new opens it empty.
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const toast = useToastStore()
const { saving, submit } = useCrudResource()

const SLUG_RE = /^[a-z0-9]+(-[a-z0-9]+)*$/
const SLUG_MAX = 64 // the backend's limit
const SLUG_TAKEN = 'mail slug already exists'
const emptyForm = () => ({ slug: '', subject: '', from_name: '', from_email: '', html_body: '' })

const form = ref(emptyForm())
const slugError = ref('')
// The slug follows the subject on a new mail until the admin edits it by hand.
const slugEdited = ref(false)

function reset(mail) {
  form.value = mail
    ? {
        slug: mail.slug,
        subject: mail.subject,
        from_name: mail.from_name || '',
        from_email: mail.from_email || '',
        html_body: mail.html_body || '',
      }
    : emptyForm()
  slugError.value = ''
  slugEdited.value = false
  markClean()
}

const { id, isNew, state, left, load } = useDetailPage({
  listPath: '/mails',
  fetch: (mailId) => (mailId ? getMail(mailId) : null),
  apply: reset,
  onError: () => toast.add('error', t('mails.toast.loadDetailFailed')),
})

const { markClean } = useUnsavedChanges(() => form.value, { active: () => state.value === 'ready' })

// --- Slug ------------------------------------------------------------------

function slugify(s) {
  return s
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-/, '')
    .slice(0, SLUG_MAX)
    .replace(/-$/, '')
}

function validateSlug(value) {
  if (value.length > SLUG_MAX) slugError.value = t('mails.editor.slugTooLong')
  else slugError.value = !value || SLUG_RE.test(value) ? '' : t('mails.editor.slugInvalid')
}

function onSubjectInput(value) {
  form.value.subject = value
  if (isNew.value && !slugEdited.value) {
    form.value.slug = slugify(value)
    validateSlug(form.value.slug)
  }
}

function onSlugInput(value) {
  form.value.slug = value
  slugEdited.value = true
  validateSlug(value)
}

const slugHint = computed(() => (!isNew.value && !slugError.value ? t('mails.editor.slugWarning') : ''))

// --- Save ------------------------------------------------------------------

const canSave = computed(
  () => Boolean(form.value.slug && form.value.subject && form.value.html_body) && !slugError.value,
)

// A 400 slug error and a 409 slug collision belong on the slug field. Any
// other 409 (e.g. a segment's confirmation mail) is not about the slug:
// returning false lets useCrudResource toast the backend's text, or the
// generic save-failed text when there is none.
function handleSaveError(e) {
  const status = e.response?.status
  const description = e.response?.data?.error_description
  if (status === 400 && description?.toLowerCase().includes('slug')) {
    slugError.value = description
    return true
  }
  if (status === 409 && description === SLUG_TAKEN) {
    slugError.value = t('mails.editor.slugTaken')
    return true
  }
  return false
}

async function save() {
  if (left.value) return
  validateSlug(form.value.slug)
  if (!canSave.value) return
  const payload = { ...form.value }
  const creating = isNew.value
  const mailId = id.value
  const { ok } = await submit(() => (creating ? createMail(payload) : updateMail(mailId, payload)), {
    success: t(creating ? 'mails.toast.created' : 'mails.toast.saved'),
    error: t('mails.toast.saveFailed'),
    onError: handleSaveError,
  })
  if (ok && !left.value) {
    markClean()
    router.push('/mails')
  }
}

const legend = 'mb-4 text-xs font-semibold tracking-widest text-muted uppercase'
const section = 'mt-6 border-t border-border pt-6'
</script>

<template>
  <div class="max-w-6xl">
    <div class="mb-4 flex min-h-8 items-center">
      <RouterLink
        to="/mails"
        class="inline-flex min-h-8 items-center gap-2 rounded-(--radius) text-sm font-medium text-muted transition-colors duration-150 hover:text-text focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-link motion-reduce:transition-none"
      >
        <ArrowLeftIcon class="size-4" aria-hidden="true" />{{ t('mails.editor.back') }}
      </RouterLink>
    </div>

    <PageHeader :title="t(route.meta.titleKey)" :context="state === 'ready' ? t('mails.editor.context') : ''" />

    <DetailPageState
      v-if="state !== 'ready'"
      :state="state"
      :not-found-title="t('mails.editor.notFound.title')"
      :not-found-text="t('mails.editor.notFound.text')"
      back-to="/mails"
      :back-label="t('mails.editor.notFound.back')"
      :error-text="t('mails.editor.loadError')"
      @retry="load"
    />

    <!-- One column on phone and tablet: fields, preview, then the save bar,
         which sticks to the bottom of the screen. Two columns from xl. -->
    <form
      v-else-if="state === 'ready'"
      novalidate
      class="grid items-start gap-x-16 gap-y-8 xl:grid-cols-[minmax(0,34rem)_minmax(0,1fr)] xl:grid-rows-[auto_1fr]"
      @submit.prevent="save"
    >
      <div data-region="fields" class="min-w-0 xl:col-start-1 xl:row-start-1">
        <fieldset>
          <legend class="float-left w-full" :class="legend">{{ t('mails.editor.sectionMail') }}</legend>
          <div class="clear-both grid gap-5">
            <BaseInput
              :model-value="form.subject"
              :label="t('mails.editor.subject')"
              :placeholder="t('mails.editor.subjectPlaceholder')"
              required
              :disabled="saving"
              @update:model-value="onSubjectInput"
            />
            <BaseInput
              :model-value="form.slug"
              :label="t('mails.editor.slug')"
              :placeholder="t('mails.editor.slugPlaceholder')"
              mono
              required
              :disabled="saving"
              :error="slugError"
              :hint="slugHint"
              @update:model-value="onSlugInput"
            />
          </div>
        </fieldset>

        <fieldset :class="section">
          <legend class="float-left w-full" :class="legend">{{ t('mails.editor.sectionSender') }}</legend>
          <div class="clear-both grid gap-5 md:grid-cols-2 md:gap-4">
            <BaseInput
              v-model="form.from_name"
              :label="t('mails.editor.fromName')"
              :placeholder="t('mails.editor.fromNamePlaceholder')"
              :disabled="saving"
            />
            <BaseInput
              v-model="form.from_email"
              type="email"
              :label="t('mails.editor.fromEmail')"
              :placeholder="t('mails.editor.fromEmailPlaceholder')"
              :disabled="saving"
            />
          </div>
        </fieldset>

        <fieldset :class="section">
          <legend class="float-left w-full" :class="legend">{{ t('mails.editor.sectionContent') }}</legend>
          <div class="clear-both">
            <BaseTextarea
              v-model="form.html_body"
              :label="t('mails.editor.htmlBody')"
              rows="16"
              mono
              resize="y"
              required
              :disabled="saving"
            />
          </div>
        </fieldset>
      </div>

      <aside
        data-region="preview"
        aria-labelledby="mail-preview-title"
        class="min-w-0 xl:sticky xl:top-6 xl:col-start-2 xl:row-span-2 xl:row-start-1"
      >
        <div class="mb-3 flex flex-wrap items-baseline gap-x-4 gap-y-1">
          <h2 id="mail-preview-title" :class="legend" class="mb-0">{{ t('mails.editor.preview') }}</h2>
          <span class="text-xs text-muted">{{ t('mails.editor.live') }}</span>
        </div>
        <MailPreview :mail="form" />
        <p class="mt-3 text-xs text-muted">{{ t('mails.editor.previewNote') }}</p>
      </aside>

      <div
        data-region="actions"
        class="flex flex-wrap items-center gap-2 border-t border-border bg-bg pt-6 xl:col-start-1 xl:row-start-2 max-xl:sticky max-xl:bottom-0 max-xl:z-10 max-xl:-mx-5 max-xl:px-5 max-xl:py-3 md:max-xl:-mx-10 md:max-xl:px-10 lg:max-xl:-mx-16 lg:max-xl:px-16"
      >
        <BaseButton type="submit" class="max-md:flex-1" :loading="saving" :disabled="!canSave">
          {{ t('common.save') }}
        </BaseButton>
        <BaseButton variant="ghost" :disabled="saving" @click="router.push('/mails')">
          {{ t('common.cancel') }}
        </BaseButton>
      </div>
    </form>
  </div>
</template>
