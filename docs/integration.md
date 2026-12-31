# Integration Guide

How to use Launch Kit as the IAM and marketing backend for your application.

## Using Launch Kit as OIDC Provider

Your app delegates authentication to Launch Kit and validates JWTs. Three env vars are all you need:

```env
OIDC_ISSUER_URL=http://localhost:8080/t/my-app    # Must match `iss` claim
OIDC_JWKS_URI=http://launch-kit:8080/t/my-app/auth/jwks # Internal URL in Docker
OIDC_AUDIENCE=                                      # Optional audience check
```

To switch to Keycloak, Auth0, or any OIDC provider — change these three vars. No code changes.

## PKCE Authorization Code Flow

Step-by-step for a single-page app:

### 1. Register an OAuth2 Client

```bash
TOKEN=$(curl -s http://localhost:8080/t/my-app/auth/login \
  -H "Content-Type: application/json" \
  -d '{"email":"<tenant admin email>","password":"<password>"}' | jq -r .access_token)

curl -X POST http://localhost:8080/t/my-app/auth/clients \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"name": "My SPA", "public": true, "redirect_uris": ["http://localhost:4000/callback"]}'
```

Save the returned `client_id`. A public client (SPA, mobile app) gets no secret and must use PKCE. A server backend registers without `"public": true`, stores the `client_secret` from this response (shown only once) and sends it at the token endpoint: `client_id` and `client_secret` both as form fields, or both via HTTP Basic (then without the form `client_id`).

### 2. Generate PKCE Challenge

```javascript
function generatePKCE() {
  const verifier = crypto.randomUUID() + crypto.randomUUID()
  const encoder = new TextEncoder()
  const data = encoder.encode(verifier)
  return crypto.subtle.digest('SHA-256', data).then(hash => {
    const challenge = btoa(String.fromCharCode(...new Uint8Array(hash)))
      .replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
    return { verifier, challenge }
  })
}
```

### 3. Redirect to Authorize

```
http://localhost:8080/t/my-app/auth/authorize?
  response_type=code&
  client_id=CLIENT_ID&
  redirect_uri=http://localhost:4000/callback&
  scope=openid profile email&
  state=random-state&
  code_challenge=CHALLENGE&
  code_challenge_method=S256
```

The user sees a login form. After authentication, Launch Kit redirects to your `redirect_uri` with `?code=...&state=...`.

### 4. Exchange Code for Tokens

```bash
curl -X POST http://localhost:8080/t/my-app/auth/token \
  -d "grant_type=authorization_code" \
  -d "code=AUTH_CODE" \
  -d "redirect_uri=http://localhost:4000/callback" \
  -d "client_id=CLIENT_ID" \
  -d "code_verifier=VERIFIER"
```

Response:

```json
{
  "access_token": "eyJ...",
  "token_type": "Bearer",
  "expires_in": 3600,
  "refresh_token": "rt-...",
  "id_token": "eyJ..."
}
```

### 5. Refresh Tokens

```bash
curl -X POST http://localhost:8080/t/my-app/auth/token \
  -d "grant_type=refresh_token" \
  -d "refresh_token=rt-..." \
  -d "client_id=CLIENT_ID"
```

`client_id` is required; a confidential client also sends its `client_secret` the same way as in step 1.

## Two-Factor Sign-In

