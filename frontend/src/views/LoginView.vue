<script setup>
import { ref, computed, nextTick, onMounted, onUnmounted, useTemplateRef } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { useAuthStore } from '../stores/auth.js'
import BaseInput from '../components/BaseInput.vue'
import BaseButton from '../components/BaseButton.vue'
import { loginErrorMessage } from '../utils/loginError.js'

const router = useRouter()
const auth = useAuthStore()
// Before login the language follows the browser (i18n.js, detectLocale()).
const { t } = useI18n()

const tenant = ref('')
const email = ref('')
const password = ref('')
// Set once the password is accepted and the account asks for a second factor.
const codeStep = ref(false)
const code = ref('')
const codeInput = useTemplateRef('codeInput')
const error = ref('')
const loading = ref(false)

// Scale the root font (and with it every rem) only while the login is shown.
onMounted(() => document.documentElement.classList.add('login-scale'))
onUnmounted(() => document.documentElement.classList.remove('login-scale'))

const slug = computed(() => tenant.value.trim().toLowerCase())
// Hosted auth pages of the entered tenant; the SPA nginx proxies /t/.
const authBase = computed(
  () => `/t/${encodeURIComponent(slug.value || import.meta.env.VITE_DEFAULT_TENANT || 'default')}/auth`,
)
const forgotPasswordUrl = computed(() => `${authBase.value}/forgot-password`)

// The Google button is shown only when the platform has a Google OAuth
// client configured (VITE_GOOGLE_LOGIN_ENABLED). Inert by default so an
// instance without Google credentials never shows a dead button.
const googleLoginEnabled = import.meta.env.VITE_GOOGLE_LOGIN_ENABLED === 'true'
const googleStartUrl = computed(() => `${authBase.value}/google/start`)

function backToPassword() {
  codeStep.value = false
  code.value = ''
  password.value = ''
  error.value = ''
}

async function submit() {
  error.value = ''
  loading.value = true
  try {
    const otp = codeStep.value ? [code.value.trim()] : []
    await auth.login(email.value, password.value, slug.value, ...otp)
    router.push('/dashboard')
    return
  } catch (e) {
    // Code or message only: the axios error carries the password and the code.
    if (!e?.response && e?.code !== 'not_admin') console.error('Sign-in failed', e?.code ?? e?.message)
    const apiError = e?.response?.data?.error
    const needsCode = apiError === 'mfa_required' && !codeStep.value
    if (needsCode) codeStep.value = true
    // The code cannot help here: the password or the account is refused.
    else if (codeStep.value && (apiError === 'invalid_grant' || e?.code === 'not_admin')) backToPassword()
    if (!needsCode) error.value = loginErrorMessage(e, slug.value, t)
  } finally {
    loading.value = false
  }
  if (codeStep.value) {
    code.value = ''
    await nextTick() // the field is disabled while loading
    codeInput.value?.focus()
  }
}
</script>

<template>
  <!-- Same composition as the hosted login (backend/iam/templates/layout.html):
       mark and name top left, form centred, no card. Below 700 px of height
       the spacing tightens so an iPhone SE does not scroll. -->
  <div class="flex min-h-dvh flex-col bg-bg text-text">
    <header class="flex items-center gap-3 px-6 pt-5 sm:px-10 [@media(min-height:700px)]:pt-8">
      <span
        aria-hidden="true"
        class="grid size-8 shrink-0 place-items-center rounded-md border border-border-strong text-sm font-semibold lowercase"
      >{{ t('login.product').charAt(0) }}</span>
      <span class="min-w-0 text-lg font-semibold tracking-tight wrap-break-word">{{ t('login.product') }}</span>
    </header>

    <main class="mx-auto flex w-full max-w-md flex-1 flex-col justify-center px-6 py-4 [@media(min-height:700px)]:py-8">
      <div class="mb-5 [@media(min-height:700px)]:mb-8">
        <h1 class="text-[1.75rem]/[1.15] font-[650] tracking-[-0.025em] text-balance">{{ t(codeStep ? 'login.codeTitle' : 'login.title') }}</h1>
        <p class="mt-1 text-muted [@media(min-height:700px)]:mt-2">{{ t('login.subtitle') }}</p>
      </div>

      <form class="flex flex-col gap-3 [@media(min-height:700px)]:gap-5" @submit.prevent="submit">
        <div
          v-if="error"
          role="alert"
          class="rounded-(--radius) border border-danger/35 bg-danger/8 px-3.5 py-3 text-[0.9375rem] text-danger"
        >
          {{ error }}
        </div>

        <template v-if="codeStep">
          <BaseInput
            ref="codeInput"
            size="lg"
            :label="t('login.code')"
            v-model="code"
            :hint="t('login.codeHint')"
            autocomplete="one-time-code"
            required
            :disabled="loading"
          />
          <BaseButton type="submit" size="lg" :loading="loading" class="mt-2 w-full">
            {{ t('login.verify') }}
          </BaseButton>
          <BaseButton variant="ghost" size="lg" :disabled="loading" class="w-full" @click="backToPassword">
            {{ t('login.back') }}
          </BaseButton>
        </template>

        <template v-else>
          <BaseInput
            size="lg"
            :label="t('login.tenant')"
            v-model="tenant"
            :hint="t('login.tenantHint')"
            :disabled="loading"
          />
          <BaseInput
            size="lg"
            :label="t('login.email')"
            type="email"
            v-model="email"
            :placeholder="t('login.emailPlaceholder')"
            required
            :disabled="loading"
          />
          <!-- The link shares the label row, as on the hosted login. -->
          <div class="relative">
            <BaseInput
              size="lg"
              :label="t('login.password')"
              type="password"
              v-model="password"
              placeholder="••••••••"
              required
              :disabled="loading"
            />
            <a
              :href="forgotPasswordUrl"
              class="absolute top-0 right-0 text-sm font-medium text-muted underline-offset-3 outline-offset-2 outline-link hover:text-text hover:underline focus-visible:outline-2"
            >{{ t('login.forgotPassword') }}</a>
          </div>

          <BaseButton type="submit" size="lg" :loading="loading" class="mt-2 w-full">
            {{ t('login.submit') }}
          </BaseButton>

          <!-- Google login (only when configured) -->
          <template v-if="googleLoginEnabled">
            <div
              class="flex items-center gap-3 text-sm text-muted before:h-px before:flex-1 before:bg-border after:h-px after:flex-1 after:bg-border"
            >
              {{ t('login.or') }}
            </div>
            <a
              :href="googleStartUrl"
              class="flex min-h-12 items-center justify-center rounded-(--radius) border border-border-strong bg-surface px-4 text-base font-medium text-text outline-offset-2 outline-link transition-colors duration-150 hover:bg-surface-subtle focus-visible:outline-2 motion-reduce:transition-none"
            >
              {{ t('login.google') }}
            </a>
          </template>
        </template>
      </form>
    </main>
  </div>
</template>
