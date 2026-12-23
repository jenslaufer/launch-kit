---
name: launch-kit-tenant
description: Create and configure a Launch Kit tenant - slug, registration, SMTP, first tenant admin, branding - through the platform admin API. Use when asked to "create a tenant", "add a tenant", "set up SMTP for a tenant", "make someone tenant admin", "enable registration", or "brand the login page".
---

# Tenants

A tenant is one app or product: its own users, signing keys, clients, contacts and branding. The issuer is `<LAUNCH_KIT_URL>/t/<slug>`. Every command below runs from the repo root and authenticates as a platform-tenant client (`LAUNCH_KIT_CLIENT_ID` and `LAUNCH_KIT_CLIENT_SECRET`, see `launch-kit-ops` section 9) or the platform admin from `.env.agent`. Installed as a plugin or extension instead of a clone, the tool sits two folders above this skill's folder: use `<skill folder>/../../tools/launch-kit-admin.mjs` in place of `tools/launch-kit-admin.mjs`. Keep the env file outside any project so no commit picks it up: `mkdir -p ~/.config/launch-kit; test -e ~/.config/launch-kit/.env.agent || cp <skill folder>/../../.env.agent.example ~/.config/launch-kit/.env.agent; chmod 600 ~/.config/launch-kit/.env.agent` (`$XDG_CONFIG_HOME/launch-kit/` if that variable is set). The tool finds it there when the working directory has no `.env.agent`; `.env.agent` below means that file, and never create one in the user's project.

Never print secrets. The human types passwords into `.env.agent`; you check presence only (`grep -c '^KEY=.' .env.agent` prints `1`).

## 1. Preflight

- `.env.agent` exists with mode 600 and holds `LAUNCH_KIT_URL` and `LAUNCH_KIT_TENANT` (the platform tenant slug). If not: in a clone without the file in `~/.config/launch-kit/` either, `test -e .env.agent || cp .env.agent.example .env.agent; chmod 600 .env.agent` (an empty copy would hide that file from the tool); as a plugin see the note above. Ask the human for the values.
- Either `grep -c '^LAUNCH_KIT_CLIENT_SECRET=.' .env.agent` prints `1` (a client with `platform:admin`; `LAUNCH_KIT_CLIENT_ID` set too), or `LAUNCH_KIT_ADMIN_EMAIL` is set and `grep -c '^LAUNCH_KIT_ADMIN_PASSWORD=.' .env.agent` prints `1`. Else the human types the platform admin password there.

## 2. List

```sh
node tools/launch-kit-admin.mjs listTenants
```

Note each tenant's `id` (UUID): `getTenant`, `updateTenant`, `deleteTenant` take `--param id=<uuid>`. The tenant admin endpoints (users, clients, branding) take `--param slug=<slug>`.

## 3. Create

Ask the human for the slug and the display name. The slug matches `^[a-z0-9][a-z0-9-]{0,62}$` (lowercase, digits, hyphens, at most 63 characters). It becomes part of the issuer URL, so it cannot change later. A taken slug answers 409 `conflict`.

Ask the human whether the tenant needs an admin who signs in at once, without working SMTP.

**No (default):**

```sh
node tools/launch-kit-admin.mjs createTenant --json '{"slug":"acme","name":"Acme"}'
```

**Yes:** create tenant and admin in one call with `importTenant`. Ask for the admin's email and name: an address the human controls, never an invented one like `admin@acme.com`. The human types the password (12 to 72 bytes) into the existing line `TENANT_ADMIN_PASSWORD=` in `.env.agent` and confirms. `importTenant` needs `--confirm`: show the body, run it on their yes:

```sh
node tools/launch-kit-admin.mjs importTenant --confirm \
  --json '{"slug":"acme","name":"Acme","users":[{"email":"<their address>","name":"<their name>","role":"admin"}]}' \
  --secret users.0.password=TENANT_ADMIN_PASSWORD
```

The admin is stored with a verified email. Afterwards the human blanks `TENANT_ADMIN_PASSWORD=` in `.env.agent`. Skip step 5.

Check: `listTenants` shows the slug. Take the UUID from the output: `createTenant` returns it as `id`, `importTenant` as `tenant_id`. Every later `--param id=<uuid>` uses it.

## 4. Registration and SMTP

`updateTenant` changes how people sign up and where mail comes from. **Ask the human first**: show the fields that change, run with `--confirm` only on their yes. Every field is optional; an omitted field keeps its value.

Registration (`true` shows "Konto erstellen" on the login page and opens `/register` and new Google accounts):

```sh
node tools/launch-kit-admin.mjs updateTenant --param id=<uuid> --confirm --json '{"registration_enabled":true}'
```

SMTP: ask for host, port, user, sender address and name. Port 25 answers 400; use 587 (STARTTLS) or 465 (TLS). Keys need the `smtp_` prefix: an unknown key answers 400 and writes nothing. The human types the relay password into `SMTP_PASSWORD=` in `.env.agent`; you inject it:

