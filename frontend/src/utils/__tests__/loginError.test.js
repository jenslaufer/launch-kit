import { describe, it, expect } from 'vitest'
import { loginErrorMessage as translatedMessage } from '../loginError.js'
import { testI18n } from '../../test/i18n.js'

// Maps login failures to fixed, translated messages (issues #341, #494). No
// raw API string must ever reach the user.
const de = testI18n('de').global.t
const en = testI18n('en').global.t

describe('loginErrorMessage (German)', () => {
  const loginErrorMessage = (err, slug) => translatedMessage(err, slug, de)

  it('maps 401 invalid_grant to the wrong-credentials message', () => {
    const err = { response: { status: 401, data: { error: 'invalid_grant' } } }
    expect(loginErrorMessage(err)).toBe('E-Mail oder Passwort ist falsch.')
  })

  it('treats invalid_grant as wrong credentials regardless of status', () => {
    const err = { response: { status: 400, data: { error: 'invalid_grant' } } }
    expect(loginErrorMessage(err)).toBe('E-Mail oder Passwort ist falsch.')
  })

  it('maps 404 unknown_tenant to a message naming the entered slug', () => {
    const err = { response: { status: 404, data: { error: 'unknown_tenant' } } }
    expect(loginErrorMessage(err, 'doesnotexist')).toBe('Mandant „doesnotexist“ nicht gefunden.')
  })

  it('maps 429 to the rate-limit message', () => {
    const err = { response: { status: 429, data: {} } }
    expect(loginErrorMessage(err)).toBe('Zu viele Versuche. Bitte in einer Minute erneut versuchen.')
  })

  it('maps the not_admin error code to the admin-rights message', () => {
    const err = Object.assign(new Error('not_admin'), { code: 'not_admin' })
    expect(loginErrorMessage(err)).toBe('Dieses Konto hat keine Admin-Rechte.')
  })

  it('maps a network error (request sent, no response) to the server-unreachable message', () => {
    const err = Object.assign(new Error('Network Error'), { request: {} })
    expect(loginErrorMessage(err)).toBe('Server nicht erreichbar. Bitte später erneut versuchen.')
  })

  it('maps a 5xx response to the server-unreachable message', () => {
    const err = { response: { status: 500, data: { error: 'internal' } } }
    expect(loginErrorMessage(err)).toBe('Server nicht erreichbar. Bitte später erneut versuchen.')
  })

  it('maps an unknown error to the generic German fallback, never a raw API string', () => {
    const err = { response: { status: 418, data: { error_description: 'I am a teapot' } } }
    const msg = loginErrorMessage(err)
    expect(msg).toBe('Anmeldung fehlgeschlagen. Bitte erneut versuchen.')
    expect(msg).not.toContain('teapot')
  })

  it('handles a completely empty error without throwing', () => {
    expect(loginErrorMessage(undefined)).toBe('Anmeldung fehlgeschlagen. Bitte erneut versuchen.')
  })

  it('does not report a client-side bug as an outage', () => {
    expect(loginErrorMessage(new TypeError('x is undefined'))).toBe('Anmeldung fehlgeschlagen. Bitte erneut versuchen.')
  })

  it('maps 400 invalid_slug to the tenant-not-found message', () => {
    const err = { response: { status: 400, data: { error: 'invalid_slug' } } }
    expect(loginErrorMessage(err, 'my tenant')).toBe('Mandant „my tenant“ nicht gefunden.')
  })

  it('never shows an empty tenant name', () => {
    const err = { response: { status: 404, data: { error: 'unknown_tenant' } } }
    expect(loginErrorMessage(err, '')).toBe('Anmeldung fehlgeschlagen. Bitte erneut versuchen.')
  })

  it('does not blame the tenant for a 404 without unknown_tenant', () => {
    const err = { response: { status: 404, data: '<html>Not Found</html>' } }
    expect(loginErrorMessage(err, 'acme')).toBe('Anmeldung fehlgeschlagen. Bitte erneut versuchen.')
  })

  it('maps a 401 without body to the wrong-credentials message', () => {
    expect(loginErrorMessage({ response: { status: 401 } })).toBe('E-Mail oder Passwort ist falsch.')
  })

  it('maps the real backend 429 body to the rate-limit message', () => {
    const err = { response: { status: 429, data: { error: 'too_many_requests', error_description: 'rate limit exceeded' } } }
    expect(loginErrorMessage(err)).toBe('Zu viele Versuche. Bitte in einer Minute erneut versuchen.')
  })

  it('treats 499 as fallback and 503 as server unreachable', () => {
    expect(loginErrorMessage({ response: { status: 499 } })).toBe('Anmeldung fehlgeschlagen. Bitte erneut versuchen.')
    expect(loginErrorMessage({ response: { status: 503 } })).toBe('Server nicht erreichbar. Bitte später erneut versuchen.')
  })
})

describe('loginErrorMessage (English)', () => {
  const loginErrorMessage = (err, slug) => translatedMessage(err, slug, en)

  it.each([
    [{ response: { status: 401, data: { error: 'invalid_grant' } } }, 'Email or password is wrong.'],
    [{ response: { status: 429, data: {} } }, 'Too many attempts. Please try again in a minute.'],
    [Object.assign(new Error('not_admin'), { code: 'not_admin' }), 'This account has no admin rights.'],
    [Object.assign(new Error('Network Error'), { request: {} }), 'Server unreachable. Please try again later.'],
    [{ response: { status: 503 } }, 'Server unreachable. Please try again later.'],
    [{ response: { status: 418, data: { error_description: 'I am a teapot' } } }, 'Sign-in failed. Please try again.'],
    [undefined, 'Sign-in failed. Please try again.'],
  ])('maps %o to %j', (err, expected) => {
    expect(loginErrorMessage(err)).toBe(expected)
  })

  it('names the entered slug in the unknown-tenant message', () => {
    const err = { response: { status: 404, data: { error: 'unknown_tenant' } } }
    expect(loginErrorMessage(err, 'doesnotexist')).toBe('Tenant “doesnotexist” not found.')
  })

  it('shows a slug with message-syntax characters verbatim', () => {
    const err = { response: { status: 400, data: { error: 'invalid_slug' } } }
    expect(loginErrorMessage(err, "{x}@|'y")).toBe("Tenant “{x}@|'y” not found.")
  })
})