With `TWO_FACTOR_ENABLED=1` on the instance
([deployment guide](deployment.md#two-factor-sign-in)), each user can add an
authenticator app. Launch Kit hosts the page; your app only links to it, for
example in its account settings:

```html
<a href="https://auth.example.com/t/my-app/auth/two-factor" target="_blank" rel="noopener">Two-factor sign-in</a>
```

- The page turns the second factor on and off. From the next password sign-in
  on, the hosted login asks for the code; your app changes nothing.
- It needs the browser session of the hosted login (`SSO_SESSION_TTL`,
  default 12 hours). Without one it asks the user to sign in to the app first,
  so in a long-lived app the user signs out and in again.
- The setting belongs to the user in the tenant: one link covers every app of
  the tenant, but each tenant needs a link in at least one app.
- Hide the link while the switch is off: the page then answers 404.
- Add it only when no app of the tenant posts passwords to `POST /auth/login`
  (as the demo app does): that endpoint answers `401 mfa_required` for a user
  with a second factor. Move such an app to the
  [authorization code flow](#pkce-authorization-code-flow) first.
- The admin UI asks tenant admins for the code itself. The `otp` field it
  sends to that endpoint is not for apps: with `client_id` it is refused.
- To demand the second factor, check that the ID token's `amr` contains `otp`.
  If it does not, send the user to the page above, then to `/auth/authorize`
  with `prompt=login`: a running session keeps the `amr` of its sign-in.
  Google sign-ins carry `["fed"]` and skip the code.

## API Keys for Your Users

If your app has an API, its users can create keys for scripts and agents.
Launch Kit hosts the page, stores the keys and answers whether a key is valid.
Your app links to the page and checks each request.

**1. Define the scopes** on a confidential client (admin UI: Clients, or
`PUT /t/{slug}/auth/admin/clients/{id}`). Without scopes the client offers no
keys. An app with a public client registers a second, confidential client for
its API.

```json
{"api_key_scopes": ["orders:read", "orders:write"]}
```

**2. Link the page** in the app's account settings:

```html
<a href="https://auth.example.com/t/my-app/auth/api-keys?client_id=CLIENT_ID" target="_blank" rel="noopener">API keys</a>
```

The user picks a name, scopes and a lifetime of 30, 90 or 365 days, and sees
the key (`lkp_...`) once. A user with two-factor sign-in also enters a code.
Like the two-factor page, it needs the browser session of the hosted login.

**3. Check the key** at `POST /t/{slug}/auth/introspect` (RFC 7662, listed as
`introspection_endpoint` in discovery) with the client's id and secret:

```python
import httpx

def key_owner(key: str, scope: str) -> str:
    """User id behind an API key that has the scope."""
    r = httpx.post(f"{OIDC_ISSUER_URL}/auth/introspect", timeout=10,
                   data={"token": key, "client_id": CLIENT_ID, "client_secret": CLIENT_SECRET})
    r.raise_for_status()  # not an answer about the key: reply 503, never let it pass
    info = r.json()
    if not info["active"]:
        raise HTTPException(401, "invalid API key")
    if scope not in info["scope"].split():
        raise HTTPException(403, f"the key lacks the scope {scope}")
    return info["sub"]
```

- A valid key answers `active`, `sub` (the user id, as in the tokens),
  `client_id`, `scope` and `exp`. Everything else answers `{"active": false}`,
  also another client's key and any access, ID or refresh token.
- Cache an answer for at most 60 seconds: a revoked key works that much longer
  in your app. Rate limit: `RATE_LIMIT_INTROSPECT`, 6000 per minute and app.
- Limit failed keys per caller IP in your app. Made-up keys spend your app's
  budget, and past it your users' valid keys answer 503 too.
- A key ends when the user revokes it, when it expires, when the user or the
  client is deleted, or when the client defines none of its scopes any more.
  Defining a removed scope again brings its unexpired keys back.
- A changed or reset password does **not** end keys. The page tells the user,
  and a mail tells them about each new key, unless their address is
  suppressed (bounce or complaint).
- Keys open only your app's API. Launch Kit's own endpoints answer them 401.
- A tenant export carries `api_key_scopes` but no keys: after a move, users
  create new ones.

## Token Validation

Validate tokens using the JWKS endpoint. Tokens are RS256-signed.

**JWKS endpoint:** `GET /t/{slug}/auth/jwks`

**Key validation rules:**
- Algorithm: RS256
- Issuer (`iss`): must match `OIDC_ISSUER_URL`
- Audience (`aud`): optional, matches `client_id`
- Expiry (`exp`): tokens are valid for 1 hour
- Tenant (`tid`): tenant UUID for cross-tenant isolation
- Token use (`token_use`): reject `"id"`. ID tokens carry the same claims as
  access tokens but are no API credential; launch-kit's own endpoints answer
  them with `401 invalid_token`

## Example: FastAPI Backend

From `example/demo-backend/main.py` — a complete working example:

```python
import os
import jwt
from fastapi import Depends, FastAPI, HTTPException, status
from fastapi.security import HTTPBearer

OIDC_ISSUER_URL = os.environ["OIDC_ISSUER_URL"].rstrip("/")
OIDC_JWKS_URI = os.environ["OIDC_JWKS_URI"]
OIDC_AUDIENCE = os.environ.get("OIDC_AUDIENCE", "")

app = FastAPI()
security = HTTPBearer()
jwks_client: jwt.PyJWKClient = None

@app.on_event("startup")
def startup():
    global jwks_client
    jwks_client = jwt.PyJWKClient(OIDC_JWKS_URI, cache_jwk_set=True, lifespan=300)

def get_current_user(creds=Depends(security)) -> dict:
    """Validate JWT: signature via JWKS, issuer, expiry, no ID token."""
    try:
        signing_key = jwks_client.get_signing_key_from_jwt(creds.credentials)
        payload = jwt.decode(
            creds.credentials,
            signing_key.key,
            algorithms=["RS256"],
            issuer=OIDC_ISSUER_URL,
            audience=OIDC_AUDIENCE or None,
            options={"verify_aud": bool(OIDC_AUDIENCE)},
        )
        if payload.get("token_use") == "id":
            raise jwt.InvalidTokenError("id token is no access token")
        return {"sub": payload["sub"], "email": payload.get("email")}
    except jwt.InvalidTokenError as e:
        raise HTTPException(status.HTTP_401_UNAUTHORIZED, str(e))

@app.get("/api/dashboard")
def dashboard(user=Depends(get_current_user)):
    return {"email": user["email"], "message": "Welcome!"}
```

**Dependencies:** `pip install fastapi uvicorn PyJWT[crypto]`

**Environment:**
```env
OIDC_ISSUER_URL=http://localhost:8080/t/my-app
OIDC_JWKS_URI=http://launch-kit:8080/t/my-app/auth/jwks
```

## Example: Vue 3 Frontend

The demo app at `example/demo-frontend/` is a small Vue 3 SPA. It keeps its own
login form: it posts email and password to `POST /auth/login`, stores the
access token and sends it with each API request. That is enough for a demo. For
a real app use the [authorization code flow](#pkce-authorization-code-flow):
only the hosted login offers single sign-on, Google and the second factor.

Key configuration:

```env
VITE_OIDC_ISSUER_URL=http://localhost:8080/t/my-app
VITE_API_URL=/api
```

## Marketing API Integration

Marketing admin endpoints live under `/t/{slug}/marketing/admin/` — the
`/marketing` prefix is what the domain router uses to dispatch to the
marketing mux (see `backend/main.go`).

### Creating Contacts

```bash
curl -X POST http://localhost:8080/t/my-app/marketing/admin/contacts \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{"email": "alice@example.com", "name": "Alice"}'
```

The response includes an `invite_token` for the activation flow.

### Managing Segments

```bash
# Create a segment
curl -X POST http://localhost:8080/t/my-app/marketing/admin/segments \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{"name": "newsletter", "description": "Newsletter subscribers"}'

# Add a contact to the segment
curl -X POST http://localhost:8080/t/my-app/marketing/admin/segments/SEG_ID/contacts \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{"contact_id": "CONTACT_ID"}'
```

### Sending Campaigns

Campaigns are `{mail_id, segment_ids}` — the email content (subject, HTML,
attachments) lives on the `Mail` resource. The sender comes from the tenant's
SMTP settings (`smtp_from`, `smtp_from_name`) or the server's `SMTP_FROM`; a
mail's `from_name` and `from_email` are stored but not used when sending. Create the mail first,
then reference it from a campaign.

```bash
# 1. Create a reusable mail template
MAIL_ID=$(curl -sX POST http://localhost:8080/t/my-app/marketing/admin/mails \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{
    "slug": "welcome",
    "subject": "Welcome!",
    "html_body": "<h1>Hello {{.Name}}</h1><p><a href=\"{{.UnsubscribeURL}}\">Unsubscribe</a></p>"
  }' | jq -r .id)

# 2. Create a campaign targeting a segment
curl -X POST http://localhost:8080/t/my-app/marketing/admin/campaigns \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d "{\"mail_id\": \"$MAIL_ID\", \"segment_ids\": [\"SEG_ID\"]}"

# 3. Send it
curl -X POST http://localhost:8080/t/my-app/marketing/admin/campaigns/CAMPAIGN_ID/send \
  -H "Authorization: Bearer $ADMIN_TOKEN"
```

Delivery is asynchronous. Check progress with `GET /t/my-app/marketing/admin/campaigns/CAMPAIGN_ID/stats`.

## Lead Capture with Double Opt-In

A landing page posts its form to the public lead-capture endpoint. With double
opt-in, the address joins the segment only after the person clicks the link in
a confirmation mail, so nobody can sign up a third party (GDPR, UWG §7).

Without `confirm_mail_slug` the address joins the segment at once and the
segment's flows start. An address that is already in the segment starts no
flow again, so a repeated submit never mails the same person twice.

```bash
# 1. A confirmation mail; its html_body must contain {{.ConfirmURL}}
curl -X POST http://localhost:8080/t/my-app/marketing/admin/mails \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{
    "slug": "confirm-de",
    "subject": "Bitte bestätige deine Anmeldung",
    "html_body": "<p>Hallo {{.Name}},</p><p><a href=\"{{.ConfirmURL}}\">Anmeldung bestätigen</a></p>"
  }'

# 2. A segment that sends it; confirm_locale picks the page language (de|en)
curl -X POST http://localhost:8080/t/my-app/marketing/admin/segments \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{"name": "free-de", "confirm_mail_slug": "confirm-de", "confirm_locale": "de"}'
```

The form on any domain:

```html
<form id="lead">
  <input type="email" name="email" required>
  <input type="text" name="hp" hidden tabindex="-1" autocomplete="off">
  <button>Subscribe</button>
</form>
<p id="lead-done" hidden>Almost done: check your inbox and confirm your address.</p>
<script>
document.getElementById('lead').addEventListener('submit', async (e) => {
  e.preventDefault();
  const f = new FormData(e.target);
  await fetch('https://auth.example.com/t/my-app/marketing/public/lead-capture', {
    method: 'POST',
    headers: {'Content-Type': 'application/json'},
    body: JSON.stringify({email: f.get('email'), hp: f.get('hp'), segment: 'free-de'}),
  });
  e.target.hidden = true;
  document.getElementById('lead-done').hidden = false;
});
</script>
```

The endpoint answers `200 {"status":"ok"}` for every valid submission, so the
thank-you text must say "check your inbox", never "you are subscribed". The
confirmation step:

1. Launch Kit stores the submission as pending and mails the confirmation link
   (valid 7 days; at most one mail per address and 10 minutes).
2. The link opens a page with one confirm button (`GET` changes nothing, mail
   scanners open links).
3. The button `POST`s; the contact joins the segment and its `segment.added`
   flows start. The page says so in the segment's language.

Segments without `confirm_mail_slug` add the contact at once (single opt-in).
Details: operation `leadCapture` in the [OpenAPI spec](../backend/openapi.yaml).

### Confirming on your own page

The hosted confirmation pages show your branding but a fixed text. To use the
moment of confirmation yourself (deliver the lead magnet, show the next step),
give the segment a `confirm_page_url`:

```bash
curl -X PUT http://localhost:8080/t/my-app/marketing/admin/segments/$SEGMENT_ID \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{"confirm_page_url": "https://my-app.example/bestaetigen"}'
```

The mail then links to `https://my-app.example/bestaetigen#t=<token>`. The
token sits in the fragment, so browsers send it neither to your server nor in a
`Referer`. The page confirms with one button (mail scanners open links, so
never confirm on load):

```html
<meta name="referrer" content="no-referrer">
<button id="confirm" hidden>Anmeldung bestätigen</button>
<p id="result"></p>
<script>
const token = new URLSearchParams(location.hash.slice(1)).get('t');
history.replaceState(null, '', location.pathname + location.search);
const btn = document.getElementById('confirm');
const out = document.getElementById('result');
if (!token) {
  out.textContent = 'Der Link ist ungültig.';
} else {
  btn.hidden = false;
  btn.addEventListener('click', async () => {
    btn.disabled = true;
    const r = await fetch('https://auth.example.com/t/my-app/marketing/public/confirm', {
      method: 'POST',
      headers: {'Content-Type': 'application/json'},
      body: JSON.stringify({token}),
    });
    const status = r.ok ? (await r.json()).status : null;
    btn.hidden = true;
    out.textContent =
      status === 'confirmed' ? 'Danke! Hier ist dein Download: …' :
      status === 'unsubscribed' ? 'Du hast unsere E-Mails abbestellt. Dabei bleibt es.' :
      r.status === 429 ? 'Bitte versuche es in einer Minute erneut.' :
      'Der Link ist ungültig oder abgelaufen.';
  });
}
</script>
```

Serve the page with `Referrer-Policy: no-referrer` as well. Post JSON, not a
form: a form post gets the HTML rate-limit page instead of a status code.
Links from mails sent before you set the URL keep opening the hosted page.

## Invite-Based Onboarding Flow

Launch Kit supports an invite flow where contacts become users:

1. **Create a contact** via `POST /marketing/admin/contacts` — returns an `invite_token`
2. **Send an invite email** with a campaign whose mail contains `{{.InviteURL}}`
3. **User clicks the link** — `GET /auth/activate/{token}` renders a password form
4. **User sets password** — `POST /auth/activate/{token}` creates the user account
5. **User can now log in** via `/auth/login` or the OAuth2 flow

This enables a subscribe-then-activate pattern. The demo app at `example/demo-backend/main.py` shows a complete implementation of the subscribe → activate → login flow.

`POST /auth/activate/{token}` allows `RATE_LIMIT_LOGIN` (default 10) requests per minute and IP. The demo posts it from its backend, so all its users share one IP and one budget (the demo raises the limit). Prefer the hosted form behind `{{.InviteURL}}`, or forward the client IP from a proxy listed in `TRUSTED_PROXIES`.

## Tenant Import/Export for Data Migration

### Export a Tenant

```bash
curl http://localhost:8080/platform/admin/tenants/TENANT_ID/export \
  -H "Authorization: Bearer $PLATFORM_ADMIN_TOKEN"
```

Returns the tenant config. The default `mode=seed` holds users, clients, segments, contacts, mails and draft campaigns, without passwords, client secrets or the SMTP password. `mode=migration` adds every campaign with its status and recipients, the SMTP password, and the password and client-secret hashes, sealed with `SMTP_ENCRYPTION_KEY` when it is set (unsealed without it): the target opens them only with the same key (current or `SMTP_ENCRYPTION_KEY_PREVIOUS`) and in the field they were exported in. Each value also belongs to its owner: keep user emails, client IDs and `smtp_host`, `smtp_port`, `smtp_user` as exported. An edited one makes the import answer 400 and name the entry. After the import, only the SMTP settings can change (`updateTenant`). Values in exports from v1.1.0 or older (`sealed:v1:`) are checked by their shape only: import them unedited, then delete the file. Import into the same or a newer version: an older one does not know the seal format.

### Import to Another Instance

Take the exported JSON, add passwords, and import:

```bash
curl -X POST http://localhost:8080/platform/admin/tenants/import \
  -H "Authorization: Bearer $PLATFORM_ADMIN_TOKEN" \
  -d @tenant-export.json
```

If the slug or a client ID already exists, the import answers 409 `conflict` and changes nothing. Only the batch import skips existing slugs.

### Batch Migration

Import multiple tenants in one request:

```bash
curl -X POST http://localhost:8080/platform/admin/tenants/import-batch \
  -H "Authorization: Bearer $PLATFORM_ADMIN_TOKEN" \
  -d '[{"slug":"app-1",...}, {"slug":"app-2",...}]'
```

Returns per-tenant results with status, created client credentials, or errors.
