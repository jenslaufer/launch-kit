# Launch Kit

**Sign-in and email marketing for many apps, from one server — built to be run by agents as well as people.**

Launch Kit is a self-hosted, multi-tenant identity provider (OIDC/OAuth2) and
email marketing server in one Go binary, with a Vue admin UI. Every app or
customer gets its own tenant: its own users, signing keys, contacts, segments,
campaigns and automated email flows.

Everything the admin UI does is an API call, described in one OpenAPI spec.
A script or an AI agent can therefore set up a tenant, register an OAuth
client, create a sign-up segment and write a nurture sequence — no clicking
required. Apps and machines call the API with service tokens
(`client_credentials`); the operator tools use a platform client or the
platform admin login from `.env.agent`.

[![License: AGPL v3](https://img.shields.io/badge/License-AGPL_v3-blue.svg)](LICENSE)

## What It Does

**Identity & Access Management** — OIDC provider with authorization code + PKCE,
refresh tokens, client credentials for machines, RS256 JWTs with per-tenant RSA
keys, hosted login, sign-up with email verification, password reset, SSO across
a tenant's apps, optional **Login with Google**, optional two-factor sign-in
with an authenticator app (TOTP) and recovery codes. Your app only validates JWTs
via JWKS, so you can swap Launch Kit for Keycloak, Auth0 or Authentik by
changing three env vars.

**Email Marketing** — Contacts with attributes, segments, campaigns,
double opt-in lead capture for landing pages, automated flows (send, wait,
branch, webhook steps) written in YAML, open/click tracking with consent,
unsubscribe handling, per-tenant SMTP. Addresses that hard-bounced or
complained get no more mail, which protects your sending reputation: Amazon
SES reports them through a built-in adapter, any other provider through the
admin API.

**Multi-Tenant** — A platform admin manages all tenants; a tenant admin sees
only their own data. Per-tenant branding for the hosted sign-in pages.

## Architecture

```
Browser ──auth──> Launch Kit IAM (:8080)     <- OIDC endpoints
  |                     |
  | Bearer token        | JWKS (per-tenant RSA keys)
  v                     v
Your App API  <──validates── Public Keys via OIDC Discovery
```

## Quick Start

You need Docker with Docker Compose v2 and `openssl`.

```bash
git clone https://github.com/jenslaufer/launch-kit.git
cd launch-kit
cp .env.example .env
# The backend refuses to start with default passwords or without keys.
for k in ADMIN_PASSWORD SIGNING_KEY SMTP_ENCRYPTION_KEY KEY_ENCRYPTION_KEY; do
  sed -i.bak "s/^$k=$/$k=$(openssl rand -hex 32)/" .env
done
rm .env.bak   # sed -i.bak works with GNU and BSD (macOS) sed
docker compose up --build
```

Open http://localhost:3000 and log in as `admin@launch-kit.local` with the
`ADMIN_PASSWORD` from `.env` (open the file; do not paste it into a shared terminal or chat).

The frontend's Nginx serves the admin UI with security headers (CSP,
`X-Frame-Options`, `nosniff`, `Referrer-Policy`) and proxies `/t/` and
`/platform/` to the backend with `X-Forwarded-For` set to the connecting
client. The backend trusts that header only from `TRUSTED_PROXIES` (compose
default `172.16.0.0/12`, Docker's bridge pool), so rate limits apply per
client, not to one shared bucket. Nginx is the edge and overwrites the header;
put your own proxy in front of it and you must bind port 3000 to loopback and
switch it to appending (see
[TRUSTED_PROXIES](docs/deployment.md#trusted_proxies)).

Without `SMTP_HOST`, mails are not sent: the log shows recipient, subject, headers and body length, not the content.
Back up `SMTP_ENCRYPTION_KEY` and `KEY_ENCRYPTION_KEY`: without them, stored
SMTP passwords and signing keys cannot be read.

For a production server with HTTPS see [Run it in production](#run-it-in-production).

### Demo App (FastAPI + Vue 3)

```bash
cd example && cp .env.example .env && docker compose up
```

The example `.env` runs with `DEV_MODE=1` and public demo passwords; it is for
local use only. Its ports listen on `127.0.0.1` only, and the backend refuses
the demo admin password once `DEV_MODE` is off.

| Service | Port | Purpose |
|---|---|---|
| Launch Kit IAM | `:8080` | Auth endpoints (direct access) |
| Admin Frontend | `:3001` | Platform admin UI |
| Demo Frontend | `:4000` | Example app (register, login, notes) |
| Demo Backend | internal | FastAPI, validates tokens via JWKS |

## Run it in production

`deploy/` runs Launch Kit behind Caddy with automatic HTTPS and pinned images. You need:

- [ ] A Linux server with Docker Compose v2 and `openssl`.
- [ ] A domain with an A record pointing at the server, or `<server ip>.sslip.io` for a test.
- [ ] Ports 80 and 443 open from the internet. A host firewall (ufw, cloud firewall) must allow 80/tcp, 443/tcp and 443/udp; ufw also needs route rules ([details](deploy/README.md#prerequisites)).
- [ ] An SMTP account for verification and password-reset mails.

On the server:

```bash
git clone https://github.com/jenslaufer/launch-kit.git /opt/launch-kit && cd /opt/launch-kit/deploy
cp .env.example .env && chmod 600 .env
for k in SIGNING_KEY SMTP_ENCRYPTION_KEY KEY_ENCRYPTION_KEY; do sed -i "s|^$k=\$|$k=$(openssl rand -hex 32)|" .env; done
sed -i "s|^ADMIN_PASSWORD=\$|ADMIN_PASSWORD=$(openssl rand -base64 24)|" .env
# Set DOMAIN, ADMIN_EMAIL and SMTP_* in .env. LAUNCH_KIT_VERSION is pinned to v1.2.0.
./deploy.sh
curl -s https://<domain>/platform/health   # {"commit":"<7 hex>","status":"ok"}, the commit of the tag; the first certificate takes 1-2 minutes
```

Step by step, with firewall rules, updates and backups: [deploy/README.md](deploy/README.md). Reverse proxy, SMTP and key handling: [Deployment Guide](docs/deployment.md).

## Set up with an agent

Clone the repo, open it in your coding agent and paste this prompt. Pick one target:

```text
Set up Launch Kit in production on <this server | the server I reach with ssh user@host>. Use the launch-kit-setup skill in skills/ (or follow its steps if you cannot load skills). Ask me for the domain, the admin email and the SMTP provider; I type passwords into the env files myself. Ask me before every change to the host. Never print secrets.
```

For a local test instance, write "Set up Launch Kit in local test mode on this machine" instead. The skill builds the images, starts them and connects the admin tool.

The skills in `skills/` (agents that look in `.agents/skills` or `.claude/skills` find them through symlinks) then cover the rest: `launch-kit-tenant` (tenants, SMTP, branding), `launch-kit-app` (OIDC clients for your apps), `launch-kit-leads` (opt-in forms, segments, contacts), `launch-kit-mail` (mails, campaigns, flows) and `launch-kit-ops` (backup, update, key rotation, export). They call `tools/launch-kit-admin.mjs`, which logs in with the admin credentials in `.env.agent` (mode 600, git-ignored, from `.env.agent.example`). Deletes, sends and changes that can lock people out ask you first. See [AGENTS.md](AGENTS.md).

To use the skills outside a clone, for example to manage tenants of a running instance from any project, install the repo as a plugin. It brings the admin tool along. Keep the credentials in `~/.config/launch-kit/.env.agent` (or `$XDG_CONFIG_HOME/launch-kit/.env.agent`; mode 600, from `.env.agent.example`): the tool reads them there when the working directory has no `.env.agent`, so they never sit in a project you commit. Setting up a new instance still needs a clone.

| Agent | Install |
|---|---|
| Claude Code | `/plugin install launch-kit --marketplace jenslaufer/launch-kit` (before 2.1.275: `/plugin marketplace add jenslaufer/launch-kit`, then `/plugin install launch-kit@launch-kit`) |
| OpenAI Codex | `codex plugin marketplace add jenslaufer/launch-kit`, then `codex plugin add launch-kit@launch-kit` |
| GitHub Copilot CLI | `copilot plugin marketplace add jenslaufer/launch-kit`, then `copilot plugin install launch-kit@launch-kit` |
| VS Code (Copilot agent mode) | Command palette: *Chat: Install Plugin from Source*, enter `https://github.com/jenslaufer/launch-kit` |
| Gemini CLI | `gemini extensions install https://github.com/jenslaufer/launch-kit` |
| Cursor | *Customize → Plugins*, add from GitHub repository `jenslaufer/launch-kit` |

Inside a clone, agents may list the skills twice (project and plugin); either copy works.

## Configuration

All environment variables are documented in [.env.example](.env.example). Key settings:

| Variable | Default | Description |
|---|---|---|
| `ISSUER_URL` | `http://localhost:8080` | Token issuer / base URL |
| `CORS_ORIGINS` | — | Comma-separated allowed origins |
| `ADMIN_EMAIL` | — | Seed admin email |
| `DEFAULT_TENANT` | — | Default tenant slug |
| `SMTP_HOST` | — | SMTP server (empty = log-only) |
| `SMTP_ENCRYPTION_KEY` | — | Required unless `DEV_MODE=1`. Encrypts stored tenant SMTP passwords; losing it makes them unreadable ([details](docs/deployment.md#smtp_encryption_key)) |
| `SMTP_ENCRYPTION_KEY_PREVIOUS` | — | Only during a key rotation: the old `SMTP_ENCRYPTION_KEY`; stored SMTP passwords are re-encrypted at startup ([details](docs/deployment.md#rotating-smtp_encryption_key)) |
| `KEY_ENCRYPTION_KEY` | — | Required unless `DEV_MODE=1`, at least 32 characters. Encrypts the RSA signing keys at rest; losing it makes them unreadable ([details](docs/deployment.md#key_encryption_key)) |
| `TWO_FACTOR_ENABLED` | — | `1` or `true` lets users add an authenticator app (TOTP) to their sign-in; unset = off ([details](docs/deployment.md#two-factor-sign-in)) |
| `PASSWORD_BREACH_CHECK` | — | `1` or `true` refuses new passwords from known data breaches (Have I Been Pwned); unset = off ([details](docs/deployment.md#password-rules)) |
| `GOOGLE_OAUTH_CLIENT_ID` | — | Enables Login with Google (unset = feature off). Apps that demand re-authentication need "Session age claims" enabled for the Google client (see docs/api.md) |
| `GOOGLE_OAUTH_CLIENT_SECRET` | — | Google OAuth client secret |
| `TRUSTED_PROXIES` | `172.16.0.0/12` (compose) | Proxy IPs/CIDRs whose `X-Forwarded-For` the rate limiter trusts ([details](docs/deployment.md#trusted_proxies)) |
| `SSO_SESSION_TTL` | `12h` | How long one sign-in covers every app of a tenant, and how long their refresh tokens live (Go duration, absolute) |

## Multi-Tenant

Each tenant gets isolated users, RSA keys, contacts, segments, and campaigns.

**Tenant routing** (priority order):
1. Path prefix: `/t/{slug}/auth/login`, `/t/{slug}/auth/jwks`, etc.
2. `DEFAULT_TENANT` fallback

**Access control:**
- **Platform admin** (default tenant) — manages all tenants
- **Tenant admin** — sees only their own data
- **Per-tenant registration** — `registration_enabled` flag controls `/register` (JSON API and the hosted "Konto erstellen" page; both verify the email before the account exists) and new accounts via Google login

## Using Launch Kit as OIDC Provider

Your app needs three env vars:

```env
OIDC_ISSUER_URL=http://localhost:8080/t/my-app
OIDC_JWKS_URI=http://launch-kit:8080/t/my-app/auth/jwks
OIDC_AUDIENCE=
```

To switch to Keycloak, Auth0, or any OIDC provider — change these three vars. No code changes.

## API

50+ API endpoints covering OIDC/Auth, user management, marketing (contacts, segments, campaigns), and tenant administration.

Every endpoint is described in the OpenAPI 3.1 spec [`backend/openapi.yaml`](backend/openapi.yaml), served at `GET /platform/openapi.yaml`. Coding agents start at `GET /llms.txt`. [API Reference](docs/api.md) explains routing, tokens, errors, rate limits, the flow grammar and template variables.

## Admin UI

The admin UI (`frontend/`, Vue 3 and Tailwind CSS 4) speaks German and English and has a light and a dark theme.

- **Tokens.** Colours, shadow, radius and fonts are role tokens in one `@theme` block in `frontend/src/style.css` (`--color-surface`, `--color-muted`, `--color-danger`, …). Components use only the utilities Tailwind generates from them: `bg-surface`, `text-muted`, `border-border`, `rounded-(--radius)`. No palette classes such as `bg-slate-900` or `text-white`, no accent colour: colour marks status only. The tokens shared with the hosted sign-in pages must match `backend/iam/styles/auth.css`; `src/__tests__/tokens.test.js` checks that and the contrast ratios.
- **Themes.** The theme follows the system. On Settings an admin can pin light or dark; `src/theme.js` stores the choice as `lk-theme` in `localStorage` and sets `data-theme` on `<html>`. The dark values sit in `style.css` twice, under `prefers-color-scheme: dark` and under `:root[data-theme="dark"]`, and must stay equal.
- **Languages.** `vue-i18n` with `src/locales/de.json` and `src/locales/en.json`. The browser language picks German or English; Settings stores a choice as `lk-locale`. Every user-facing string is a key in both files, and `src/__tests__/locales.test.js` checks that they hold the same keys. The German UI calls a tenant "Mandant".
- **Styleguide.** Platform admins open `/styleguide`. It shows every token in both themes and every shared component in its states, built from `src/views/StyleguideView.vue`. It is the visual reference: a new shared component goes there too.
- **Guard.** `src/__tests__/designGuard.test.js` fails for any `.vue` file with a palette class or a hard-coded user-facing string. There is no escape list.

## Documentation

| Guide | Description |
|---|---|
| [API Reference](docs/api.md) | Routing, tokens, errors, rate limits, flow grammar; links the OpenAPI spec |
| [Deployment Guide](docs/deployment.md) | Docker, Nginx, SMTP, SQLite, security checklist |
| [Developer Guide](docs/development.md) | Project structure, local setup, adding endpoints/views |
| [Integration Guide](docs/integration.md) | OIDC flow, token validation, FastAPI/Vue examples |

## Email Template Variables

| Variable | Description |
|---|---|
| `{{.Name}}` | Contact name |
| `{{.Email}}` | Contact email |
| `{{.UnsubscribeURL}}` | Unsubscribe link |
| `{{.TrackingPixelURL}}` | Open tracking pixel (campaign sends only) |
| `{{.InviteURL}}` | Account activation link (campaign sends only) |
| `{{.ConfirmURL}}` | Double-opt-in confirmation link (only in a segment's confirmation mail) |
| `{{.Attr.<key>}}` | Contact attribute value (HTML-escaped, single pass). Missing key → empty. Lead capture rejects link-like values; a `_url`-key value renders only when it is an absolute `http(s)` URL, else empty. In an `href`, use only a `_url` key or an ID inside a fixed URL, after its path slash. |

Contact attributes (`{{.Attr.<key>}}`) are kept apart from the flow engine's
`contact_properties` on purpose: the public lead-capture endpoint writes
attributes, and it must never set flow-controlled keys such as
`tracking_consent` or `tag:*`. Flows get **read-only** access to attributes
through their own `user.attr(...)` namespace — they can branch on and forward
attributes but never write them, and a property named like an attribute is
never confused for it.

Conditions (`user.attr(<key>) == / != "<value>"`) and webhook body
placeholders (`{{user.attr(<key>)}}`): see
[Flow grammar](docs/api.md#flow-grammar).

## Security

RS256 JWT signing with per-tenant RSA keys, encrypted at rest. PKCE-enforced
OAuth2 flows. Rate limiting on auth and public endpoints. CSRF protection.
SSRF guard for webhooks. Audit logging for admin actions.

Found a vulnerability? Please report it privately, see [SECURITY.md](SECURITY.md).

## Contributing

Pull requests are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) first.

## License

[AGPL-3.0](LICENSE) © Solytics GmbH. If you offer a modified Launch Kit to users over a network,
the AGPL requires you to publish your changes under the same license. A commercial license
without that obligation is available from Solytics GmbH (solytics.de).
