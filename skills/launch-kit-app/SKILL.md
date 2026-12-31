---
name: launch-kit-app
description: Connect an application to a Launch Kit tenant through OIDC - create the OAuth client, store its secret in the app's env, wire issuer, JWKS and audience, rotate or delete clients. Use when asked to "connect an app", "add login to my app", "create an OAuth client", "set up OIDC", "rotate the client secret", or "create a service client".
---

# Apps (OAuth clients)

Each app signs users in through the tenant's hosted login and validates the tokens itself. The tenant must exist (`launch-kit-tenant`). Commands run from the Launch Kit repo root as a platform-tenant client (`LAUNCH_KIT_CLIENT_ID` and `LAUNCH_KIT_CLIENT_SECRET`, see `launch-kit-ops` section 9) or the platform admin from `.env.agent`. Installed as a plugin or extension instead of a clone, the tool sits two folders above this skill's folder: use `<skill folder>/../../tools/launch-kit-admin.mjs` in place of `tools/launch-kit-admin.mjs`. Keep the env file outside any project so no commit picks it up: `mkdir -p ~/.config/launch-kit; test -e ~/.config/launch-kit/.env.agent || cp <skill folder>/../../.env.agent.example ~/.config/launch-kit/.env.agent; chmod 600 ~/.config/launch-kit/.env.agent` (`$XDG_CONFIG_HOME/launch-kit/` if that variable is set). The tool finds it there when the working directory has no `.env.agent`; `.env.agent` below means that file, and never create one in the user's project.

Never print secrets. A client secret goes straight into a file through `--secret-out`; the tool shows it redacted.

## 1. Choose the client type

Ask the human what runs the login:

- **Public client** (`"public": true`): browser SPA, mobile or desktop app. No secret; PKCE (S256) is mandatory.
- **Confidential client**: a server backend that can keep a secret. Sends `client_secret` on `/token`, also with PKCE.
- **Service client**: automation without a user (`client_credentials`). See step 7.

## 2. Collect the URIs

Ask for the exact callback URLs (`redirect_uris`, at least one) and the pages `/logout` may return to (`post_logout_redirect_uris`, optional). Matching is exact. Every URI must:

- be `https://` with a host, `http://` only to `localhost`, `127.0.0.1` or `[::1]`, an app scheme with a host (`myapp://callback`) or a reverse-domain scheme (`com.example.app:/oauth2redirect`);
- carry no fragment and none of `javascript:`, `data:`, `file:`, `blob:`, `ws:`, `wss:`, `ftp:`, `chrome-extension:` and similar schemes. A bad URI answers 400 `invalid redirect_uri: <uri>`.

## 3. Create

Public client (no secret, no `--secret-out`):

```sh
node tools/launch-kit-admin.mjs createClient --param slug=<slug> --json '{"name":"Acme Web","public":true,
  "redirect_uris":["https://app.acme.example/callback"],"post_logout_redirect_uris":["https://app.acme.example/"]}'
```

Confidential client. `--secret-out` overwrites its file, so name a **new** file, never the app's `.env`:

```sh
node tools/launch-kit-admin.mjs createClient --param slug=<slug> --secret-out /path/to/app/.launch-kit-client.env \
  --json '{"name":"Acme Backend","redirect_uris":["https://app.acme.example/auth/callback"]}'
```

The file holds `CLIENT_ID=` and `CLIENT_SECRET=` (mode 600). Move them into the app's env without printing them. First check that the keys do not exist yet (`grep -c '^OIDC_CLIENT_' /path/to/app/.env` prints `0`; otherwise edit those lines instead of appending), then:

```sh
sed 's/^CLIENT_/OIDC_CLIENT_/' /path/to/app/.launch-kit-client.env >> /path/to/app/.env && rm /path/to/app/.launch-kit-client.env
```

Use the key names the app expects. The app's `.env` must be git-ignored.

Check: `listClients --param slug=<slug>` shows the client with its `client_id`, URIs and `public`.

## 4. Wire the app

Set in the app's env (`<U>` = `LAUNCH_KIT_URL`):

- Issuer: `<U>/t/<slug>`. It must equal the `iss` claim. Read it from discovery, not by hand.
- Discovery: `<U>/t/<slug>/auth/.well-known/openid-configuration` (authorize, token, userinfo, end_session endpoints).
- JWKS: `<U>/t/<slug>/auth/jwks`. Inside the same Docker network the app may fetch it at `http://launch-kit:8080/t/<slug>/auth/jwks`; the issuer stays the public URL.
- Audience: the `client_id`. Tokens from the authorization code flow carry `aud` = client id.

Validate access tokens: RS256 signature from JWKS, `iss`, `aud`, `exp` (one hour), and reject `token_use: "id"` (an ID token is no API credential). Code: `docs/integration.md` (Token Validation, FastAPI and Vue examples), `example/demo-backend/main.py`, `example/demo-frontend/` (posts passwords to `/auth/login`; no model for the hosted login). Scopes: `openid profile email`. Refresh sends `client_id` (plus `client_secret` if confidential); each refresh rotates the refresh token.

