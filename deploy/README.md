# Production Deployment

Deploy launch-kit on a single server with automatic HTTPS via Caddy.

## Prerequisites

- A Linux server with Docker and Docker Compose v2, and `openssl`. No Node needed.
- A domain with a DNS A record pointing to the server. For a test, `<server ip>.sslip.io` resolves without a record.
- Ports 80 and 443 reachable from the internet. If a host firewall is active (ufw, or a cloud firewall), open 80/tcp, 443/tcp and 443/udp. With ufw, Docker's published ports also need route rules:

  ```bash
  ufw allow 80/tcp && ufw allow 443/tcp && ufw allow 443/udp
  ufw route allow proto tcp from any to any port 80
  ufw route allow proto tcp from any to any port 443
  ufw route allow proto udp from any to any port 443
  ```

- An SMTP account: email verification and password reset send mails.

## Quick Start

Run this on the server:

```bash
git clone https://github.com/jenslaufer/launch-kit.git /opt/launch-kit
cd /opt/launch-kit/deploy
cp .env.example .env && chmod 600 .env

# 1. Generate the keys. The backend refuses to start without them.
for k in SIGNING_KEY SMTP_ENCRYPTION_KEY KEY_ENCRYPTION_KEY; do sed -i "s|^$k=\$|$k=$(openssl rand -hex 32)|" .env; done
sed -i "s|^ADMIN_PASSWORD=\$|ADMIN_PASSWORD=$(openssl rand -base64 24)|" .env

# 2. Set domain, admin email and SMTP (edit the existing lines).
sed -i "s|^DOMAIN=.*|DOMAIN=auth.example.com|" .env
sed -i "s|^ADMIN_EMAIL=.*|ADMIN_EMAIL=you@example.com|" .env
sed -i "s|^SMTP_HOST=.*|SMTP_HOST=smtp.example.com|" .env   # same for SMTP_USER, SMTP_FROM, ...
# Type SMTP_PASSWORD into .env with an editor.

# 3. Deploy the pinned version (LAUNCH_KIT_VERSION=v1.2.0 in .env).
./deploy.sh

# 4. Check. The first certificate can take 1-2 minutes.
for i in $(seq 1 24); do curl -fsS https://auth.example.com/platform/health && break; sleep 5; done
```

The `sed` for the keys fills only empty lines, so a rerun keeps existing keys.
Copy `SMTP_ENCRYPTION_KEY` and `KEY_ENCRYPTION_KEY` into a secret store off the
server: without them, stored SMTP passwords and signing keys cannot be read.

Caddy obtains TLS certificates automatically from Let's Encrypt. Health prints
`{"commit":"<7 hex>","status":"ok"}`, the commit of the pinned tag
(`git rev-parse --short=7 'v1.2.0^{commit}'`). Log in at `https://<domain>` as `ADMIN_EMAIL` with `ADMIN_PASSWORD` from
`.env`.

An agent can run these steps for you: see the `launch-kit-setup` skill in
[`skills/`](../skills/launch-kit-setup/SKILL.md).

## Update

Bump `LAUNCH_KIT_VERSION` in `.env` to the new tag, then redeploy:

```bash
cd deploy
./deploy.sh
```

Pulls the pinned images and restarts services with zero-downtime health checks.

### Image pinning

`docker-compose.prod.yml` pins both images to `${LAUNCH_KIT_VERSION}` rather
than `latest`, so deployments and rollbacks are deterministic. Set it to a
release tag (`v1.2.0`) or a per-commit tag of a newer main commit
(`sha-abc1234`) in `.env`; both images must have it. The value
is interpolated as `image: ...:<value>`, so `sha256:` digests are not valid.
To roll back, set the previous version and re-run `./deploy.sh`.

> **Namespace note:** the repo-root `docker-compose.yml` builds the images
> locally by default (`build: ./backend`, `build: ./frontend`) and tags them
> under `ghcr.io/solytics/*`. Production deploys should continue to use this
> `deploy/docker-compose.prod.yml`, which pulls the CI-published
> `ghcr.io/jenslaufer/*` images pinned to `${LAUNCH_KIT_VERSION}`.

## Backup

SQLite data lives in the `launch-kit-data` Docker volume. The database runs in
WAL mode, so a plain `cp` can capture a torn or stale snapshot. Use
[`backup.sh`](backup.sh) instead — it takes a consistent snapshot via
`sqlite3 ".backup"`, timestamps the output, verifies integrity, and prunes old
backups.

```bash
cd deploy
./backup.sh                 # writes to ./backups/
./backup.sh /mnt/backups    # or a custom destination
```

Configure via environment variables:

| Variable         | Default                   | Purpose                          |
| ---------------- | ------------------------- | -------------------------------- |
| `BACKUP_DIR`     | `./backups`               | Destination directory            |
| `RETENTION_DAYS` | `14`                      | Prune snapshots older than this  |
| `VOLUME`         | `deploy_launch-kit-data`  | Docker volume name               |
| `DB_NAME`        | `launch-kit.db`           | Database file name               |

If `sqlite3` is not installed on the host (or cannot read the volume), the
script falls back to a one-shot sqlite container and pulls
`keinos/sqlite3:latest` on first use (`SQLITE_IMAGE` overrides it), so no host
packages are required.

### Automated backups (host cron)

Run daily at 03:00 and keep 14 days of snapshots:

```cron
# crontab -e (as a user in the docker group)
0 3 * * * RETENTION_DAYS=14 /opt/launch-kit/deploy/backup.sh /mnt/backups >> /var/log/launch-kit-backup.log 2>&1
```

Adjust the path to wherever this repo is checked out. Store backups on a
separate volume or off-host for disaster recovery.

## Architecture

```
Internet → Caddy (:80/:443) → /t/*, /platform/*                          → backend (:8080)
                             → /*                              → frontend (:3000)
```

No ports are exposed except 80 and 443 through Caddy.
