<script setup>
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

// A mail as the recipient sees it: sender and subject, then the tenant's HTML
// in a framed pane. The HTML runs in an iframe with exactly
// sandbox="": no scripts, and never the admin's origin. `scheme-light` and the
// Canvas colour keep the mail light in the dark theme, as in an inbox.
const props = defineProps({
  mail: { type: Object, required: true }, // { subject, from_name, from_email, html_body }
})

const { t } = useI18n()
const sender = computed(() =>
  props.mail.from_name ? `${props.mail.from_name} <${props.mail.from_email}>` : props.mail.from_email,
)
</script>

<template>
  <div class="overflow-hidden rounded-(--radius) border border-border bg-surface">
    <dl class="grid grid-cols-[4.5rem_minmax(0,1fr)] gap-x-3 gap-y-1 border-b border-border px-5 py-4 text-sm">
      <dt class="text-muted">{{ t('mailPreview.from') }}</dt>
      <dd class="wrap-anywhere">{{ sender }}</dd>
      <dt class="text-muted">{{ t('mailPreview.subject') }}</dt>
      <dd class="wrap-anywhere">{{ mail.subject }}</dd>
    </dl>
    <iframe
      :srcdoc="mail.html_body"
      sandbox=""
      :title="t('mailPreview.frame', { subject: mail.subject })"
      class="block h-[32rem] w-full bg-[Canvas] scheme-light"
    ></iframe>
  </div>
</template>
