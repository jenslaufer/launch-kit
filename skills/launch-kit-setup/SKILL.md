---
name: launch-kit-setup
description: Set up a Launch Kit instance, either locally for testing or on a production server with Caddy and pinned images, then connect the admin tool. Use when asked to "set up launch kit", "install launch kit", "deploy launch kit to a server", "run launch kit locally", or "connect the launch kit admin tool".
---

# Set up Launch Kit

This skill needs a clone of the repo (`git clone https://github.com/jenslaufer/launch-kit.git`): it uses the Compose files, `deploy/` and `tools/`. Run every command from the clone's root.

Never print secrets. Generate them into the env file without echoing, or let the human type them. Never overwrite a key that already holds a value: a lost `SMTP_ENCRYPTION_KEY` or `KEY_ENCRYPTION_KEY` makes stored SMTP passwords or signing keys unreadable.

## 1. Preflight

- `docker --version && docker compose version` works (Compose v2). `openssl version` and `node --version` (22+) work.
- Ask the human: local test mode (step 2) or production (step 3)?

## 2. Local test mode

Uses the repo-root `docker-compose.yml`; it builds both images.

```sh
cp .env.example .env && chmod 600 .env
for k in SIGNING_KEY SMTP_ENCRYPTION_KEY KEY_ENCRYPTION_KEY; do sed -i "s|^$k=\$|$k=$(openssl rand -hex 32)|" .env; done
sed -i "s|^ADMIN_PASSWORD=\$|ADMIN_PASSWORD=$(openssl rand -base64 24)|" .env
for k in ADMIN_PASSWORD SIGNING_KEY SMTP_ENCRYPTION_KEY KEY_ENCRYPTION_KEY; do echo "$k $(grep -c "^$k=." .env)"; done
```

Each key must print `1`. The `sed` fills only empty lines, so a rerun keeps existing keys.

- Port 3000 busy (`ss -ltn | grep ':3000 '`)? Pick a free port, e.g. 13000. In `.env` set `EXTERNAL_PORT=13000`, `ISSUER_URL=http://localhost:13000`, `CORS_ORIGINS=http://localhost:13000`. Edit the existing lines; never append a second one.
- `all predefined address pools have been fully subnetted`: create `docker-compose.override.yml` with `networks: {default: {ipam: {config: [{subnet: <free /24>}]}}}` (pick one no other network uses: `docker network inspect $(docker network ls -q) -f '{{range .IPAM.Config}}{{.Subnet}} {{end}}'`) and set `TRUSTED_PROXIES` to the same subnet in `.env` (the default `172.16.0.0/12` no longer covers the Nginx container).

Local tests read mails through the API instead of a mailbox: set `MAILER_MODE=capture` in `.env` (add the line once). `listCapturedMails --param slug=<slug>` then returns every sent mail with its body, so you can open confirmation and invite links. Never set it in production.

Use your own Compose project name, so the stack does not collide with another checkout. The build tags the images `ghcr.io/solytics/launch-kit*:latest`; if those tags already exist locally for another stack, set your own `image:` names in the override.

```sh
COMMIT=$(git rev-parse --short HEAD) docker compose -p launch-kit-local up -d --build
```

Use the same `-p` for every later `docker compose` command. The platform admin is `ADMIN_EMAIL` (`admin@launch-kit.local`), tenant `default`. Without `SMTP_HOST` and without capture mode, mails go to the log with recipient and subject only. Continue with step 5.

## 3. Production: `deploy/.env`

Run this on the server, in a checkout of the repo.

```sh
cp deploy/.env.example deploy/.env && chmod 600 deploy/.env
for k in SIGNING_KEY SMTP_ENCRYPTION_KEY KEY_ENCRYPTION_KEY; do sed -i "s|^$k=\$|$k=$(openssl rand -hex 32)|" deploy/.env; done
sed -i "s|^ADMIN_PASSWORD=\$|ADMIN_PASSWORD=$(openssl rand -base64 24)|" deploy/.env
for k in ADMIN_PASSWORD SIGNING_KEY SMTP_ENCRYPTION_KEY KEY_ENCRYPTION_KEY; do echo "$k $(grep -c "^$k=." deploy/.env)"; done
```

Each key must print `1`. Then ask the human for:

- `DOMAIN`: the public host, e.g. `auth.example.com`.
- `ADMIN_EMAIL`: an address the human controls. Never invent one.
- SMTP: `SMTP_HOST`, `SMTP_PORT`, `SMTP_USER`, `SMTP_FROM`, `SMTP_FROM_NAME`. The human types `SMTP_PASSWORD` into `deploy/.env` themselves; check with `grep -c '^SMTP_PASSWORD=.' deploy/.env`. Password reset and email verification need SMTP.

Edit the existing lines. Tell the human now: copy `SMTP_ENCRYPTION_KEY` and `KEY_ENCRYPTION_KEY` from `deploy/.env` into a secret store off this host, apart from the backups. Wait for their confirmation.

## 4. Production: pin the version and deploy

`LAUNCH_KIT_VERSION` defaults to `v1.0.0`, which GHCR does not publish. Pin a per-commit tag that exists for both images:

```sh
TAG=sha-$(git rev-parse --short=7 origin/main)
for r in launch-kit launch-kit-frontend; do
  T=$(curl -s "https://ghcr.io/token?scope=repository:jenslaufer/$r:pull" | node -pe 'JSON.parse(require("fs").readFileSync(0)).token')
  curl -s -H "Authorization: Bearer $T" "https://ghcr.io/v2/jenslaufer/$r/tags/list" | grep -q "\"$TAG\"" && echo "$r $TAG ok" || echo "$r $TAG MISSING"
done
```

Both must print `ok`. Then set `LAUNCH_KIT_VERSION=$TAG` in `deploy/.env`.

**Ask the human first** before each host change below:

- DNS: an A record for `DOMAIN` points at this server. Check `getent ahostsv4 <domain>` against the server's IP.
- Caddy: `deploy/docker-compose.prod.yml` runs its own Caddy on ports 80 and 443. Another proxy on those ports (`ss -ltn | grep -E ':(80|443) '`) blocks it; the human decides.
- The caddy container receives no `DOMAIN` variable, so `deploy/Caddyfile` falls back to `auth.example.com`. Replace its first line `{$DOMAIN:auth.example.com} {` with `<domain> {`.

Then deploy:

```sh
cd deploy && ./deploy.sh
```

It pulls both images, recreates them and waits for health. Caddy fetches the TLS certificate on the first request.

## 5. Check the instance

```sh
curl -s <base-url>/platform/health
```

It prints `{"commit":"<7 hex>","status":"ok"}` with HTTP 200. Base URL: `http://localhost:<EXTERNAL_PORT>` locally, `https://<domain>` in production. In production the commit must match `LAUNCH_KIT_VERSION`. On failure read `docker compose logs launch-kit` (production: `docker compose -f docker-compose.prod.yml logs launch-kit` in `deploy/`); `launch-kit-ops` lists the startup errors.

## 6. Backups (production)

`deploy/backup.sh` writes a checked SQLite snapshot. **Ask the human first** before adding the cron line; it changes the host. On a yes, add with `crontab -e` (adjust paths; keep the target off-host or on a separate volume):

```cron
0 3 * * * RETENTION_DAYS=14 /opt/launch-kit/deploy/backup.sh /mnt/backups >> /var/log/launch-kit-backup.log 2>&1
```

Check: run `deploy/backup.sh` once by hand; it prints `Backup complete: ...`.

## 7. Connect the admin tool

On the machine where the agent works, in the repo root:

```sh
cp .env.agent.example .env.agent && chmod 600 .env.agent
```

Set `LAUNCH_KIT_URL` (base URL, no trailing slash), `LAUNCH_KIT_TENANT` (`DEFAULT_TENANT`, normally `default`) and `LAUNCH_KIT_ADMIN_EMAIL` (`ADMIN_EMAIL`). The human copies `ADMIN_PASSWORD` from the server's env file into `LAUNCH_KIT_ADMIN_PASSWORD=` themselves. You never read it. Check only: `grep -c '^LAUNCH_KIT_ADMIN_PASSWORD=.' .env.agent` prints `1`.

## 8. Final check

```sh
node tools/launch-kit-admin.mjs listTenants
```

It prints a JSON array that holds the platform tenant (slug = `DEFAULT_TENANT`). `login failed: status 401`: wrong email or password in `.env.agent`.

Next: `launch-kit-tenant`, `launch-kit-ops`.
