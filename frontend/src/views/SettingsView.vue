<script setup>
import { ref } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import BaseInput from '../components/BaseInput.vue'
import BaseButton from '../components/BaseButton.vue'
import PageHeader from '../components/PageHeader.vue'
import { changePassword } from '../api/account.js'
import { useToastStore } from '../stores/toast.js'
import { getThemeChoice, setThemeChoice } from '../theme.js'
import { LOCALES, setLocale } from '../i18n.js'

const toast = useToastStore()
const route = useRoute()
const { t, locale } = useI18n()

// Theme and language apply at once and are stored (theme.js, i18n.js).
const THEMES = ['system', 'light', 'dark']
const theme = ref(getThemeChoice())
function chooseTheme(choice) {
  theme.value = choice
  setThemeChoice(choice)
}

const optionClass = [
  'inline-flex min-h-11 cursor-pointer items-center gap-2 rounded-(--radius) border border-border-strong bg-surface px-4 text-sm',
  'transition-colors duration-150 hover:border-muted motion-reduce:transition-none',
  'has-checked:border-primary has-checked:font-semibold',
  'has-focus-visible:outline-2 has-focus-visible:outline-offset-2 has-focus-visible:outline-primary',
]

// One page, groups divided by hairlines.
const sectionClass = 'mb-10 grid gap-6 border-t border-border pt-6'
const headingClass = 'text-xs font-semibold tracking-widest text-muted uppercase'

const currentPassword = ref('')
const newPassword = ref('')
const confirmPassword = ref('')
const loading = ref(false)
const errors = ref({})

// The minimum for admins, as in backend/iam/password.go: only admins sign in here.
const MIN_PASSWORD = 12

// Errors hold locale keys, so a language switch re-words them.
function validate() {
  const e = {}
  if (!currentPassword.value) e.currentPassword = 'settings.password.currentRequired'
  if (newPassword.value.length < MIN_PASSWORD) e.newPassword = 'settings.password.tooShort'
  if (newPassword.value !== confirmPassword.value) e.confirmPassword = 'settings.password.mismatch'
  errors.value = e
  return Object.keys(e).length === 0
}

async function submit() {
  if (!validate()) return
  loading.value = true
  errors.value = {}
  try {
    await changePassword(currentPassword.value, newPassword.value)
    toast.add('success', t('settings.password.changed'))
    currentPassword.value = ''
    newPassword.value = ''
    confirmPassword.value = ''
  } catch (err) {
    // A wrong current password answers 401 invalid_grant; the API client
    // keeps the session for it (api/client.js), so the admin stays signed in.
    toast.add('error', err.response?.data?.error_description || t('settings.password.failed'))
  } finally {
    loading.value = false
  }
}
</script>

<template>
  <div class="max-w-2xl">
    <PageHeader :title="t(route.meta.titleKey)" />

    <section aria-labelledby="settings-appearance" :class="sectionClass">
      <h2 id="settings-appearance" :class="headingClass">{{ t('settings.appearance') }}</h2>
      <fieldset>
        <legend class="mb-3 text-sm font-medium">{{ t('settings.theme.label') }}</legend>
        <div class="flex flex-wrap gap-2">
          <label v-for="choice in THEMES" :key="choice" :class="optionClass">
            <input
              type="radio"
              name="theme"
              :value="choice"
              :checked="theme === choice"
              class="size-4 accent-primary focus:outline-none"
              @change="chooseTheme(choice)"
            />
            {{ t(`settings.theme.${choice}`) }}
          </label>
        </div>
      </fieldset>
    </section>

    <section aria-labelledby="settings-language" :class="sectionClass">
      <h2 id="settings-language" :class="headingClass">{{ t('settings.language.label') }}</h2>
      <fieldset aria-labelledby="settings-language">
        <div class="flex flex-wrap gap-2">
          <label v-for="code in LOCALES" :key="code" :class="optionClass" :lang="code">
            <input
              type="radio"
              name="locale"
              :value="code"
              :checked="locale === code"
              class="size-4 accent-primary focus:outline-none"
              @change="setLocale(code)"
            />
            {{ t(`settings.language.${code}`) }}
          </label>
        </div>
      </fieldset>
    </section>

    <section aria-labelledby="settings-password" :class="sectionClass">
      <h2 id="settings-password" :class="headingClass">{{ t('settings.password.title') }}</h2>
      <form class="grid max-w-md gap-5" novalidate aria-labelledby="settings-password" @submit.prevent="submit">
        <BaseInput
          :label="t('settings.password.current')"
          type="password"
          v-model="currentPassword"
          :error="errors.currentPassword && t(errors.currentPassword)"
          required
          :disabled="loading"
        />
        <BaseInput
          :label="t('settings.password.new')"
          type="password"
          v-model="newPassword"
          :error="errors.newPassword && t(errors.newPassword)"
          required
          :disabled="loading"
        />
        <BaseInput
          :label="t('settings.password.confirm')"
          type="password"
          v-model="confirmPassword"
          :error="errors.confirmPassword && t(errors.confirmPassword)"
          required
          :disabled="loading"
        />
        <div class="pt-1">
          <BaseButton type="submit" :loading="loading" :disabled="loading">
            {{ t('settings.password.submit') }}
          </BaseButton>
        </div>
      </form>
    </section>
  </div>
</template>
