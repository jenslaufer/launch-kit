# API Reference

Launch Kit exposes IAM (OIDC), marketing, and platform-admin endpoints. All
endpoints accept and return JSON unless noted otherwise. This page explains
the concepts that span endpoints; the per-endpoint reference is the
[OpenAPI spec](#endpoint-reference).

## Multi-Tenant Routing

Every non-platform request is scoped to a tenant. The router in `backend/main.go`
dispatches based on the URL prefix:

1. **Tenant + auth domain** — `/t/{slug}/auth/...` (the `/t/{slug}` and `/auth`
   prefixes are stripped before the auth mux sees the request).
2. **Tenant + marketing domain** — `/t/{slug}/marketing/...` (the `/t/{slug}`
   and `/marketing` prefixes are stripped before the marketing mux sees the
   request).
3. **Platform (no tenant)** — `/platform/...` for platform-admin operations and
   `/platform/health`.
4. **Agent entry point** — `GET /llms.txt` (no tenant, no auth): a markdown index for coding agents.

On the backend, any other path answers `404` (except the Google login callback
`/auth/google/callback`). `DEFAULT_TENANT` names the platform tenant; its
paths start with `/t/{slug}` too.

A **platform admin** (an admin of the platform tenant) manages all tenants. A
**tenant admin** sees only their own. `registration_enabled` decides per tenant
whether people can sign up, on the hosted page, through `POST /register` or with
a new Google login.

Legacy paths like `/t/{slug}/login` are 308-redirected to `/t/{slug}/auth/login`
(see `backend/pathutil/legacy.go`) — new integrations should use the domain
prefix directly.

```bash
# Auth (tenant-scoped)
curl http://localhost:8080/t/my-app/auth/login -d '{"email":"...","password":"..."}'

# Marketing admin (tenant-scoped)
curl http://localhost:8080/t/my-app/marketing/admin/contacts -H "Authorization: Bearer $TOKEN"

# Platform admin (no tenant)
curl http://localhost:8080/platform/admin/tenants -H "Authorization: Bearer $PLATFORM_TOKEN"
```

## Token Format

All tokens are RS256 JWTs signed with per-tenant RSA keys.

**Access token claims:**

```json
{
  "sub": "user-uuid",
  "iss": "http://localhost:8080/t/my-app",
  "aud": "client-id",
  "exp": 1700000000,
  "iat": 1699996400,
  "email": "user@example.com",
  "name": "User Name",
  "role": "user",
  "tid": "tenant-uuid"
}
```

Tokens expire after 1 hour. A token from tenant A fails signature validation on tenant B.

**Service token** (`client_credentials` grant) claims carry no user:

```json
{
  "sub": "client-id",
  "iss": "http://localhost:8080/t/my-app",
  "aud": "client-id",
  "exp": 1700000000,
  "iat": 1699996400,
  "tid": "tenant-uuid",
  "type": "client_credentials",
  "caps": ["tenant:create"]
}
```

`caps` appears only when the client has a capability (see the `token`
operation in the [OpenAPI spec](#endpoint-reference)). Service tokens get `403 insufficient_scope` on
user endpoints (`/password`) and, without `platform:admin`, on the IAM admin APIs.

A client of the platform tenant can carry [platform
capabilities](deployment.md#scoped-tokens-for-the-admin-tool-and-relays):
`platform:admin` acts as the platform admin on every tenant,
`suppression:write` allows `createSuppression` only.

Any other service token reaches the tenant's marketing and branding admin API
only when its client has `can_use_admin_api`. New clients start without it; set it
on `POST /clients` or `PUT /admin/clients/{id}`, or with the toggle in the
admin UI. The server reads the client on every request: turning the grant off
or deleting the client stops tokens already issued (`403` or `401`). Give the
grant to your own automation only; an app backend that only needs to verify
users does not need it.

**ID token** claims are the same plus `nonce` (when the app sent one),
`email_verified` and `auth_time`: the Unix time the user signed in. A code
issued from the SSO session and every refresh-issued ID token keep the
original sign-in time (OIDC Core §12.2). ID tokens issued before `auth_time` existed omit it on
refresh. ID tokens also carry `"token_use": "id"`; access tokens never do, so
`/logout` and the Bearer check can tell an ID token from an access token.
`amr` names how the user signed in: `["pwd","otp"]` (password and a TOTP or
recovery code), `["pwd"]` (password only) or `["fed"]` (Login with Google).
Codes from the SSO session and refresh-issued ID tokens repeat the `amr` of
the sign-in that started the session.

`email_verified` is `true` once the user proved they own the address, e.g. by
hosted sign-up (form or JSON `POST /register`), a password reset, or Google
sign-in with a verified address. Accounts created before JSON `/register`
required the verify link may still be `false`. `/userinfo` returns the same field,
read at request time, so it turns `true` right after a reset without a new
token. Apps can skip their own confirmation mail when it is `true`. Access
tokens never carry it.

**Bearer tokens must be access tokens.** Every endpoint that takes
`Authorization: Bearer` (`/userinfo`, `/password`, admin and marketing APIs)
rejects an ID token with `401 invalid_token`.

**Admin APIs accept only admin tokens.** Every `/admin/...` endpoint (IAM,
marketing) and every `/platform/admin/...` endpoint checks the token's `aud`:

- A user token must name the tenant issuer as its only audience (`aud` =
  `iss`). `POST /login` without `client_id` mints it; the admin UI signs in
  this way.
- A token issued to an app (`/login` with `client_id`, the authorization code
  flow, or a refresh) carries `aud` = the client id and is refused with
  `401 invalid_token` ("audience not accepted by the admin API"), even when
  the user is an admin. An app that leaks such a token cannot replay it
  against the admin API.
- An `aud` array counts only with exactly one entry: a token shared between
  the admin API and an app is refused.
- A service token (`client_credentials`) keeps `aud` = its own client id and
  its own-tenant and capability rules.
- A user token passes only while the user exists (`401 invalid_token`
  otherwise) and its stored role is `admin`. The server reads the role on
  every request: a demoted admin gets `403 insufficient_scope` at once, even
  with a token that still says `role: admin`.

`/userinfo` and `/password` do not check the audience: apps call them with
their own tokens.

## Error Format

All errors follow OAuth2 conventions:

```json
{
  "error": "invalid_request",
  "error_description": "human-readable message"
}
```

`error` is always a snake_case code; the sentence goes to
`error_description`. Some errors add fields that name what blocks the request
(`flow_ids`, `segments`, `slugs`, `fields`). The OAuth/OIDC endpoints
(`/authorize`, `/token`, `/revoke`, `/userinfo`, `/logout`) keep the codes RFC
6749 and OIDC define.

### Conventions

The admin endpoints (`/t/{slug}/auth/admin/*`, `/t/{slug}/marketing/admin/*`,
`/t/{slug}/marketing/events`, `/platform/admin/*`) follow these rules:

| Status | `error` | When |
|---|---|---|
| 400 | `invalid_request` | Bad input: a malformed id in the path, an invalid body, or a body field that references a resource that does not exist (e.g. a campaign's `mail_id` or `segment_ids`) |
| 401 | `invalid_token` | Missing, invalid or expired token |
| 403 | `insufficient_scope` | Valid token without the right: wrong role, service token on a user-only endpoint, token of another tenant |
| 404 | `not_found` | The resource named in the path does not exist |
| 405 | `method_not_allowed` | Method not supported on the path |
| 409 | `conflict` | Duplicate name, slug or email, or a resource blocked by its state (an active flow, a sent campaign, a mail in use) |
| 413 | `invalid_request` | Body too large |
| 500 | `server_error` | Store or internal failure |

- Authentication runs before the method check: an unauthenticated request
  with a wrong method gets 401, not 405.
- A list endpoint answers `[]` when empty, never `null`.
- `DELETE` answers 200 `{"status": "deleted"}`.
- Create and import answer 201.
- A body is a form only with `Content-Type: application/x-www-form-urlencoded`;
  every other body is read as JSON. This holds for the hosted pages that take
  both (`/activate`, `/reset-password`, `/forgot-password`, `/register`).

## Rate Limits

Token bucket per client IP and path, in requests per minute. `/login`,
`POST /authorize`, `/forgot-password` and the urlencoded `POST /register` add
a second bucket per account (the
`email` from a JSON or urlencoded body, parsed exactly like the endpoint's
handler parses it), so one account attacked from many IPs is still throttled.
The account bucket is per tenant: spending it in one tenant never limits the
same email in another, and a request to an unknown tenant charges none.
`/login` and `POST /authorize` share that account bucket, since both check the
same password. `POST /authorize` reads credentials from the body only;
credentials in the query string are ignored. `POST /password` has its own
account bucket per tenant and authenticated user, charged only after the
bearer token is verified, so a forged token spends no one's budget. Legacy paths without the domain
prefix (e.g. `/t/{slug}/authorize`) are not charged; their `308` target is.

Each `RATE_LIMIT_*` value must be a plain positive number (requests per
minute, e.g. `RATE_LIMIT_LOGIN=5`). Unset uses the default below. Any other
value (`5/1m`, `3/1h`, `0`, `abc`) stops the service at startup with an error
naming the variable.

| Path | Methods | Limit (env, default) | Per account |
|------|---------|----------------------|-------------|
| `/login` | all | `RATE_LIMIT_LOGIN`, 10 | POST |
| `/authorize` | POST; GET only with an `lk_session` cookie (own bucket, silent sign-in mints a code) | POST: `RATE_LIMIT_LOGIN`, 10; GET with session: `RATE_LIMIT_TOKEN`, 20 | POST |
| `/password` | POST only | `RATE_LIMIT_LOGIN`, 10 | POST (tenant + user, own bucket) |
| `/register` | POST only (GET renders the sign-up form, free) | `RATE_LIMIT_REGISTER`, 5 | urlencoded POST |
| `/forgot-password` | POST only (GET renders the form, free) | `RATE_LIMIT_FORGOT_PASSWORD`, 3 | POST |
| `/activate/{token}`, `/reset-password/{token}`, `/verify-email/{token}` | POST only (GET renders the form, free); one shared bucket | `RATE_LIMIT_LOGIN`, 10 | — |
| `/token`, `/logout`, `/revoke` | all (own bucket each) | `RATE_LIMIT_TOKEN`, 20 | — |
| `/api-keys` | POST only (GET renders the page, free) | `RATE_LIMIT_LOGIN`, 10 | — |
| `/introspect` | POST; per app (client), not per IP | `RATE_LIMIT_INTROSPECT`, 6000 | — |
| `/introspect` before the client secret is checked: the first call after a start or a rotation, and every failed one | POST; per IP and client | `RATE_LIMIT_TOKEN`, 20 | — |
| `/public/lead-capture` | all | `RATE_LIMIT_LEAD_CAPTURE`, 5 | — |
| `/confirm/{token}`, `/public/confirm` | all; hosted pages and the JSON endpoint share one bucket | `RATE_LIMIT_LEAD_CONFIRM`, 10 | — |

Over the limit: `429` with a `Retry-After` header (seconds). JSON body
`{"error":"too_many_requests","error_description":"rate limit exceeded"}`;
browser requests to `/authorize`, `/logout`, `/api-keys` and `/confirm/` (`Accept: text/html` or a
urlencoded form) and urlencoded posts to `/forgot-password`, `/register` and the
mail link forms get the German message
page "Bitte kurz warten" instead. `/token`, `/revoke`, `/introspect` and JSON posts keep the
JSON body.

`/public/lead-capture` also has a per-tenant cap across all IPs:
`LEAD_CAPTURE_TENANT_HOURLY` (default 100) submissions per hour (fixed window).
Every request that passes validation and names an existing segment counts,
including unsubscribed and existing contacts; unknown segments, honeypot hits
and `400` rejects do not. One IP may send at most a tenth of the cap per hour
and tenant, at least 1 (default: 10), so a single source cannot exhaust it
for everyone. Every request that passes validation spends the IP's share,
unknown segments included, so the share reveals no segment names. IPv6
clients share one budget per /64. At most 10000 IPs are tracked per tenant
and hour; beyond that new IPs get `429` until the window ends. The IP is the
one the rate limiter sees, so set `TRUSTED_PROXIES` behind a reverse proxy,
or every visitor shares the proxy's share. Over the cap or the IP's share:
`429` `{"error":"too_many_requests"}`
for known and unknown segments alike (no enumeration), nothing is stored or
mailed, and the first refusal by the tenant cap per window writes a log line
and a `lead_capture_capped` audit entry. Counts live in memory and reset on
restart. Trade-off: visitors behind one shared IP (an office NAT) share one
share.

## SSO Session

A sign-in on the hosted pages (password form or Google) sets the cookie
`lk_session` (HttpOnly, Secure unless `DISABLE_SECURE_COOKIE=true`,
SameSite=Lax, Path=`/t/{slug}/auth`, Max-Age=`SSO_SESSION_TTL`, default 12h).
The lifetime is absolute: silent sign-ins do not extend it. When the browser
presents a session of this tenant whose user still exists, `GET /authorize`
redirects straight back with a code, so one sign-in covers every app of the
tenant. Apps steer this with `prompt=login`, `prompt=none` and `max_age`; a
silent check that finds no usable session gets `error=login_required`.

- Only a SHA-256 of the cookie is stored; a session of another tenant is
  ignored.
- Every sign-in issues a new id and deletes the session the browser presented
  (Google: the one presented to `/google/start`).
- A sign-in whose session cannot be stored fails with 500 rather than issue
  tokens no logout could end.
- Expired sessions and auth codes are purged on each new one.
- Password change, password reset and user deletion end all sessions of the
  user and revoke the refresh tokens issued under them; deleting the tenant
  removes its sessions. Sessions are not exported.
- `GET /logout` ends the session in every app of the tenant.
- Codes and refresh tokens issued under a session carry it (rotation keeps
  it) and are redeemable only while it lives. So `SSO_SESSION_TTL`, not the
  30-day refresh lifetime, bounds how long an app stays signed in.
  Password-grant tokens (`POST /login`) carry no session and keep their 30
  days.
- ID tokens carry `auth_time`, the Unix time of the sign-in. A code issued
  from the session and every refresh-issued ID token keep the original time
  (OIDC Core §12.2); after a Google sign-in it is Google's `auth_time` when
  the ID token has one.
- With Login with Google, an app's `prompt=login` or `max_age` needs Google's
  `auth_time`. Enable it in the Google Auth Platform: Settings → Advanced
  Settings → "Session age claims". Without it, such a sign-in answers
  `error=login_required` (audited as `reason=missing_auth_time`). Sign-ins
  without a re-authentication demand still succeed, but their ID tokens omit
  `auth_time` and their SSO session satisfies no later `max_age`.

## Hosted Pages

The server renders the login, logout, sign-up, activation, password-reset,
forgot-password, unsubscribe and double-opt-in pages itself.

- The auth pages are German and share one responsive layout with the
  tenant's branding (logo, app name, theme, legal links; see the `branding`
  tag in the spec). The double-opt-in pages speak the segment's
  `confirm_locale` (`de` or `en`); the invalid-link page speaks both.
- Auth pages are sent with `Cache-Control: no-store` and
  `<meta name="referrer" content="no-referrer">`, so token URLs never leak via
  Referer.
- A request counts as a browser request when its `Content-Type` is
  `application/x-www-form-urlencoded` or its `Accept` header contains
  `text/html`. Browser requests get HTML pages (also for errors and `429`),
  API callers get JSON.
- The login, logout and sign-up set-password (`/verify-email/`) forms carry a
  hidden `csrf_token` (so do `/two-factor` and `/api-keys`) that must match the `lk_login_csrf` cookie (double submit, HMAC-signed with a key derived from
  `SIGNING_KEY`), plus a `Sec-Fetch-Site` check. Mail-link pages
  (`/activate/`, `/reset-password/`, `/unsubscribe/`, `/confirm/`) are
  authorized by their token alone.
- `/api-keys?client_id=...` lets a signed-in user create and revoke
  [API keys](integration.md#api-keys-for-your-users) for one app, in the
  tenant's language.
- Unknown email and wrong password yield byte-identical pages, and
  `POST /forgot-password` answers the same for every email, timing-padded
  (#299).
- Sign-up: while the tenant has `registration_enabled`, the login page links
  "Konto erstellen" to `GET /register` with the authorize query. The form
  asks for name and email only and answers the same for every email,
  timing-padded. A new email gets a verify link (`/verify-email/{token}`, 24
  hours); a known one, in any capitalisation, a hint to reset the password.
  Each address gets at most one of these mails per 5 minutes. Behind the link
  the user confirms the name and sets the password; only then the account exists, verified, and the browser
  goes on to the app's `redirect_uri` with a code. So nobody gets an account
  for an address they cannot read. The JSON `POST /register` runs the same
  flow: it answers `202 {"status":"verification_sent"}` for every valid
  email and sends the same mails. **Breaking change:** it used to create an
  unverified account at once (201, or 409 for a known email). An optional
  `password` in the body is checked (8 to 72 bytes, [password rules](deployment.md#password-rules)) but never stored; the
  user sets the password behind the link.
- Mail links open a new tab: the verify link of the sign-up, and the app
  login linked after a password reset. The app's callback then runs in that
  tab. An app that keeps its PKCE `state` and `code_verifier` in
  `sessionStorage` finds none there. The fix: if the callback finds no stored
  `state`, discard the code and start the login once more, silently. The SSO
  session answers `GET /authorize` at once with a fresh code, without the
  form. Retry once only, then show the error.

## Endpoint Reference

Every endpoint — path, methods, parameters, request and response bodies,
status and error codes, security — is described in the OpenAPI 3.1 spec
[`backend/openapi.yaml`](../backend/openapi.yaml). A running instance serves
it at `GET /platform/openapi.yaml`; load it into Postman, Swagger UI, Redoc or
a client generator. The outbound flow webhooks are under its `webhooks` key.
OIDC metadata for clients comes from `/t/{slug}/auth/.well-known/openid-configuration`.

`backend/openapi_test.go` keeps the spec complete: a route registered in
`backend/main.go` without a spec entry fails `go test`.

| Tag | Covers |
|---|---|
| `auth` | Register, login, authorize, logout, token, userinfo, JWKS, discovery, revoke, password, activation, password reset, Google sign-in |
| `admin-users`, `admin-clients` | `/t/{slug}/auth/admin/users`, `/t/{slug}/auth/admin/clients`, `/t/{slug}/auth/clients` |
| `branding` | `/t/{slug}/auth/admin/branding/*`, `theme.css`, `logo` |
| `contacts`, `segments`, `mails`, `campaigns`, `attachments`, `flows`, `events` | `/t/{slug}/marketing/admin/*`, `/t/{slug}/marketing/events` |
| `public`, `tracking` | Lead capture, double opt-in, unsubscribe, open and click tracking |
| `debug` | Capture-mode helpers (`MAILER_MODE=capture` only) |
| `platform-tenants`, `platform` | `/platform/admin/tenants/*`, health, the spec, shared assets |

## Flow grammar

A flow is a YAML document with three keys:

```yaml
flow: welcome-series                 # name, unique per tenant
trigger: segment.added(newsletter)   # how contacts enter
steps:
  - send: welcome-mail
  - wait: 3d
  - if: user.opened(welcome-mail)
    then:
      - set: tag.engaged
    else:
      - send: reminder-mail
  - move: segment.customers
  - stop
```

An event-triggered flow that branches on an attribute and calls a webhook:

```yaml
flow: purchase-followup
trigger: event(purchase)
steps:
  - wait: 1d
  - if: user.attr(risk_level) == "high"
    then:
      - notify: support
    else:
      - add: segment.customers
  - webhook: https://example.com/hooks/purchase
    method: POST
    body:
      email: "{{user.email}}"
      score: "{{user.attr(score)}}"
  - goto: journey.welcome-series
```

**Triggers:**

| Trigger | Enrolls a contact when | Stored `trigger_event` |
|---|---|---|
| `segment.added(<segment-name>)` | it joins that segment (admin, import with `trigger_flows`, lead capture, or a flow step) | `segment_added:<name>` |
| `event(signup)`, `event(purchase)`, `event(win_back)` | `POST /events` sends that event | `signup`, `purchase`, `win_back` |
| `event(<name>)` | `POST /events` sends any other event name | `custom:<name>` |

Names match `\w[\w-]*`.

**Steps:**

| Step | Does |
|---|---|
| `send: <mail-slug>` | Sends the mail. The slug must exist when the flow is created, updated or activated |
| `wait: <n>m\|h\|d` | Waits minutes, hours or days (`30m`, `2h`, `3d`) |
| `move_to: <segment-name>` | Adds the contact to that segment, creating it if missing |
| `move: segment.<name>` | Adds the contact to that segment; in a `segment.added` flow it also removes the contact from the trigger segment (audit entry `flow_segment_remove`). Fires `segment.added` flows |
| `add: segment.<name>` | Adds the contact to that segment; fires `segment.added` flows |
| `remove: segment.<name>` | Removes the contact from that segment (audit entry `flow_segment_remove`). A contact that is no member is skipped; a missing segment fails the step |
| `set: tag.<name>` / `set: remove-tag.<name>` | Sets or removes a tag (property `tag:<name>`) |
| `set: <key> = "<value>"` | Sets a contact property |
| `set: <key> + <n>` / `set: <key> - <n>` | Adds to or subtracts from a numeric property |
| `notify: <team>` | Creates an entry for `GET /admin/notifications?team=<team>` (lowercase slug, ≤ 64 chars) |
| `goto: journey.<flow-name>` | Ends this enrollment and enrolls the contact in that flow; cycles are refused |
| `webhook: <url>` | Calls the URL; optional keys `method` (`POST` default, `PUT`, `PATCH`) and `body` (a map of scalar values with placeholders, see below). Private and internal addresses are refused |
| `if: <condition>` with `then:` and optional `else:` | Branches; see conditions below. `if` blocks do not nest |
| `stop` | Ends the enrollment |

Any other key, a malformed value or a missing `flow`, `trigger` or `steps`
answers 400 `invalid_request` with the step number in the description.

### Conditions and webhook bodies

`if` steps branch on a condition expression. Only these forms are accepted; any
other expression is rejected at flow create/activate time with `400
invalid_request`:

| Condition | True when |
|---|---|
| `user.property(<key>) == "<value>"` | Contact property `<key>` equals `<value>` |
| `user.property(<key>) != "<value>"` | Contact property `<key>` differs from `<value>` |
| `user.attr(<key>) == "<value>"` | Contact attribute `<key>` equals `<value>` |
| `user.attr(<key>) != "<value>"` | Contact attribute `<key>` differs from `<value>` |
| `user.segment(<slug>)` | Contact is in segment `<slug>` |
| `not user.segment(<slug>)` | Contact is not in segment `<slug>` |
| `user.opened(<mail-slug>)` | Contact opened that mail |
| `user.clicked(<mail-slug>)` | Contact clicked a link in that mail |

Attribute keys must match `^[a-z0-9_]{1,40}$`; any other key is rejected. A
missing attribute reads as the empty string, so `user.attr(x) == ""` is true and
`user.attr(x) != "y"` is true when `x` is unset. Attributes are read-only here
and live in their own namespace: a contact property named `risk_level` never
satisfies `user.attr(risk_level)`. If the contact cannot be loaded (database
error), the `if` step fails and is retried like any other failed step; it never
falls back to the empty string.

`webhook` step bodies render these placeholders per contact; a missing value
renders empty:

| Placeholder | Renders |
|---|---|
| `{{user.email}}` | Contact email |
| `{{user.name}}` | Contact name |
| `{{user.property(<key>)}}` | Contact property `<key>` |
| `{{user.<key>}}` | Contact property `<key>` (shorthand) |
| `{{user.attr(<key>)}}` | Contact attribute `<key>` (read-only) |

A `{{user.attr(<key>)}}` placeholder whose key does not match
`^[a-z0-9_]{1,40}$` is rejected at flow creation, so a typo never silently sends
an empty field. Values are inserted verbatim and JSON-encoded; a value that
looks like a placeholder is not expanded.

Each `webhook` step sends `Content-Type: application/json` with the rendered
body as a JSON object of strings. Any 2xx counts as success; otherwise it
retries up to 4 attempts in total with backoff, then advances anyway. The
exact request is described under `webhooks` in the OpenAPI spec.

## Email Template Variables

Use Go template syntax in mail `html_body`:

| Variable | Description |
|---|---|
| `{{.Name}}` | Contact name, HTML-escaped |
| `{{.Email}}` | Contact email, HTML-escaped |
| `{{.UnsubscribeURL}}` | Unsubscribe link (inserted as is, not HTML-escaped) |
| `{{.TrackingPixelURL}}` | Open tracking pixel. Campaign sends only; in flow mails the placeholder stays as literal text |
| `{{.InviteURL}}` | Account activation link. Campaign sends only; in flow mails the placeholder stays as literal text |
| `{{.ConfirmURL}}` | Double-opt-in confirmation link; only in a segment's confirmation mail, which must contain it |
| `{{.Attr.<key>}}` | Contact attribute value, HTML-escaped (e.g. `{{.Attr.score}}`). A missing key renders as an empty string; a placeholder whose key is not `[a-z0-9_]{1,40}` is left untouched. Substitution is a single pass: a value that looks like a placeholder stays literal text. **URL safety:** the only safe ways to use an attribute in an `href` are a `_url` key or an ID inside a fixed URL, after its path slash (`https://example.com/r/{{.Attr.result_id}}`). A `_url` value renders only when it parses as an absolute `http(s)` URL, else empty. Other keys are HTML-escaped but not URL-checked. Lead capture rejects link-like values (see the `leadCapture` operation in the spec); `_url` values can come from tenant import. |

Attributes are kept apart from the flow engine's `contact_properties` on
purpose: the public lead-capture endpoint writes attributes and must never set
flow-controlled keys such as `tracking_consent` or `tag:*`. Flows can read
attributes through `user.attr(...)`, never write them (see
[Flow grammar](#flow-grammar)).