```sh
node tools/launch-kit-admin.mjs updateTenant --param id=<uuid> --confirm --secret smtp.smtp_password=SMTP_PASSWORD --json '{"smtp":{
  "smtp_host":"smtp.example.com","smtp_port":"587","smtp_user":"<user>",
  "smtp_from":"hello@acme.example","smtp_from_name":"Acme",
  "smtp_transactional_from":"no-reply@acme.example","smtp_transactional_from_name":"Acme",
  "smtp_rate_ms":1000}}'
```

Tenant SMTP overrides the server mailer, including `MAILER_MODE=capture`. In local test mode skip this step, or clear it again with `{"smtp":{"smtp_host":""}}`. `smtp_port` is a string. `smtp_transactional_from` sends verify, reset and activation mails and falls back to `smtp_from`. Inside `smtp`, `""` clears a field; an empty or omitted `smtp_password` keeps the stored one, so a later change of host or sender needs no password. `smtp_rate_ms` `0` keeps the rate. The sender domain must be verified at the relay.

Then the human blanks `SMTP_PASSWORD=` in `.env.agent`.

Check: `getTenant --param id=<uuid>` shows `registration_enabled` and the `smtp` block. The password is write-only and never returned.

## 5. First tenant admin

The API has no "create user" call for an existing tenant. A user signs up, then you promote them. This needs SMTP (step 4), because sign-up sends a verify link.

1. Turn registration on (step 4), on the human's yes.
2. The human opens `<LAUNCH_KIT_URL>/t/<slug>/auth/register`, enters name and their own email, opens the mail "Bestätige deine E-Mail-Adresse" and sets the password behind the link (valid 24 hours). No account exists before that.
3. Find the user: `node tools/launch-kit-admin.mjs listUsers --param slug=<slug>`.
4. **Ask the human first**, then: `node tools/launch-kit-admin.mjs updateUser --param slug=<slug> --param id=<user uuid> --confirm --json '{"role":"admin"}'`.
5. Should the app have open sign-up? If not, ask, then set `{"registration_enabled":false}` again.

Check: `getUser` shows `"role": "admin"`. The human signs in to the admin UI at `<LAUNCH_KIT_URL>/login` with tenant `<slug>` and sees only this tenant.

## 6. Branding

The hosted pages (login, sign-up, reset) show app name, logo, theme and legal links.

```sh
node tools/launch-kit-admin.mjs getBranding --param slug=<slug>
```

`updateBranding` replaces every field: start from the `getBranding` output, change what the human asks, send all of `app_name` (max 60, empty = tenant name), `theme`, `imprint_url`, `privacy_url`, `terms_url` (`https://` or empty; terms show on the sign-up page and in the footer) and `locale` (`de` or `en`, empty = `de`; the language of the hosted pages and auth mails):

```sh
node tools/launch-kit-admin.mjs updateBranding --param slug=<slug> --json '{"app_name":"Acme",
  "theme":{"primary":"#0f6b5c","bg":"#ffffff","text":"#111827","radius":"8px","font-sans":"Inter"},
  "imprint_url":"https://acme.example/imprint","privacy_url":"https://acme.example/privacy",
  "terms_url":"https://acme.example/terms","locale":"en"}'
```

Theme roles: `primary`, `primary-hover`, `bg`, `surface`, `text`, `muted`, `border`, `danger` (hex, `rgb()`, `hsl()`, `oklch()`), `radius` (`px`/`rem`), `font-sans`, `font-display` (`Inter`, `Nunito`, `Space Grotesk`, `IBM Plex Sans`, `Barlow`; `Barlow Condensed` for `font-display`). Invalid values answer 400 with `fields`; read `warnings` in the answer.

- The human has a Tailwind `@theme` block? `parseTheme --param slug=<slug> --json '{"text":"<block>"}'` maps it onto the roles (max 8 KB, stores nothing).
- Preview before saving: `previewBranding --param slug=<slug> --json '<same body>' --out preview.html`; the human opens the file.
- Logo: `setLogo` takes the raw image, not JSON; this tool cannot send it. The tenant admin uploads PNG, JPEG, WebP or SVG (max 200 KB) in the admin UI under Branding. `deleteLogo` needs `--confirm`: ask first.

## 7. Verify

```sh
U=$(grep '^LAUNCH_KIT_URL=' .env.agent | cut -d= -f2-)
curl -s "$U/t/<slug>/auth/.well-known/openid-configuration" | grep -o '"issuer":"[^"]*"'
curl -s -o /dev/null -w "%{http_code}\n" "$U/t/<slug>/auth/register"
```

The issuer ends in `/t/<slug>`. The sign-up page prints 200 with registration on, 403 with it off. The hosted login form has no URL of its own: it renders at `/t/<slug>/auth/authorize` once a client exists (`launch-kit-app`, step 6).

Deleting a tenant (`deleteTenant --param id=<uuid> --confirm`) removes all its users, contacts and mails for good. Ask the human first, and suggest `exportTenant --param id=<uuid> --out <file>` before.

Next: `launch-kit-app`, `launch-kit-leads`.
