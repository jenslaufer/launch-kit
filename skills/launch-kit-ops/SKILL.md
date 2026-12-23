---
name: launch-kit-ops
description: Operate a running Launch Kit instance - health and build commit, backups and restore checks, updates and rollbacks, SMTP key rotation, moving a tenant to another instance, reading startup warnings, listing and removing suppressed (bounced or complained) addresses, turning on two-factor sign-in, removing a user's lost second factor, and giving the admin tool or a bounce relay its own client token instead of the admin password. Use when asked to "check launch kit health", "back up launch kit", "update launch kit", "roll back launch kit", "rotate the SMTP key", "move a tenant to another instance", "why does this address get no mail", "turn on two-factor", "a user lost their authenticator", or "stop using the admin password in the tool".
---

# Operate Launch Kit

Tool commands (`node tools/launch-kit-admin.mjs`) run from the repo root; installed as a plugin or extension, use `<skill folder>/../../tools/launch-kit-admin.mjs` instead, with the env file at `~/.config/launch-kit/.env.agent` (`$XDG_CONFIG_HOME/launch-kit/` if that variable is set); `.env.agent` below means that file, and never create one in the user's project. Production commands run in `deploy/` on the server and always pass `-f docker-compose.prod.yml`: without it Compose picks the repo-root `docker-compose.yml` and acts on another project without an error. **Ask the human first** before any step that changes the server. Never print secrets.

## 1. Health and build commit

```sh
curl -s <base>/platform/health   # {"commit":"<7 hex>","status":"ok"}
curl -s <base>/version.json      # frontend commit
```

`<base>` is `https://<domain>` in production, `http://localhost:<EXTERNAL_PORT>` locally.

Both commits must match `LAUNCH_KIT_VERSION` in `deploy/.env`: `sha-<commit>` carries it in the name, a release tag points at it (`git rev-parse --short=7 '<tag>^{commit}'`). Different commits mean a partial deploy; the admin sidebar turns amber.

## 2. Startup warnings

```sh
docker compose -f docker-compose.prod.yml logs launch-kit | grep -E 'WARNING|refus|SMTP key rotation'
```

- `... share a value`: two of `SIGNING_KEY`, `SMTP_ENCRYPTION_KEY`, `KEY_ENCRYPTION_KEY` are equal. Fix by rotating `SMTP_ENCRYPTION_KEY` (step 5), never `SIGNING_KEY`.
- `ISSUER_URL is https but TRUSTED_PROXIES is empty`: set `TRUSTED_PROXIES` (default `172.16.0.0/12`).
- `TRUSTED_PROXIES entry ... skipped`: fix the value.
- `SMTP_ENCRYPTION_KEY cannot decrypt N stored SMTP passwords`: those tenants re-enter their SMTP password.
- `left N legacy SMTP passwords unchanged`: old ciphertext the key cannot open, or plaintext that stays until re-entered.
- Refused start, `decrypts none of the stored v1 SMTP passwords`: wrong key. Follow docs/deployment.md, section SMTP_ENCRYPTION_KEY, exactly; try every key candidate before clearing anything.
- Refused start, `KEY_ENCRYPTION_KEY cannot decrypt the stored signing keys`: restore the right key. Nothing was changed.
- Refused start, `TWO_FACTOR_ENABLED needs KEY_ENCRYPTION_KEY` or `TWO_FACTOR_ENABLED="..."`: set the key, or use `1`, `true`, `0` or `false`.
- Refused start, `PASSWORD_BREACH_CHECK="..."`: use `1`, `true`, `0` or `false`.
- `ADMIN_PASSWORD is shorter than 12 characters`: the seed only sets it for a new account. The human changes the admin's password in the UI, then the value in `.env`.
- Refused start, `Failed to import tenant config ... password must be at least`: a new tenant in the `TENANT_CONFIG` file has a password that is too short (admins need 12 characters). The human sets a longer one.
- `breach check skipped`: api.pwnedpasswords.com did not answer; the password was accepted. If it repeats, check outbound HTTPS. `... for the remaining users ... time budget used up`: a large import had more passwords than the check could cover in 10 seconds.
- Refused start naming `ADMIN_PASSWORD`, `SIGNING_KEY`, `CORS_ORIGINS` or a `RATE_LIMIT_*` variable: fix that value in `.env`.

## 3. Backup and restore check

```sh
cd deploy && ./backup.sh /mnt/backups
```

Locally, pass the volume of your Compose project: `VOLUME=<project>_launch-kit-data deploy/backup.sh <dir>`. The script uses host `sqlite3` only when it can read the volume (root), else a container. Snapshots are mode 600: they hold password hashes and sealed secrets. It snapshots via `sqlite3 .backup`, compares the `tenants` row count with the live database, runs `PRAGMA integrity_check` and prunes files older than `RETENTION_DAYS` (default 14). It must print `Backup complete: ...`. Restore check without touching the live data:

