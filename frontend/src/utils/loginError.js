// Maps an admin-login failure to a fixed, human-readable message in the
// current language (issues #341, #494). The backend answers with
// { error, error_description } bodies and HTTP status codes; the non-admin
// case is a client-side Error carrying `code = 'not_admin'` thrown by the auth
// store. Never return a raw API string — every branch ends in a locale key.

/**
 * @param {unknown} error - the rejected value from auth.login()
 * @param {string} tenantSlug - the slug as the user typed it, for the 404 message
 * @param {(key: string, params?: object) => string} t - vue-i18n translate function
 * @returns {string} a translated message safe to show in the error box
 */
export function loginErrorMessage(error, tenantSlug, t) {
  // Role check thrown by the auth store — no HTTP response involved.
  if (error?.code === 'not_admin') return t('login.errors.notAdmin')

  const response = error?.response
  // Request sent but no answer (offline, CORS, DNS, timeout) → server
  // unreachable. No request at all means a client-side bug → fallback.
  if (!response) return t(error?.request ? 'login.errors.unreachable' : 'login.errors.fallback')

  const { status } = response
  const apiError = response.data?.error

  // Second factor: mfa_required here means the code was sent empty.
  if (apiError === 'invalid_otp' || apiError === 'mfa_required') return t('login.errors.wrongCode')
  if (apiError === 'mfa_blocked') return t('login.errors.codeBlocked')
  if (status === 429) return t('login.errors.rateLimited')
  if (status === 401 || apiError === 'invalid_grant') return t('login.errors.wrongCredentials')
  // Only name the tenant when the backend blamed it and the user typed one.
  if ((apiError === 'unknown_tenant' || apiError === 'invalid_slug') && tenantSlug) {
    return t('login.errors.unknownTenant', { slug: tenantSlug })
  }
  if (status >= 500) return t('login.errors.unreachable')

  return t('login.errors.fallback')
}