**Two-factor link.** If the instance runs with `TWO_FACTOR_ENABLED=1` (`curl -s -o /dev/null -w "%{http_code}\n" <U>/t/<slug>/auth/two-factor` prints 401; 404 means off or a wrong slug), add a link to `<U>/t/<slug>/auth/two-factor` in the app's account settings. Users turn their second factor on and off there; the app needs no other change. Only if every app of the tenant uses the hosted login: `/auth/login` answers `401 mfa_required` for such users. The admin UI asks tenant admins for the code itself. Details: `docs/integration.md`, section "Two-Factor Sign-In".

**API keys for the app's users.** If the app has its own API and its users want keys for scripts or agents, Launch Kit hosts that. It needs a confidential client; for a public one, create a second client for the API.

1. Agree the scope names with the human (`a-z`, `0-9`, `:`, `_`, `-`; up to 20), then set them (`createClient` takes the field too):

   ```sh
   node tools/launch-kit-admin.mjs updateClient --param slug=<slug> --param id=<client_id> --confirm \
     --json '{"api_key_scopes":["orders:read","orders:write"]}'
   ```

2. Link `<U>/t/<slug>/auth/api-keys?client_id=<client_id>` in the app's account settings. Users create and revoke keys there; an agent cannot.
3. In the app's API, send each `lkp_...` key to `POST <U>/t/<slug>/auth/introspect` with the client's id and secret. Accept it only on `"active": true` with the scope the route needs; `sub` is the user id. Cache at most 60 seconds; if the call fails, answer 503. Limit failed keys per caller IP: made-up keys spend the app's budget.

The list replaces the stored one: a removed scope stops working at once in every key. Code and rules: `docs/integration.md`, section "API Keys for Your Users".

## 5. Change a client

`updateClient` can lock users out (URIs) or change the client type. **Ask the human first**: show the fields that change, run with `--confirm` only on their yes. Omitted fields stay; `"redirect_uris": []` is rejected, `"post_logout_redirect_uris": []` clears the list.

```sh
node tools/launch-kit-admin.mjs updateClient --param slug=<slug> --param id=<client_id> --confirm \
  --json '{"redirect_uris":["https://app.acme.example/callback","http://localhost:5173/callback"]}'
```

- `"public": true` on a confidential client deletes its secret at once: the app must switch to PKCE first.
- `"public": false` on a public client mints a secret, shown once: add `--secret-out <new file>`, or it is lost.
- 409 `conflict`: a concurrent change; reload with `getClient` and retry.

## 6. Check

```sh
U=$(grep '^LAUNCH_KIT_URL=' .env.agent | cut -d= -f2-)
curl -s -o /dev/null -w "%{http_code}\n" "$U/t/<slug>/auth/.well-known/openid-configuration"
curl -s -o /dev/null -w "%{http_code}\n" -G "$U/t/<slug>/auth/authorize" --data-urlencode client_id=<client_id> \
  --data-urlencode redirect_uri=<registered uri> -d response_type=code -d scope=openid \
  -d code_challenge=check0123456789abcdefghijklmnopqrstuvwxyzABCD -d code_challenge_method=S256
```

Both print 200: the second is the hosted login form. 400 means an unknown client, an unregistered `redirect_uri` or a missing `code_challenge` on a public client. Then the human signs in through the app once.

## 7. Service clients

A confidential client with `"can_use_admin_api": true` gets service tokens (`grant_type=client_credentials`) that reach only its own tenant's marketing admin API, branding and `/events`. They get 403 on the user and client admin APIs and `/password`. A public client gets 400 `unauthorized_client`. `can_create_tenants` exists only in the platform tenant: such a token may create and import tenants, never list, read, export or delete them. An app that only verifies users needs neither flag.

`redirect_uris` is required here too: give one https URI on the app's own domain. Create it like step 3 with `"can_use_admin_api":true` and `--secret-out`. Check the token before merging the file, without printing:

```sh
( set -a; . /path/to/app/.launch-kit-client.env; curl -s -o /dev/null -w "%{http_code}\n" \
  -u "$CLIENT_ID:$CLIENT_SECRET" -d grant_type=client_credentials "$U/t/<slug>/auth/token" )
```

It prints 200.

## 8. Rotate or delete

**Ask the human first.** `rotateClientSecret` kills the old secret at once, no grace period: the running app fails on `/token` until it has the new one. Plan the restart with the human.

```sh
node tools/launch-kit-admin.mjs rotateClientSecret --param slug=<slug> --param id=<client_id> --confirm \
  --secret-out /path/to/app/.launch-kit-client.env
```

Swap the line in the app's env without printing it, then restart the app:

```sh
F=/path/to/app/.env; N=/path/to/app/.launch-kit-client.env
( umask 077; { grep -v '^OIDC_CLIENT_SECRET=' "$F"; sed -n 's/^CLIENT_SECRET=/OIDC_CLIENT_SECRET=/p' "$N"; } > "$F.new" ) \
  && mv "$F.new" "$F" && rm "$N"
```

Check: `grep -c '^OIDC_CLIENT_SECRET=.' "$F"` prints `1`. Public clients answer 400.

`deleteClient --param slug=<slug> --param id=<client_id> --confirm` stops its secret and logins at once. Ask first.

Next: `launch-kit-leads`.