```sh
docker run --rm -u 0 -v /mnt/backups:/b keinos/sqlite3 sqlite3 /b/<file> "PRAGMA integrity_check; SELECT slug FROM tenants;"
```

It prints `ok` and the tenant slugs. A real restore overwrites the live database: **ask the human first**, then follow the restore block at the end of docs/deployment.md, section SMTP_ENCRYPTION_KEY (stop `launch-kit`, back up the current state, `cat` the backup into `/data/launch-kit.db`, remove the `-wal`/`-shm` files, start).

## 4. Update or roll back

1. Back up (step 3).
2. Pick the target tag, a release `vX.Y.Z` or a commit `sha-<7 hex>`, and check it exists for `launch-kit` and `launch-kit-frontend` (`launch-kit-setup`, step 4).
3. Show the human the old and new value. On their yes, set `LAUNCH_KIT_VERSION` in `deploy/.env` and run `./deploy.sh`.
4. Check step 1: the commit matches the new tag. Then check step 2.

Roll back the same way with the previous tag. A rollback to a version from before signing-key encryption (`KEY_ENCRYPTION_KEY`) needs the backup taken before that upgrade: older images cannot read encrypted keys.

## 5. Rotate SMTP_ENCRYPTION_KEY

Follow docs/deployment.md, section "Rotating SMTP_ENCRYPTION_KEY", in order. **Ask the human first.**

1. `RETENTION_DAYS=36500 ./backup.sh /root/keep` (kept out of the rotation).
2. Generate the new key into a file, never on screen: `openssl rand -hex 32 > /root/smtp-key.new && chmod 600 /root/smtp-key.new`. The human stores it in the secret store **before** the restart.
3. In `deploy/.env`, uncomment `# SMTP_ENCRYPTION_KEY_PREVIOUS=` and give it the current value; set `SMTP_ENCRYPTION_KEY` to the new one. Edit the lines in place, without echoing values.
4. `docker compose -f docker-compose.prod.yml up -d launch-kit`. The log shows `SMTP key rotation: N re-encrypted, M already current, K unreadable`. A refused start means `SMTP_ENCRYPTION_KEY_PREVIOUS` is not the old key: fix it. Do **not** run the recovery steps.
5. Once `unreadable` equals the count from before (normally 0), comment out `SMTP_ENCRYPTION_KEY_PREVIOUS` and start again. The human keeps the old key in the secret store, apart from the backups, as long as older backups or exports exist. Delete `/root/smtp-key.new`.

Never rotate `SIGNING_KEY`: it breaks the click links in every mail already sent. There is no rotation path for `KEY_ENCRYPTION_KEY`: losing or changing it makes every signing key unreadable.

## 6. Move a tenant to another instance

Exports hold users and sealed secrets. Write them outside the repo, mode 600, and delete them after the import.

```sh
node tools/launch-kit-admin.mjs listTenants   # find the tenant id
mkdir -p ~/launch-kit-exports && chmod 700 ~/launch-kit-exports
node tools/launch-kit-admin.mjs exportTenant --param id=<id> --param mode=migration --out ~/launch-kit-exports/<slug>.json
```

`mode=migration` includes the SMTP password, password hashes, client secrets and contact history, sealed with `SMTP_ENCRYPTION_KEY`. The target must run the same or a newer version, and opens them only with the same key as `SMTP_ENCRYPTION_KEY` or `SMTP_ENCRYPTION_KEY_PREVIOUS`. Do not edit user emails, client IDs or the SMTP host, port and user in the file: the sealed values then do not open. Otherwise use `mode=seed` (default): it leaves those out, so users reset their passwords and the tenant re-enters SMTP.

For the target, create a second env file with mode 600 outside any project, `~/.config/launch-kit/.env.agent.target`, and fill it as in `launch-kit-setup`, step 7. Show the human the slug and target URL. On their yes:

```sh
node tools/launch-kit-admin.mjs importTenant --agent-env ~/.config/launch-kit/.env.agent.target --confirm --json-file ~/launch-kit-exports/<slug>.json --out ~/launch-kit-exports/<slug>-import.json
```

- 201: the tool prints only the `warnings` of the result (dropped flags, skipped contacts); the rest stays in the file.
- 409 `conflict`: the slug exists on the target, or a `client_id` is already in use there; the message says which.
- `--out` keeps the import result in a mode-600 file instead of the output: after a seed import it holds the new secrets of confidential clients. The human hands them to the apps; never print the file.

Then `rm ~/launch-kit-exports/<slug>.json`.

## 7. Suppressed addresses (bounces and complaints)

Listed addresses get no mail from any tenant. Amazon SES fills the list through its SNS feed (setup: docs/deployment.md, section "SES bounces and complaints"); other providers through a relay that calls `createSuppression`.

```sh
node tools/launch-kit-admin.mjs listSuppressions --param limit=100 --param offset=0
```

