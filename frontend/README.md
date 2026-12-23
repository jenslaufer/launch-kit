# Launch Kit Admin Frontend

Admin dashboard for managing tenants, users, OAuth2 clients, contacts, segments, and email campaigns.

## Tech Stack

- Vue 3 (Composition API, `<script setup>`)
- Vite 7
- Tailwind CSS 4
- Vue Router 5
- Pinia 3 (state management)
- vue-i18n (German and English)
- Axios (HTTP client)
- Heroicons (icons)
- Playwright (E2E tests)
- Vitest (unit tests)

## Project Structure

```
src/
  views/              One component per page
    LoginView.vue        Sign-in, with the two-factor step
    DashboardView.vue    Key figures
    UsersView.vue        Users and roles
    ClientsView.vue      OAuth2 clients
    ContactsView.vue     Contacts (create, import, delete)
    SegmentsView.vue     Segments and double opt-in
    MailsView.vue        Mail templates
    MailEditorView.vue   Edit and preview one mail
    CampaignsView.vue    Campaigns
    CampaignDetailView.vue  One campaign: send, figures
    FlowsView.vue        Automated flows
    FlowDetailView.vue   One flow: YAML editor, enrollments
    BrandingView.vue     Look of the hosted sign-in pages
    TenantsView.vue      All tenants (platform admin)
    TenantDetailView.vue One tenant (SMTP, registration, keys)
    SettingsView.vue     Password, theme, language
    StyleguideView.vue   Design tokens and components (platform admin)
  components/         Shared UI; the styleguide shows them
  composables/        Shared view logic (CRUD, confirm, unsaved changes)
  api/                One HTTP module per resource, on api/client.js
  stores/             Pinia: auth, tenant, toast
  locales/            de.json, en.json
  router/             Vue Router configuration
e2e/                  Playwright E2E tests
nginx.conf            Production Nginx config (SPA + backend proxy)
```

## Design

- **Tokens.** Colours, shadow, radius and fonts are role tokens in one `@theme` block in `frontend/src/style.css` (`--color-surface`, `--color-muted`, `--color-danger`, …). Components use only the utilities Tailwind generates from them: `bg-surface`, `text-muted`, `border-border`, `rounded-(--radius)`. No palette classes such as `bg-slate-900` or `text-white`, no accent colour: colour marks status only. The tokens shared with the hosted sign-in pages must match `backend/iam/styles/auth.css`; `src/__tests__/tokens.test.js` checks that and the contrast ratios.
- **Themes.** The theme follows the system. On Settings an admin can pin light or dark; `src/theme.js` stores the choice as `lk-theme` in `localStorage` and sets `data-theme` on `<html>`. The dark values sit in `style.css` twice, under `prefers-color-scheme: dark` and under `:root[data-theme="dark"]`, and must stay equal.
- **Languages.** `vue-i18n` with `src/locales/de.json` and `src/locales/en.json`. The browser language picks German or English; Settings stores a choice as `lk-locale`. Every user-facing string is a key in both files, and `src/__tests__/locales.test.js` checks that they hold the same keys. The German UI calls a tenant "Mandant".
- **Styleguide.** Platform admins open `/styleguide`. It shows every token in both themes and every shared component in its states, built from `src/views/StyleguideView.vue`. It is the visual reference: a new shared component goes there too.
- **Guard.** `src/__tests__/designGuard.test.js` fails for any `.vue` file with a palette class or a hard-coded user-facing string. There is no escape list.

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
[TRUSTED_PROXIES](../docs/deployment.md#trusted_proxies)). The CSP allows only same-origin scripts,
styles, fonts and requests, plus `data:` images: add no inline script or
external resource without widening it here and in `deploy/Caddyfile`.

## Environment Variables

| Variable | Default | Description |
|---|---|---|
| `VITE_DEFAULT_TENANT` | `default` | Slug used by the login page when no tenant is in the URL |
