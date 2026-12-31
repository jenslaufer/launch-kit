# Deployment Guide

Settings, keys, SMTP, proxies and day-to-day operation. To install Launch Kit on a
server with automatic HTTPS, start with [deploy/README.md](../deploy/README.md).

## Docker Compose

The root `docker-compose.yml` runs two services:

- **launch-kit** — Go backend (IAM + marketing API)
- **frontend** — Nginx serving the Vue admin UI, proxying `/t/` and `/platform/` to the backend

```bash
cp .env.example .env   # edit credentials and URLs
docker compose up -d
```

The frontend is exposed on `EXTERNAL_PORT` (default 3000). The backend is internal — the frontend's Nginx proxies requests to it.

### Environment Variables

See [.env.example](../.env.example) for all supported variables with descriptions.

| Variable | Default | Description |
|---|---|---|
| `PORT` | `8080` | Backend HTTP port (internal) |
| `ISSUER_URL` | `http://localhost:8080` | Public URL used as JWT issuer |
| `TRUSTED_PROXIES` | — | Proxy hop IPs/CIDRs to trust for `X-Forwarded-For`. **REQUIRED behind any reverse proxy** — see [below](#trusted_proxies) |
| `CORS_ORIGINS` | — | Comma-separated allowed origins |
| `DATABASE_PATH` | `launch-kit.db` | SQLite file path |
| `ADMIN_EMAIL` | — | Seed admin email |
| `ADMIN_PASSWORD` | — | Seed admin password. Under 12 characters the start logs a warning |
| `DEFAULT_TENANT` | — | Default tenant slug |
| `DEFAULT_TENANT_REGISTRATION` | — | Enable public registration on default tenant |
| `TENANT_CONFIG` | — | Path to JSON for auto-import on startup |
| `SMTP_HOST` | — | SMTP server (empty = log-only) |
| `SMTP_PORT` | `587` | SMTP port |
| `SMTP_USER` | — | SMTP username |
| `SMTP_PASSWORD` | — | SMTP password |
| `SMTP_FROM` | — | Sender email |
| `SMTP_FROM_NAME` | `launch-kit` | Sender display name |
| `SMTP_RATE_MS` | `100` | Delay between emails (ms) |
| `SMTP_ENCRYPTION_KEY` | — | **REQUIRED** (unless `DEV_MODE=1`). Hex-encoded 32-byte key (`openssl rand -hex 32`) that encrypts stored tenant SMTP passwords and seals secrets in migration exports — see [below](#smtp_encryption_key) |
| `SMTP_ENCRYPTION_KEY_PREVIOUS` | — | Only during a key rotation: the old `SMTP_ENCRYPTION_KEY` — see [below](#rotating-smtp_encryption_key) |
| `KEY_ENCRYPTION_KEY` | — | **REQUIRED** (unless `DEV_MODE=1`), at least 32 characters (`openssl rand -hex 32`). Encrypts the RSA signing keys at rest — see [below](#key_encryption_key) |
| `SIGNING_KEY` | — | **REQUIRED** (unless `DEV_MODE=1`). Hex-encoded 32-byte key (`openssl rand -hex 32`) that signs click links, sign-in forms and the Google login state. Never change it on a running instance: click links in mails already sent stop working |
| `TWO_FACTOR_ENABLED` | — | `1` or `true` lets users add an authenticator app (TOTP) to their sign-in; unset = off — see [below](#two-factor-sign-in) |
| `PASSWORD_BREACH_CHECK` | — | `1` or `true` refuses new passwords from known data breaches (Have I Been Pwned); unset = off — see [below](#password-rules) |
| `SSO_SESSION_TTL` | `12h` | How long one sign-in covers every app of a tenant, and how long their refresh tokens live (Go duration, absolute) — see [SSO session](api.md#sso-session) |
| `GOOGLE_OAUTH_CLIENT_ID` | — | Enables Login with Google; unset = off. Apps that demand re-authentication need "Session age claims" enabled for the Google client |
| `GOOGLE_OAUTH_CLIENT_SECRET` | — | Google OAuth client secret |
| `RATE_LIMIT_LOGIN` | `10` | Requests per minute; the paths of each limit are in [Rate limits](api.md#rate-limits) |
| `RATE_LIMIT_REGISTER` | `5` | Requests per minute |
| `RATE_LIMIT_FORGOT_PASSWORD` | `3` | Requests per minute |
| `RATE_LIMIT_TOKEN` | `20` | Requests per minute |
| `RATE_LIMIT_INTROSPECT` | `6000` | Requests per minute and app |
| `RATE_LIMIT_LEAD_CAPTURE` | `5` | Requests per minute |
| `RATE_LIMIT_LEAD_CONFIRM` | `10` | Requests per minute |
| `LEAD_CAPTURE_TENANT_HOURLY` | `100` | Lead-capture requests per tenant and hour — see [Rate limits](api.md#rate-limits) |
| `S3_BUCKET` | — | Bucket for campaign email attachments (empty = disabled) |
| `S3_REGION` | `eu-central-1` | Bucket region |
| `S3_ENDPOINT` | — | Custom endpoint for MinIO/R2/S3-compatible storage (empty = AWS) |
| `AWS_ACCESS_KEY_ID` | — | AWS credentials (default chain) |
| `AWS_SECRET_ACCESS_KEY` | — | AWS credentials (default chain) |
| `EXTERNAL_PORT` | `3000` | Host port for the frontend |
| `SES_SNS_TOPIC_ARN` | — | Comma list of SNS topic ARNs whose SES feedback `/platform/ses-feedback` accepts; unset turns the endpoint off (404) — see [below](#ses-bounces-and-complaints) |
| `DEV_MODE` | — | Local development only. Any value, even `0`, turns it on: weak admin passwords and `CORS_ORIGINS=*` pass, and with missing keys the signing keys and SMTP passwords are stored in plaintext. Leave it unset in production |
| `MAILER_MODE` | — | Tests only: `capture` keeps mails in memory instead of sending them |
| `DISABLE_SECURE_COOKIE` | — | Local development only: `true` drops the `Secure` flag of the sign-in cookies. The compose files do not pass it on |

### SMTP_ENCRYPTION_KEY

The backend refuses to start without `SMTP_ENCRYPTION_KEY` unless `DEV_MODE=1`
is set. Generate it once with `openssl rand -hex 32` and keep a copy in a
secret store separate from the database backups, so a leaked backup does not
carry its own key: **losing the key makes every stored SMTP password
unreadable** — the tenants must then re-enter their SMTP passwords. To change
the key, see [Rotating SMTP_ENCRYPTION_KEY](#rotating-smtp_encryption_key).

On each start the backend checks the key against the stored SMTP passwords and
encrypts those that predate the key (legacy plaintext or old unprefixed
ciphertext). The run is idempotent and logs only counts, never values:

- If stored `v1:` passwords exist and the key decrypts none of them, the
  backend refuses to start: the key is wrong or the stored data is corrupt.
- If it decrypts some but not all, the backend starts and warns with the count
  of unreadable passwords. Those tenants must re-enter their SMTP password.
- An old unprefixed value that looks like ciphertext but does not decrypt is
  left unchanged and counted in a warning, so the right key can still migrate
  it later. The check is a length rule on base64: legacy plaintext of that
  shape (an AWS SES SMTP password, for example) is also left unchanged and
  stays unencrypted until the tenant re-enters it.

If the backend refuses to start with this error, **every** stored `v1:`
password failed to decrypt. With several stored passwords the key is almost
certainly wrong; with a count of 1, a corrupt value is just as likely, so step
2 may keep the current key. Count them (replace `<volume>` with the data
volume, e.g. `deploy_launch-kit-data`):

```bash
docker run --rm -u 0 -v <volume>:/data keinos/sqlite3 \
  sqlite3 /data/launch-kit.db "SELECT count(*) FROM tenants WHERE smtp_password GLOB 'v1:*';"
```

The commands below assume the production stack in `deploy/`; always pass
`-f docker-compose.prod.yml`, or Compose picks up the repository's root
`docker-compose.yml` and acts on another project without an error.

1. Find the right key: check the secret store, the previous deployment's
   `.env` and any other key candidate. Set it in `.env` and start with
   `docker compose -f docker-compose.prod.yml up -d launch-kit`. A refused
   start leaves the stored SMTP passwords unchanged.
2. Only after every candidate fails, treat the values as lost. Stop the
   backend first: it restarts on failure, and a restart with a discarded key
   after the clear below would start and encrypt under that key.

   The block stops at the first failure, so a failed backup leaves every
   `v1:` value in place:

   ```bash
   cd deploy &&
   docker compose -f docker-compose.prod.yml stop launch-kit &&
   docker compose -f docker-compose.prod.yml ps -a launch-kit --format '{{.State}}' | grep -qx exited &&
   VOLUME=<volume> RETENTION_DAYS=36500 ./backup.sh /root/keep &&   # kept out of backup rotation
   docker run --rm -u 0 -v <volume>:/data keinos/sqlite3 \
     sqlite3 /data/launch-kit.db "UPDATE tenants SET smtp_password = '' WHERE smtp_password GLOB 'v1:*';"
   ```

   Set the key you keep from now on in `.env`, then start with
   `docker compose -f docker-compose.prod.yml up -d launch-kit`. Every
   affected tenant re-enters its SMTP password. This start also encrypts any
   remaining legacy plaintext under that key.

If the old key turns up after the clearing start, keep the new key: restoring
the backup from step 2 would roll back every write since then, including the
passwords tenants re-entered. Restore it only if nothing has been written
since. Stop the backend as in step 2, back up the current state, and write
the step-2 backup into the existing file (`cat >` keeps it owned by the
backend user; a copied root-owned file is read-only for it). A failed backup
stops the overwrite:

```bash
cd deploy &&
docker compose -f docker-compose.prod.yml stop launch-kit &&
VOLUME=<volume> RETENTION_DAYS=36500 ./backup.sh /root/keep &&
docker run --rm -u 0 -v <volume>:/data -v /root/keep:/keep alpine sh -c \
  'cat /keep/<backup-file> > /data/launch-kit.db && rm -f /data/launch-kit.db-wal /data/launch-kit.db-shm'
```

Then set the old key in `.env` and start with
`docker compose -f docker-compose.prod.yml up -d launch-kit`.


### Rotating SMTP_ENCRYPTION_KEY

Each of `SIGNING_KEY`, `SMTP_ENCRYPTION_KEY` and `KEY_ENCRYPTION_KEY` should
hold its own value; the backend logs a startup warning when two share one.
Installations migrated from before `SIGNING_KEY` existed often reuse the SMTP
key as `SIGNING_KEY` to keep old click links valid. Fix that by rotating
`SMTP_ENCRYPTION_KEY`, not `SIGNING_KEY`: a new `SIGNING_KEY` breaks the click
links in every mail already sent.

1. Back up the database outside the backup rotation
   (`RETENTION_DAYS=36500 ./backup.sh /root/keep`).
2. Generate the new key with `openssl rand -hex 32` and store it in your
   secret store **before** the restart: the restart re-encrypts every stored
   password under it, and `.env` alone is no backup.
3. Set `SMTP_ENCRYPTION_KEY_PREVIOUS` to the current value and
   `SMTP_ENCRYPTION_KEY` to the new one.
4. Restart. The backend re-encrypts every stored SMTP password the old key
   opens and logs `SMTP key rotation: N re-encrypted, M already current,
   K unreadable`. The run is idempotent. If neither key opens any stored
   password, the backend refuses to start and changes nothing:
   `SMTP_ENCRYPTION_KEY_PREVIOUS` is not the old key — fix it, do **not** run
   the recovery steps above.
5. Once `unreadable` matches the count of unreadable passwords from before the
   rotation (normally 0), remove `SMTP_ENCRYPTION_KEY_PREVIOUS` and restart.
   Keep the old key in the secret store, apart from the backups, as long as
   you keep backups or sealed exports from before the rotation: they need it. While
   `SMTP_ENCRYPTION_KEY_PREVIOUS` is set, imports also accept exports sealed
   with the old key.

### KEY_ENCRYPTION_KEY

The RSA signing keys sign every token. Stored in plaintext, a copy of the
database or a backup would let anyone forge tokens for every tenant, platform
admin included. The backend refuses to start without `KEY_ENCRYPTION_KEY`
unless `DEV_MODE=1`. Generate it once with `openssl rand -hex 32` and keep it in
a secret store apart from the database backups: **losing it makes every signing
key unreadable**, and every tenant would need a new key (all issued tokens
become invalid).

On each start the backend encrypts plaintext signing keys (Argon2id + AES-256-GCM)
in one transaction. The key material does not change, so issued tokens keep
validating. The first stored encrypted key is checked against the configured
value: if it does not open, the backend refuses to start and changes nothing
(restore the right key). A damaged key of another tenant fails only when that
tenant's key loads.

Upgrading an existing installation:

1. Back up the database (`deploy/backup.sh`).
2. Add `KEY_ENCRYPTION_KEY` to `.env` before pulling the new image; without it
   the backend refuses to start.
3. Deploy. The first start encrypts the keys and vacuums the database so the
   old plaintext leaves the file. VACUUM needs free disk of about the database
   size; if it fails, the backend stops and the next start retries it.

Backups taken before the upgrade still hold the signing keys in plaintext, and
the keys stay in use. Delete those backups (or rotate every tenant's key) for
the protection to cover them. Rollback to a version before this change needs
the pre-upgrade backup: older images cannot read encrypted keys and do not
start.

### Scoped tokens for the admin tool and relays

`tools/launch-kit-admin.mjs` and a bounce relay need not hold the platform
admin password. Give them a confidential client of the platform tenant with
only the capabilities they need:

| Capability | Allows |
|---|---|
| `platform:admin` | every platform admin operation on every tenant (the admin tool) |
| `suppression:write` | `createSuppression` only (a relay for another mail provider) |

The client's `client_credentials` tokens carry the capabilities in `caps`. The
server checks the stored capabilities on every request, so an empty list
revokes them at once, also for tokens already issued. Only a human platform
admin sets them; each change is audited as `client_capability_change`. Treat a
`platform:admin` secret like the admin password: the client can do anything a
platform admin can, including making a user an admin who grants capabilities.

With the admin password still in `.env.agent`, once:

```sh
mkdir -p ~/.config/launch-kit
node tools/launch-kit-admin.mjs createClient --param slug=default \
  --json '{"name":"admin-tool","redirect_uris":["http://localhost/unused"]}' \
  --secret-out ~/.config/launch-kit/admin-tool.client
node tools/launch-kit-admin.mjs setClientCapabilities --confirm --param slug=default \
  --param id=<client_id> --json '{"capabilities":["platform:admin"]}'
```

`--secret-out` writes `CLIENT_ID=` and `CLIENT_SECRET=` (mode 600). Put them
into `.env.agent` as `LAUNCH_KIT_CLIENT_ID` and `LAUNCH_KIT_CLIENT_SECRET`
without printing them, check `listTenants`, then delete the file and blank
`LAUNCH_KIT_ADMIN_PASSWORD`. The tool takes the client when id and secret are
both set, else the password. A relay gets its own client with
`suppression:write`.

**Change capabilities later.** The tool's own client gets 403 on
`setClientCapabilities`; a human admin must do it. Run
`cp -p .env.agent .env.agent.human` (git ignores that name), blank the two
`LAUNCH_KIT_CLIENT_*` lines in the copy, fill in `LAUNCH_KIT_ADMIN_EMAIL` and
`LAUNCH_KIT_ADMIN_PASSWORD`, and pass `--agent-env .env.agent.human`.
Afterwards delete it and the login token next to it,
`.env.agent.human.token`. The login fails with `mfa_required` while that admin has TOTP.
**Do not delete the working client then**: a new one has no capabilities, and
no client can grant them. Either grant with another human platform admin
without TOTP, or remove the factor on the server (`two-factor-reset`, see
[below](#two-factor-sign-in)), grant, and enroll again.

**A `suppression:write` secret leaked.** Delete the client (`deleteClient`).
It could only add addresses to the suppression list. List what it added, then
remove the wrong ones with `deleteSuppression`:

```bash
docker run --rm -u 0 -v <volume>:/data keinos/sqlite3 sqlite3 /data/launch-kit.db \
  "SELECT timestamp, target FROM audit_logs WHERE action = 'suppression_create' AND actor_id = '<client_id>';"
```

#### A platform:admin secret leaked

Treat the instance as taken over and go back to a backup from before the
leak. Do not try to clean up by hand: the client could change every tenant,
user, client, flow and SMTP setting, catch password reset mails, and act
through accounts it took over. The audit log does not show everything (reads,
flows, mails and campaigns are missing), so a clean log proves nothing. It also
cuts long values: actor and target to 320 bytes, details to 2 KB.

Replace `<volume>` with the data volume, e.g. `deploy_launch-kit-data`.

1. Take the instance offline and note the time. This stops the attacker, mails
   and flows at once. Keep a copy of the current database, outside the backup
   rotation, as evidence and for step 3:

   ```bash
   cd deploy &&
   docker compose -f docker-compose.prod.yml stop launch-kit &&
   VOLUME=<volume> RETENTION_DAYS=36500 ./backup.sh /root/keep
   ```

2. At each mail provider, replace the SMTP password of **every** tenant. The
   client could point a tenant's SMTP at its own server, which then received
   the stored password. A restore does not help against that.
3. Copy a backup from before the leak to `/root/keep`. If you do not know when
   the secret leaked, take one from before the client was created. Write it
   back, delete the leaked client from it, end all sign-ins and open
   invitations (the client could read the links), and carry over the
   unsubscribes and suppressions since then, so nobody gets mail they refused:

   ```bash
   docker run --rm -u 0 -v <volume>:/data -v /root/keep:/keep alpine sh -c \
     'cat /keep/<old-backup> > /data/launch-kit.db && rm -f /data/launch-kit.db-wal /data/launch-kit.db-shm' &&
   docker run --rm -u 0 -v <volume>:/data -v /root/keep:/keep keinos/sqlite3 \
     sqlite3 -bail /data/launch-kit.db "
       ATTACH '/keep/<copy-from-step-1>' AS now;
       BEGIN;
       DELETE FROM main.clients WHERE id = '<client_id>';
       DELETE FROM main.sessions;
       DELETE FROM main.refresh_tokens;
       UPDATE main.contacts SET invite_token = lower(hex(randomblob(16))) WHERE invite_token IS NOT NULL;
       UPDATE main.contacts SET unsubscribed = 1 WHERE id IN (SELECT id FROM now.contacts WHERE unsubscribed = 1);
       INSERT OR IGNORE INTO main.email_suppressions (email, id, reason, detail, source, message_id, created_at)
         SELECT email, id, reason, detail, source, message_id, created_at FROM now.email_suppressions;
       COMMIT;"
   ```

   The command changes all or nothing. An error that names `now.` means a
   wrong name for the copy: correct it, leave no statement out. Another
   `no such table` or `no column named`:
   the backup is older than that feature. Leave that statement out; if it was
   the suppression list, add its addresses with `createSuppression` right
   after the start.

   Everything else since the backup is lost: sign-ups, contacts, settings.
   Flow and campaign mails sent since then can go out a second time.
   Invitation links already sent no longer work: send these contacts a new
   invitation after the start.

   What was deleted or revoked since the backup is back. List it:

   ```bash
   docker run --rm -u 0 -v <volume>:/data -v /root/keep:/keep keinos/sqlite3 \
     sqlite3 /data/launch-kit.db "
       ATTACH '/keep/<copy-from-step-1>' AS now;
       SELECT 'contact deleted', id, email FROM main.contacts WHERE id NOT IN (SELECT id FROM now.contacts)
       UNION ALL SELECT 'user deleted', id, email FROM main.users WHERE id NOT IN (SELECT id FROM now.users)
       UNION ALL SELECT 'client deleted', id, name FROM main.clients WHERE id NOT IN (SELECT id FROM now.clients)
       UNION ALL SELECT 'role was changed to ' || n.role, o.id, o.email FROM main.users o JOIN now.users n ON n.id = o.id WHERE n.role <> o.role
       UNION ALL SELECT 'password changed', o.id, o.email FROM main.users o JOIN now.users n ON n.id = o.id WHERE n.password_hash <> o.password_hash
       UNION ALL SELECT 'secret changed', o.id, o.name FROM main.clients o JOIN now.clients n ON n.id = o.id WHERE n.secret_hash <> o.secret_hash
       UNION ALL SELECT 'tenant deleted', id, slug FROM main.tenants WHERE id NOT IN (SELECT id FROM now.tenants)
       UNION ALL SELECT 'can_create_tenants was revoked', o.id, o.name FROM main.clients o JOIN now.clients n ON n.id = o.id WHERE o.can_create_tenants > n.can_create_tenants
       UNION ALL SELECT 'can_use_admin_api was revoked', o.id, o.name FROM main.clients o JOIN now.clients n ON n.id = o.id WHERE o.can_use_admin_api > n.can_use_admin_api
       UNION ALL SELECT c.capability || ' was revoked', o.id, o.name FROM main.client_capabilities c JOIN main.clients o ON o.id = c.client_id JOIN now.clients n ON n.id = o.id
         WHERE NOT EXISTS (SELECT 1 FROM now.client_capabilities k WHERE k.client_id = c.client_id AND k.capability = c.capability)
       UNION ALL SELECT 'API key was revoked or expired', k.id, k.name FROM main.api_keys k WHERE k.id NOT IN (SELECT id FROM now.api_keys)
       ;"
   ```

   `no such table: main.client_capabilities`: the backup is older than these
   rights. Leave out the `UNION ALL SELECT` that reads it, with its `WHERE`,
   and the `DELETE FROM client_capabilities` below.

   `no such table: main.api_keys`: the backup is older than personal API keys,
   so it brings none back. Leave out the last `UNION ALL SELECT` and the
   `DELETE FROM api_keys` below.

   `no such column: o.can_use_admin_api`: the backup is older than that right,
   and the next start would give it to every confidential client. Add the
   column yourself with the grants of the copy, then list again:

   ```bash
   docker run --rm -u 0 -v <volume>:/data -v /root/keep:/keep keinos/sqlite3 \
     sqlite3 -bail /data/launch-kit.db "
       ATTACH '/keep/<copy-from-step-1>' AS now;
       BEGIN;
       ALTER TABLE main.clients ADD COLUMN can_use_admin_api INTEGER NOT NULL DEFAULT 0;
       UPDATE main.clients SET can_use_admin_api = 1 WHERE public = 0
         AND id IN (SELECT id FROM now.clients WHERE can_use_admin_api = 1);
       COMMIT;
       SELECT id, name, can_use_admin_api FROM main.clients WHERE public = 0;"
   ```

   The grants come from the time after the leak, so check each line it prints:
   the attacker may have set or removed one. Correct them with the
   `can_use_admin_api` line below (`1` grants, `0` revokes).

   Some of it may be the attacker's work, so decide per line. Repeat what you
   or the people concerned did, before the start. Set the ids and keep only the
   lines you need:

   ```bash
   docker run --rm -u 0 -v <volume>:/data keinos/sqlite3 sqlite3 -bail /data/launch-kit.db "
     PRAGMA foreign_keys = ON;
     BEGIN;
     DELETE FROM campaign_recipients WHERE contact_id = '<contact-id>';
     DELETE FROM contacts WHERE id = '<contact-id>';
     DELETE FROM federated_identities WHERE user_id = '<user-id>';
     DELETE FROM auth_codes WHERE user_id = '<user-id>';
     DELETE FROM users WHERE id = '<user-id>';
     DELETE FROM clients WHERE id = '<deleted-client-id>';
     UPDATE users SET role = 'user' WHERE id = '<demoted-user-id>';
     UPDATE clients SET can_create_tenants = 0 WHERE id = '<client-id>';
     UPDATE clients SET can_use_admin_api = 0 WHERE id = '<client-id>';
     DELETE FROM client_capabilities WHERE client_id = '<client-id>' AND capability = '<capability>';
     DELETE FROM api_keys WHERE id = '<api-key-id>';
     UPDATE flows SET status = 'paused' WHERE tenant_id = '<deleted-tenant-id>';
     COMMIT;"
   ```

   `tenant deleted`: the paused flows send nothing; delete the tenant with
   `deleteTenant` right after the start.
   `password changed`: the old password works again; ask these users to reset
   it after the start. `secret changed`: the old secret works again; rotate it
   right after the start, or delete the client now if the old one had leaked.
   Check the suppression list too: the attacker may have added addresses.
4. Start again one hour after step 1 at the earliest: access tokens live for
   one hour, and the attacker may hold some.
   `docker compose -f docker-compose.prod.yml up -d launch-kit`
5. Set new passwords for all platform admins, enter the new SMTP passwords
   (`updateTenant`), and create a new client for the tool.
6. Assume that all users and contacts of all tenants were read. Check your
   duty to report this and to inform the people concerned; in the EU the
   deadline for the authority is 72 hours.

No backup from before the leak? Then nothing proves the instance clean. Set up
a new one and move over only data you have checked.

### Password rules

A new password has 8 to 72 bytes, for users with role `admin` at least 12.
The rules apply wherever a password is set: sign-up, invite, reset, change,
and plaintext passwords in a tenant import. Stored passwords keep working
until they are changed. `ADMIN_PASSWORD` under 12 characters logs a warning at
the start; the start goes on. A new tenant in `TENANT_CONFIG` whose passwords
break the length rules refuses the start; tenants that exist already are skipped.

`PASSWORD_BREACH_CHECK=1` (or `true`) also refuses passwords from known data
breaches. Unset, `0` and `false` mean off; any other value refuses the start.

- The server asks `https://api.pwnedpasswords.com/range/` (Have I Been
  Pwned). Only the first 5 hex characters of the password's SHA-1 go out, never
  the password, the full hash or the user; the match happens on the server. A
  firewall must allow outbound HTTPS to that host.
- If the service does not answer within 3 seconds, the password is accepted
  and the log shows `breach check skipped`. An outage blocks no sign-up.
- One import request, single or batch, waits about 10 seconds in total for the
  check and stops at the first outage; it accepts the remaining passwords
  unchecked and logs `breach check skipped for the remaining users`.
- `ADMIN_PASSWORD` and the startup import from `TENANT_CONFIG` are not
  checked, so a start needs no network.

### Two-factor sign-in

`TWO_FACTOR_ENABLED=1` (or `true`) lets every user of every tenant add an
authenticator app (TOTP, RFC 6238). Unset, nothing changes: no code step, the
page `/t/<slug>/auth/two-factor` answers 404, and enrolled users sign in with
the password only. Their stored secrets stay, so turning the switch on again
restores their second factor. `0` and `false` also mean off; any other value
refuses the start. The switch needs `KEY_ENCRYPTION_KEY` (also with
`DEV_MODE=1`): it seals each secret with AES-256-GCM.

How it works for users:

- A signed-in user opens `/t/<slug>/auth/two-factor` (linked from the sign-out
  page), scans the QR code or types the secret, and confirms with one code.
  The page then shows 10 single-use recovery codes, once.
- The hosted login asks for a code after the password. A recovery code works
  in place of a code. 5 wrong codes discard the sign-in; more than 10 wrong
  codes per account in 60 minutes block code entry for 15 minutes. Each failure
  is audited as `login_failed` with detail `2fa=...`.
- Turning TOTP off needs a current code or a recovery code.
- Password reset does not skip the code. Login with Google does: Google signs
  the user in. So a Google identity never links by email to a user with TOTP
  on: that sign-in answers 409, and the user signs in with password and code.
  A Google identity linked before TOTP was turned on keeps working.
- ID tokens carry `amr`: `["pwd","otp"]`, `["pwd"]` or `["fed"]`.
- `mode=migration` exports carry the secret sealed; `mode=seed` drops it.
- The admin UI asks for the code after the password, under the same limits.

**Staged rollout.** The JSON endpoint `POST /t/<slug>/auth/login` answers
`401 mfa_required` for a user with TOTP unless the request carries the code in
`otp`. `tools/launch-kit-admin.mjs` sends no code, so **an admin with TOTP
cannot use the tool with a password**. Move the tool to a client first
([scoped tokens](#scoped-tokens-for-the-admin-tool-and-relays)). Roll out in
this order:

1. Back up the database (`deploy/backup.sh`).
2. Set `TWO_FACTOR_ENABLED=1` and restart `launch-kit`. The log shows
   `Two-factor sign-in enabled (TWO_FACTOR_ENABLED)`.
3. Enroll one test user, sign out, sign in with password and code.
4. Give each app a link to the page
   ([integration guide](integration.md#two-factor-sign-in)) and tell the users
   of the tenants. Apps that read `amr` can now demand `otp`.

**Break-glass.** A user who lost both the authenticator and the recovery codes
gets the second factor removed on the server:

```sh
docker compose -f docker-compose.prod.yml exec launch-kit \
  /app/launch-kit two-factor-reset --tenant <slug> --email <address>
```

It removes the secret and the recovery codes, writes audit `two_factor_reset`
with actor `break-glass`, and prints one success line. Exit 1: unknown tenant
or user, or no second factor to remove. Check the person's identity first;
this command bypasses the second factor.

### S3 email attachments

Set `S3_BUCKET` to enable attachments in campaign emails. Upload files to the
bucket, register them via `POST /admin/attachments` (`s3_key`, `filename`,
`content_type`, `size_bytes`) — the `s3_key` MUST live under `tenants/<tenant-id>/`
or registration is rejected — then reference the returned attachment IDs in a
campaign mail. The sender fetches each object via `GetObject` on send — the app
only needs read access to the bucket.

## Reverse Proxy (Nginx)

For production, put Nginx in front for SSL termination. The frontend's Nginx
then no longer is the edge: bind port 3000 to loopback, then switch it to
appending `X-Forwarded-For` (see [TRUSTED_PROXIES](#trusted_proxies)).

```nginx
server {
    listen 443 ssl;
    server_name auth.example.com;

    ssl_certificate     /etc/ssl/certs/auth.example.com.pem;
    ssl_certificate_key /etc/ssl/private/auth.example.com.key;

    # Admin UI
    location / {
        proxy_pass http://127.0.0.1:3000;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

Set `ISSUER_URL=https://auth.example.com` so JWT `iss` claims use the public URL.

### TRUSTED_PROXIES

**REQUIRED for any deployment behind a reverse proxy (Caddy, Nginx, a load
balancer).** The rate limiter keys its per-IP token buckets on the client IP.
Behind a proxy, every request's direct peer (`RemoteAddr`) is the *proxy's* IP —
identical for all clients. If `TRUSTED_PROXIES` is unset in that setup, the
per-IP limiter collapses into **one global bucket per path**: a single attacker
sending ~`RATE_LIMIT_TOKEN` POSTs/min to `/token` (or `RATE_LIMIT_LOGIN` to
`/login`) exhausts the shared bucket and blocks **every** token exchange or login
across all tenants — a platform-wide DoS. It also nullifies the IP dimension of
brute-force defense.

Set it to the IPs/CIDRs of your proxy hops (comma-separated). The backend then
trusts `X-Forwarded-For` only from those hops and derives the real client IP from
the rightmost untrusted entry, so buckets are per real client again. Spoofed
leftmost `X-Forwarded-For` values are ignored.

- **Docker Compose (this repo):** the Caddy proxy (`deploy/`) and the
  frontend's Nginx (root `docker-compose.yml`) sit on the default compose
  bridge network with no pinned subnet, so trust Docker's default address pool:
  `TRUSTED_PROXIES=172.16.0.0/12`. This is the default of both compose files.
  The frontend's Nginx is the edge: for `/t/` and `/platform/` it overwrites
  `X-Forwarded-For` with the connecting address. Appending would be unsafe
  there: connections through docker-proxy (IPv6, hairpin) arrive from the
  bridge gateway, inside the trusted pool, and the limiter would take the
  client-written value.
- **Your own proxy in front of the frontend's Nginx** (as in
  [Reverse Proxy](#reverse-proxy-nginx)): first make port 3000 unreachable
  from outside — publish it on loopback only
  (`"127.0.0.1:${EXTERNAL_PORT}:3000"` in `docker-compose.yml`) or firewall it.
  Then switch `frontend/nginx.conf` to
  `proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;`. Keep
  `TRUSTED_PROXIES=172.16.0.0/12`: a host proxy reaches Nginx through the
  bridge gateway, which is already in that pool. If clients can still reach
  port 3000 directly, they can spoof their IP again — Nginx must stay the
  edge whenever port 3000 is reachable from outside.
- **External proxy talking to the backend directly:** add the proxy's LAN IP
  or CIDR, e.g. `TRUSTED_PROXIES=10.0.0.0/24`.

**Leave it unset only when clients hit the backend directly** (no proxy in
front). With an `https` `ISSUER_URL` and an empty `TRUSTED_PROXIES`, the backend
logs a startup WARNING naming this risk — it does not fail, because direct
`https` exposure is a legitimate (if unusual) configuration.

## SMTP Configuration

### Common Providers

**Gmail (App Password):**
```env
SMTP_HOST=smtp.gmail.com
SMTP_PORT=587
SMTP_USER=you@gmail.com
SMTP_PASSWORD=your-app-password
SMTP_FROM=you@gmail.com
```

**Mailgun:**
```env
SMTP_HOST=smtp.mailgun.org
SMTP_PORT=587
SMTP_USER=postmaster@mg.example.com
SMTP_PASSWORD=your-mailgun-password
SMTP_FROM=noreply@example.com
```

**Amazon SES:**
```env
SMTP_HOST=email-smtp.us-east-1.amazonaws.com
SMTP_PORT=587
SMTP_USER=your-ses-smtp-user
SMTP_PASSWORD=your-ses-smtp-password
SMTP_FROM=noreply@example.com
```

**Generic SMTP:**
```env
SMTP_HOST=mail.example.com
SMTP_PORT=587
SMTP_USER=user@example.com
SMTP_PASSWORD=password
SMTP_FROM=user@example.com
```

### Per-Tenant SMTP

Each tenant can have its own SMTP configuration. Set via the tenant import API:

```json
{
  "slug": "my-app",
  "name": "My App",
  "smtp": {
    "smtp_host": "smtp.my-app.com",
    "smtp_port": "587",
    "smtp_user": "noreply@my-app.com",
    "smtp_password": "secret",
    "smtp_from": "noreply@my-app.com",
    "smtp_from_name": "My App"
  }
}
```

If a tenant has no SMTP config, the global SMTP settings are used. If no global SMTP is configured, emails are logged to stdout.

### Bounces and complaints

Launch Kit keeps one suppression list for all tenants, whatever the mail
provider: no path mails a listed address (campaigns, flows, double opt-in,
sign-up and password reset). Each skipped send writes the audit entry
`mail_suppressed`; a campaign recipient gets status `suppressed`. Amazon SES
fills the list through the built-in adapter below. For any other provider
(Postmark, SendGrid, Mailgun, Brevo, ...), a small relay verifies that
provider's bounce webhook and calls the admin operation `createSuppression`
with `reason`, `source` (the provider's name) and `message_id`. Give the relay
a client with only `suppression:write` ([scoped tokens](#scoped-tokens-for-the-admin-tool-and-relays)).
The same operation blocks an address by hand (`reason` `manual`).

### SES bounces and complaints

Amazon SES reviews an account at about 5 % hard bounces or 0.1 % complaints
and can pause sending. A pause stops the mail of every tenant at once. So
Launch Kit keeps one suppression list for all tenants: SES reports a
permanent bounce or a complaint to `POST /platform/ses-feedback` through
Amazon SNS, and no path mails that address again (campaigns, flows, double
opt-in, sign-up and password reset). Each skipped send writes the audit entry
`mail_suppressed`; a campaign recipient gets status `suppressed`. Transient
bounces are logged, never suppressed.

The endpoint accepts only messages with a valid SNS signature (version 1 or
2) and fetches the signing certificate only from
`https://sns.<region>.amazonaws.com`. Launch Kit creates no AWS resources; set
them up by hand once per SES account and region, in the region of your SES
identity:

1. **SNS topic.** SNS console → Topics → Create topic → type *Standard*,
   name e.g. `launch-kit-ses-feedback`. Note the topic ARN.
2. **HTTPS subscription.** On the topic: Create subscription → protocol
   *HTTPS* → endpoint `https://<your-domain>/platform/ses-feedback`. Leave
   *raw message delivery* off: raw messages carry no signature and get 403.
   Launch Kit confirms the subscription itself; after a few seconds its
   status is *Confirmed*, and the log shows
   `ses feedback: confirmed subscription to <topic ARN>`. A subscription
   stuck at *Pending confirmation* means SNS cannot reach the URL, or the
   topic is missing from `SES_SNS_TOPIC_ARN`.
3. **SES notifications.** SES console → Identities → your domain or address
   (every identity you send from, including each tenant's own `smtp_from`
   domain if it uses the same SES account) → Notifications → Edit → set
   *Bounce feedback* and *Complaint feedback* to the topic. *Include original
   headers* may be on or off. Leave *Delivery feedback* empty; it is ignored
   anyway. Email feedback forwarding can stay on.
   SES event publishing via a configuration set with an SNS destination for
   *Hard bounces* and *Complaints* works too.
4. **Restrict the topic.** In `deploy/.env` set
   `SES_SNS_TOPIC_ARN=<topic ARN>` (several: comma-separated) and restart
   `launch-kit`. Until it is set, the endpoint answers 404, so do this before
   step 2. Messages from other topics get 403, even when signed.
5. **Test** with the SES mailbox simulator. Send one mail each to
   `bounce@simulator.amazonses.com` and `complaint@simulator.amazonses.com`,
   for example as contacts in a test segment with a campaign. Within
   a few minutes both are on the list:

   ```sh
   node tools/launch-kit-admin.mjs listSuppressions
   ```

   A second send to either address is skipped and shows up as
   `mail_suppressed` in the audit log. Remove them afterwards
   (`deleteSuppression --param email=<address> --confirm`).

An address removed from the list gets mail again at once. Remove only
addresses you know are deliverable again.

## SQLite

Launch Kit uses SQLite with WAL mode and foreign keys enabled.

### Volume Mount

In Docker Compose, data lives in a named volume:

```yaml
volumes:
  - launch-kit-data:/data
```

The default database path is `/data/launch-kit.db` inside the container.

### Backups

Never copy the database file of a running instance: the newest rows sit in the
WAL file. `deploy/backup.sh` takes a consistent snapshot, checks its integrity
and removes old ones; see [Backup](../deploy/README.md#backup). For the root
`docker-compose.yml`, name its volume (`docker volume ls` shows it) and a
directory outside the clone, because the snapshots hold password hashes and
contacts:

```bash
VOLUME=<project>_launch-kit-data ./deploy/backup.sh /path/to/backups
```

Keep a copy of `SMTP_ENCRYPTION_KEY` and `KEY_ENCRYPTION_KEY` in a secret store,
**apart from the backups**: without the keys, stored SMTP passwords and signing
keys cannot be read; whoever has a backup and the keys can forge tokens.

### Performance

SQLite handles thousands of concurrent reads efficiently. Write throughput is sequential but sufficient for most deployments. If you need higher write throughput, consider running multiple Launch Kit instances with separate databases per tenant group.

## Health Check

```bash
curl http://localhost:8080/platform/health
# {"commit":"4695f1a","status":"ok"}
```

Docker Compose includes a built-in health check that polls `/platform/health` every 30 seconds.

### Build commit

Both images take a `COMMIT` build argument (default `dev`); `docker compose
build` reads it from the `COMMIT` environment variable:

```bash
COMMIT=$(git rev-parse --short HEAD) docker compose build
```

The backend reports it in `/platform/health`, the frontend serves it at
`/version.json`, and the admin sidebar shows both. The sidebar turns amber
when frontend and backend run different commits, e.g. after a partial deploy.

## Multi-Tenant Setup

### Creating Tenants

**Option 1: Auto-import on startup** — set `TENANT_CONFIG` to a JSON file path:

```env
TENANT_CONFIG=/data/tenant-config.json
```

**Option 2: API import** — use the platform admin API. Log in against the
default tenant (`DEFAULT_TENANT` slug) to obtain a platform admin token, then
call the platform routes:

```bash
TOKEN=$(curl -s http://localhost:8080/t/launch-kit/auth/login \
  -d '{"email":"admin@launch-kit.local","password":"<ADMIN_PASSWORD>"}' | jq -r .access_token)

curl -X POST http://localhost:8080/platform/admin/tenants/import \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "slug": "my-app",
    "name": "My App",
    "registration_enabled": true,
    "admin": {"email": "<an address you control>", "password": "<12 to 72 bytes>"},
    "clients": [{"name": "My SPA", "redirect_uris": ["https://my-app.com/callback"]}]
  }'
```

**Option 3: Batch import** — import multiple tenants in one request:

```bash
curl -X POST http://localhost:8080/platform/admin/tenants/import-batch \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '[
    {"slug": "app-1", "name": "App One", "admin": {"email": "<address you control>", "password": "..."}},
    {"slug": "app-2", "name": "App Two", "admin": {"email": "<address you control>", "password": "..."}}
  ]'
```

Use admin addresses you control. An address on a domain nobody owns can be registered by someone else, who then resets the password and takes over the tenant.

## Security Checklist

- [ ] Change `ADMIN_PASSWORD` from default
- [ ] Set `CORS_ORIGINS` to your specific domains (not `*`)
- [ ] Use HTTPS in production (`ISSUER_URL` must use `https://`)
- [ ] Set strong passwords for all admin accounts and set `PASSWORD_BREACH_CHECK=1`
- [ ] Configure SMTP with authentication (not open relay)
- [ ] Mount SQLite volume to persistent storage
- [ ] Back up the database regularly
- [ ] Keep `DEFAULT_TENANT_REGISTRATION` empty unless needed
