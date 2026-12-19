# Launch Kit Admin Frontend

Admin dashboard for managing tenants, users, OAuth2 clients, contacts, segments, and email campaigns.

## Tech Stack

- Vue 3 (Composition API, `<script setup>`)
- Vite 7
- Tailwind CSS 4
- Vue Router 5
- Pinia 3 (state management)
- Axios (HTTP client)
- Heroicons (icons)
- Playwright (E2E tests)
- Vitest (unit tests)

## Project Structure

```
src/
  views/              Page components
    LoginView.vue        Login form
    DashboardView.vue    Overview stats
    UsersView.vue        User management (CRUD, role assignment)
    ClientsView.vue      OAuth2 client management
    ContactsView.vue     Marketing contacts (create, import, delete)
    SegmentsView.vue     Contact segments (CRUD, assign contacts)
    MailsView.vue        Reusable mail templates (create, edit, preview)
    CampaignsView.vue    Email campaigns (create, edit, send, stats)
    FlowsView.vue        Automated flows (YAML editor, enrollments)
    TenantsView.vue      Multi-tenant management (platform admin)
    TenantDetailView.vue Single-tenant configuration (SMTP, registration, keys)
    SettingsView.vue     User settings (password change)
  components/         Reusable UI
    AppLayout.vue       Main layout shell
    AppSidebar.vue      Navigation sidebar
    AppTopBar.vue       Top bar with tenant selector
    BaseModal.vue       Modal dialog
    BaseInput.vue       Form input
    BaseButton.vue      Button
    ConfirmDialog.vue   Confirmation prompt
    StatRow.vue         Row of figures (dashboard)
    RoleBadge.vue       User role badge
    ToastContainer.vue  Toast notifications
    ToastItem.vue       Single toast
  api/                HTTP client modules
    client.js           Axios instance (auth + tenant interceptors)
    auth.js             Login
    account.js          Password change
    users.js            Admin user API
    clients.js          Admin client API
    contacts.js         Admin contact API
    segments.js         Admin segment API
    campaigns.js        Admin campaign API
    tenants.js          Admin tenant API
  stores/             Pinia stores
    auth.js             JWT token, login/logout
    tenant.js           Tenant list, selector, platform admin flag
    toast.js            Toast notifications
  router/             Vue Router configuration
e2e/                  Playwright E2E tests (66 tests)
nginx.conf            Production Nginx config (SPA + backend proxy)
```

## Development

```bash
npm install
npm run dev     # http://localhost:3000
```

The Vite dev server proxies `/t/*` (tenant-scoped auth and marketing endpoints)
and `/platform/*` (platform-admin endpoints) to `http://localhost:8080` — see
`vite.config.js`. Start the backend first.

## Build

```bash
npm run build    # output: dist/
npm run preview  # preview production build
```

## Tests

```bash
npm run test          # Vitest unit tests
npm run test:coverage # Unit tests + coverage gate
npm run test:e2e      # Playwright E2E (requires running backend)
npm run test:e2e:ui   # Playwright with interactive UI
```

`test:coverage` fails when coverage drops below the thresholds in
`vite.config.js`. They sit a few points under current coverage, so they catch a
regression without blocking today's build — run it before pushing. Raise them as
coverage climbs; never lower them to make a build green. The HTML report lands in
`coverage/`.

E2E needs the Docker stack up, with `MAILER_MODE=capture` so the specs can assert
on sent mail (`cp .env.test .env` from the repo root, then `docker compose up -d`).

## Backend Connection

The `api/client.js` module creates three Axios instances that talk to the backend:

- `authClient` — base URL `/t/<slug>/auth`, for OIDC + user endpoints
- `marketingClient` — base URL `/t/<slug>/marketing`, for contacts/segments/campaigns
- `platformClient` — base URL `/platform`, for cross-tenant admin

All three attach `Authorization: Bearer <token>` from the auth store and clear
the token + redirect to `/login` on a 401. The tenant slug is read from the
tenant Pinia store on each request.

In production, Nginx serves the SPA with security headers (CSP, frame and
sniffing protection) and proxies `/t/` and `/platform/` to the launch-kit
container with `X-Forwarded-For` set to the connecting address (overwritten, as
Nginx is the edge), which the backend's rate limiter reads (see
`TRUSTED_PROXIES` in the root README). The CSP allows only same-origin scripts,
styles, fonts and requests, plus `data:` images: add no inline script or
external resource without widening it here and in `deploy/Caddyfile`.

## Environment Variables

| Variable | Default | Description |
|---|---|---|
| `VITE_DEFAULT_TENANT` | `default` | Slug used by the login page when no tenant is in the URL |
