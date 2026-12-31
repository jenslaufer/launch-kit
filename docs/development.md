# Developer Guide

## Project Structure

```
backend/
  main.go                  Entry point, routing, migrations, startup guard wiring
  middleware.go            CORS middleware (origin allowlist)
  middleware_ratelimit.go  Per-IP / per-account token-bucket rate limiter
  startup_guard.go         Refuses insecure boot configs (default passwords, CORS=*)
  compat.go                Backwards-compat request rewrites for legacy URLs
  iam/
    handlers.go            OAuth2/OIDC + admin endpoints
    token.go               JWT creation/validation (RS256), JWKS, PKCE
    store.go               Users, clients, auth codes, refresh tokens, RSA keys
    registry.go            Per-tenant TokenService cache
    models.go              Data models (User, Client, TokenResponse, etc.)
  marketing/
    handlers.go            Contacts, segments, campaigns admin + public
    store.go               Marketing data layer
    sender.go              Async campaign sender, per-tenant SMTP
    models.go              Contact, Segment, Campaign, CampaignStats
    mail_*.go              Reusable mail templates ("mails") + migration
    flow_parser.go         YAML flow definition parser
    flow_executor.go       Flow enrollment / step advancement worker
    flow_store.go          Flow, flow_enrollments, flow_send_log, flow_webhook_log
    flow_triggers.go       Event → enrollment dispatch
    s3.go                  S3 attachment upload / signed-URL fetch
    tracking.go            Open + click tracking pixel/redirect
  tenant/
    tenant.go              Tenant model, store, middleware, registration policy
    export_import.go       Tenant JSON import/export + batch import
  tenantctx/
    tenantctx.go           Request context helpers (tenant ID + slug)
  audit/                   Append-only admin action log (audit_logs table)
  suppression/             Suppression list, send guard, admin API; ses.go: SES/SNS adapter
  csrf/                    Double-submit CSRF token middleware for cookie sessions
  urlguard/                SSRF guard for outbound webhook URLs
  pathutil/                Tenant/domain URL prefix stripping helpers

frontend/                  Vue 3 admin UI (see frontend/README.md)
example/                   Demo app (FastAPI + Vue 3)
deploy/                    Production compose stack, deploy and backup scripts
tools/                     Admin tool for operators and agents
skills/                    Agent skills (see docs/agents.md)
```

## Running Locally

### Prerequisites

- Go 1.26+
- Node.js 22+ and npm
- Docker and Docker Compose (for full stack)

### Backend

```bash
cd backend
go build -o launch-kit .
# The startup guard rejects well-known default passwords. Generate a strong one,
# or set DEV_MODE=1 for local development.
ADMIN_EMAIL=admin@local \
  ADMIN_PASSWORD="$(openssl rand -base64 24)" \
  DEFAULT_TENANT=default \
  ./launch-kit
```

The backend starts on port 8080. SQLite database is created automatically.

### Frontend

```bash
cd frontend
npm install
npm run dev
```

Dev server starts on port 3000. Vite proxies `/t/*` and `/platform/*` to `http://localhost:8080` (see `frontend/vite.config.js`).

### Full Stack (Docker)

```bash
cp .env.example .env
docker compose up
```

### Demo App

A FastAPI and Vue app that signs in through Launch Kit:

```bash
docker compose build   # in the repo root; needs the root .env, builds the images the demo uses
cd example && cp .env.example .env && docker compose up
```

| Service | Port | Purpose |
|---|---|---|
| Launch Kit | `:8080` | Auth endpoints (direct access) |
| Admin UI | `:3001` | Platform admin UI |
| Demo frontend | `:4000` | Example app (register, login, notes) |
| Demo backend | internal | FastAPI, validates tokens via JWKS |

For local use only: `example/.env.example` sets `DEV_MODE=1` and public demo
passwords. The ports listen on `127.0.0.1`, and the backend refuses the demo
admin password once `DEV_MODE` is off.

## Running Tests

```bash
# Backend — Go unit + integration tests
cd backend && go test ./...

# Frontend — Vitest unit tests
cd frontend && npm run test

# Frontend — Playwright E2E tests (requires docker compose up)
cd frontend && npx playwright test
```

E2E tests need a running Launch Kit instance. The test environment is configured in `.env.test`.

To run them against a stack on another port (port 3000 taken, an isolated
gate run), override the port through the environment instead of editing files.
Shell variables win over `--env-file`:

```bash
export EXTERNAL_PORT=18080 ISSUER_URL=http://localhost:18080 CORS_ORIGINS=http://localhost:18080
docker compose -p e2e --env-file .env.test up --build -d
cd frontend && E2E_BASE_URL=http://localhost:18080 npx playwright test
```

The demo app works the same way with `IAM_PORT`, `EXTERNAL_PORT`, `DEMO_PORT`,
`ISSUER_URL`, `OIDC_ISSUER_URL`, `VITE_OIDC_ISSUER_URL` and `CORS_ORIGINS`
(the new `EXTERNAL_PORT` and `DEMO_PORT` origins; the demo frontend calls the
IAM from the browser) for the stack, and
`DEMO_BASE_URL` / `DEMO_IAM_URL` for its Playwright run. `example/.env.example`
runs as is (`DEV_MODE=1`, `OIDC_CLIENT_SECRET` matching `demo-backend-service`
in `example/tenant-demo.json`); `backend/example_config_test.go` keeps the two
files in sync.

## Adding a New API Endpoint

1. **Write the handler** in the appropriate package (`iam/handlers.go` or `marketing/handlers.go`):

```go
func (h *Handler) MyEndpoint(w http.ResponseWriter, r *http.Request) {
    if r.Method != http.MethodPost {
        WriteError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
        return
    }
    // For admin endpoints:
    if _, ok := h.requireAdmin(w, r); !ok {
        return
    }
    // Tenant-scoped store:
    store := h.tenantStore(r)
    // ...
    WriteJSON(w, http.StatusOK, result)
}
```

2. **Add store methods** if the endpoint needs new data access (`iam/store.go` or `marketing/store.go`).

3. **Register the route** in `main.go`:

```go
mux.HandleFunc("/my-endpoint", iamHandler.MyEndpoint)
```

## Adding a New Frontend View

1. **Create the Vue component** in `frontend/src/views/MyView.vue`.

2. **Add the route** in `frontend/src/router/index.js`:

```js
{ path: '/my-view', component: () => import('../views/MyView.vue') }
```

3. **Add a sidebar entry** in `frontend/src/components/AppSidebar.vue`.

4. **Create an API module** in `frontend/src/api/my-resource.js` using the shared client:

```js
import apiClient from './client.js'

export const getMyResources = () => apiClient.get('/my-resources').then(r => r.data)
```

The `apiClient` automatically attaches the `Bearer` token.

## Code Conventions

### Error Responses

All errors use the standard format:

```json
{"error": "error_code", "error_description": "Human-readable message"}
```

Common error codes: `invalid_request`, `invalid_grant`, `invalid_token`, `insufficient_scope`, `server_error`, `not_found`.

### Auth Middleware

- `requireAdmin(w, r)` — validates Bearer token + admin role. Platform admins can access any tenant.
- `requireAuth(w, r)` — validates Bearer token, any role.
- `CheckAdminCrossTenant(...)` — validates platform admin (default tenant admin only). Used for tenant management endpoints.

### Tenant Context

Every handler gets the tenant from the request context:

```go
tenantID := tenantctx.FromContext(r.Context())
slug := tenantctx.SlugFromContext(r.Context())
store := h.tenantStore(r)  // returns a tenant-scoped store
```

### Frontend API Client

`frontend/src/api/client.js` creates an Axios instance that:
- Adds `Authorization: Bearer <token>` from the auth store
- Redirects to `/login` on 401 responses

## Database Schema

SQLite with WAL mode and foreign keys. Tables:

| Table | Key Columns | Description |
|---|---|---|
| `tenants` | id, slug, name, registration_enabled, smtp_* | Tenant registry |
| `users` | id, tenant_id, email, password_hash, name, role, reset_token, email_verified | User accounts |
| `signup_tokens` | token_hash, tenant_id, email, name, expires_at | Sign-ups waiting for their verification link |
| `signup_notices` | tenant_id, email, sent_at | Last "you already have an account" mail per address |
| `clients` | id, tenant_id, name, redirect_uris, post_logout_redirect_uris, public, can_create_tenants, api_key_scopes | OAuth2 clients |
| `client_capabilities` | client_id, capability | Platform capabilities of default-tenant clients (`platform:admin`, `suppression:write`) |
| `api_keys` | id, tenant_id, client_id, user_id, key_hash, prefix, scopes, expires_at, last_used_on | Personal API keys (SHA-256 of the key); revoking deletes the row |
| `auth_codes` | code, tenant_id, client_id, user_id, code_challenge, auth_time, session_id | Authorization codes (PKCE) |
| `refresh_tokens` | token, tenant_id, client_id, user_id, revoked, auth_time, session_id | Refresh tokens (`session_id`: SSO session, revoked on logout) |
| `sessions` | id_hash, tenant_id, user_id, auth_time, expires_at | SSO sessions (SHA-256 of the `lk_session` cookie) |
| `session_amr` | session_id, amr | Sign-in methods of an SSO session; no row means `["pwd"]` |
| `two_factor` | user_id, secret, active, last_step | TOTP secret per user, sealed with `KEY_ENCRYPTION_KEY`; `last_step` refuses a used code |
| `two_factor_recovery` | user_id, code_hash | Hashes of the single-use recovery codes |
| `two_factor_failures` | user_id, failed_at | Wrong codes per account, for the 15-minute block |
| `two_factor_pending` | id_hash, user_id, failures, expires_at | Sign-ins waiting for their code (SHA-256 of the `lk_2fa` cookie) |
| `keys` | id, tenant_id, private_key_pem, active, expires_at | Per-tenant RSA keys |
| `federated_identities` | provider, provider_sub, user_id, tenant_id | Login-with-Google identity links, unique per (provider, provider_sub, tenant_id) |
| `contacts` | id, tenant_id, email, unsubscribe_token, invite_token, consent_source | Marketing contacts |
| `contact_properties` | contact_id, tenant_id, key, value | Arbitrary contact key/value properties |
| `segments` | id, tenant_id, name, description | Contact segments |
| `contact_segments` | contact_id, segment_id | Many-to-many junction |
| `lead_confirmations` | id, tenant_id, segment_id, email, attributes, token_hash, expires_at | Leads waiting for their double opt-in |
| `mails` | id, tenant_id, slug, subject, html_body, attachment_ids | Reusable mail templates |
| `campaigns` | id, tenant_id, subject, html_body, status, mail_id, mail_snapshot | Email campaigns |
| `campaign_segments` | campaign_id, segment_id | Campaign targeting |
| `campaign_recipients` | id, campaign_id, contact_id, status, opened_at | Delivery tracking |
| `attachments` | id, tenant_id, s3_key, filename, content_type, size_bytes | S3 attachment registry (keys scoped under `tenants/<id>/`) |
| `flows` | id, tenant_id, name, trigger_event, yaml_definition, status | Automated email flows |
| `flow_enrollments` | id, flow_id, contact_id, current_step, status, next_run_at | Contact enrollment state |
| `flow_send_log` | id, enrollment_id, step_index, campaign_id, mail_id | Idempotency log for flow sends |
| `flow_step_log` | enrollment_id, step_index, tenant_id, applied_at | Steps already applied, so a retry does not repeat them |
| `flow_webhook_log` | id, enrollment_id, step_index, url_host, status_code | Outbound webhook attempt log |
| `tracking_events` | id, tenant_id, contact_id, event_type, email_slug, link_url | Open + click tracking |
| `notifications` | id, tenant_id, contact_id, team, message | Team notifications from flow steps |
| `audit_logs` | id, tenant_id, actor, action, target, result, detail | Append-only admin action log |
| `email_suppressions` | email, id, reason, detail, source, message_id, created_at | Addresses that hard-bounced, complained or were blocked by hand; global, no `tenant_id` |

All tables with `tenant_id` are scoped per tenant. Junction tables cascade on delete.

Migrations run automatically on startup — see the `migrate` function in
`backend/main.go`. New columns are added idempotently with `ALTER TABLE ... ADD
COLUMN`.

## Auth page styles

The hosted auth pages (login, password recovery, logout, unsubscribe) share
one stylesheet built with the Tailwind v4 standalone CLI.

- Edit `backend/iam/styles/auth.css` or the classes in `backend/iam/templates/`.
- Run `sh backend/scripts/build-css.sh` and commit `backend/iam/static/auth.css`.
- The Docker build runs `build-css.sh --check` and fails with
  `auth.css is stale` if the committed file does not match.

Templates use colors only through the role tokens (`bg-primary`, `text-muted`,
`border-border`, …); tenant themes override those variables at runtime.