Each entry has `email`, `reason` (`bounce`, `complaint` or `manual`), `source` (`ses`, `manual` or the relay's provider), `message_id` and `created_at`. A skipped send shows up as audit entry `mail_suppressed` naming the entry `id`.

Remove an address only when the human confirms it is deliverable again (mailbox fixed, complaint withdrawn): SES pauses sending at about 5 % hard bounces or 0.1 % complaints. **Ask the human first.** On their yes:

```sh
node tools/launch-kit-admin.mjs deleteSuppression --param email=<address> --confirm
```

The address gets mail at once; the removal is audited as `suppression_delete`.

Block an address by hand only when the human asks (e.g. a recipient asked by mail to get nothing more): it stops mail from every tenant. **Ask the human first.** On their yes:

```sh
node tools/launch-kit-admin.mjs createSuppression --confirm --json '{"email":"<address>","reason":"manual","detail":"<why>"}'
```

201 adds it (audited as `suppression_create`); 200 means it was already listed and keeps its first report.

## 8. Two-factor sign-in (TOTP)

`TWO_FACTOR_ENABLED=1` in `deploy/.env` lets users add an authenticator app at `/t/<slug>/auth/two-factor`; unset turns the code step off and keeps the stored secrets. It needs `KEY_ENCRYPTION_KEY`. Follow docs/deployment.md, section "Two-factor sign-in", for the staged rollout. **Ask the human first.** The admin UI asks an admin with TOTP for the code. Warn them: `tools/launch-kit-admin.mjs` with a password does not and fails with `mfa_required` for such an admin. Move the tool to a client first (section 9).

Break-glass, when a user lost the authenticator and the recovery codes. The human checks the person's identity first. **Ask the human first.** On their yes:

```sh
docker compose -f docker-compose.prod.yml exec launch-kit /app/launch-kit two-factor-reset --tenant <slug> --email <address>
```

It prints one line `two-factor sign-in removed for <address> in tenant <slug>` and audits `two_factor_reset` with actor `break-glass`. Exit 1: unknown tenant or user, or no second factor to remove.

## 9. Scoped tokens for the tool and relays

A confidential client of the platform tenant with a capability replaces the admin password: `platform:admin` for this tool, `suppression:write` for a bounce relay (createSuppression only). Details: docs/deployment.md, section "Scoped tokens". **Ask the human first.** On their yes, with the password still in `.env.agent`:

```sh
mkdir -p ~/.config/launch-kit
node tools/launch-kit-admin.mjs createClient --param slug=<DEFAULT_TENANT> --json '{"name":"admin-tool","redirect_uris":["http://localhost/unused"]}' --secret-out ~/.config/launch-kit/admin-tool.client
node tools/launch-kit-admin.mjs setClientCapabilities --confirm --param slug=<DEFAULT_TENANT> --param id=<client_id> --json '{"capabilities":["platform:admin"]}'
```

Move the two values into `.env.agent` without printing them, then delete the file:

```sh
node -e 'const fs=require("fs"),[src,f]=process.argv.slice(1),v=Object.fromEntries(fs.readFileSync(src,"utf8").trim().split("\n").map(l=>[l.slice(0,l.indexOf("=")),l.slice(l.indexOf("=")+1)]));
let t=fs.readFileSync(f,"utf8");for(const k of ["CLIENT_ID","CLIENT_SECRET"]){const re=new RegExp("^LAUNCH_KIT_"+k+"=.*$","m");t=re.test(t)?t.replace(re,()=>"LAUNCH_KIT_"+k+"="+v[k]):t.replace(/\n?$/,"\n")+"LAUNCH_KIT_"+k+"="+v[k]+"\n"}fs.writeFileSync(f,t)' ~/.config/launch-kit/admin-tool.client .env.agent
node tools/launch-kit-admin.mjs listTenants && rm ~/.config/launch-kit/admin-tool.client
```

Then blank `LAUNCH_KIT_ADMIN_PASSWORD` in `.env.agent`.

Only the human admin changes capabilities; the tool's own client gets 403. For a later `setClientCapabilities`: `cp -p .env.agent .env.agent.human` (git ignores that name), blank its two `LAUNCH_KIT_CLIENT_*` lines, the human fills in the admin email and password; pass it with `--agent-env .env.agent.human`, then delete `.env.agent.human` and `.env.agent.human.token`. `mfa_required`: the admin has TOTP. Do not delete the working client, a new one cannot get capabilities; follow docs/deployment.md, "Change capabilities later". `--json '{"capabilities":[]}'` revokes at once.

Leaked `suppression:write` secret: **ask the human**, then `deleteClient --confirm --param slug=<DEFAULT_TENANT> --param id=<client_id>`. Then remove the addresses it added: docs/deployment.md, "A `suppression:write` secret leaked".

Leaked `platform:admin` secret: tell the human at once that the instance counts as taken over. Deleting the client is not enough. Go through docs/deployment.md, section "A platform:admin secret leaked" (offline, restore, new passwords), with the human. **Ask before each step**: it stops the service and loses data.

Next: `launch-kit-tenant`.
