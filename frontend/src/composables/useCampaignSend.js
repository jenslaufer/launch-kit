import { useI18n } from 'vue-i18n'
import { sendCampaign } from '../api/campaigns.js'
import { useCrudResource } from './useCrudResource.js'

const TONES = { draft: 'neutral', sending: 'warning', sent: 'success', failed: 'danger' }

/** Badge tone and locale key of a campaign status; an unknown status reads as draft. */
export function campaignStatus(status) {
  const known = status in TONES ? status : 'draft'
  return { tone: TONES[known], key: `campaigns.status.${known}` }
}

/**
 * Sending is irreversible, so the list and the campaign page share one
 * confirm and one error path: a refused send (409 "can only send draft
 * campaigns") shows the backend's message.
 */
export function useCampaignSend() {
  const { t } = useI18n()
  const { remove: runConfirmed } = useCrudResource()

  // `before` runs after the confirm and before the send (the page saves its
  // changed segments there). Resolves to true when the send was accepted.
  function confirmAndSend({ id, subject, segments, before }) {
    return runConfirmed(
      async () => {
        await before?.()
        await sendCampaign(id)
      },
      {
        confirm: {
          title: t('campaigns.sendConfirm.title', { subject }),
          description: t('campaigns.sendConfirm.text', { segments }),
          confirmLabel: t('campaigns.send'),
          variant: 'primary',
        },
        success: t('campaigns.toast.queued'),
        error: t('campaigns.toast.sendFailed'),
        extract: true,
      },
    )
  }

  return { confirmAndSend }
}
