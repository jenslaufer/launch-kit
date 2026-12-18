# Production Deployment

Deploy launch-kit on a single server with automatic HTTPS via Caddy.

## Prerequisites

- Docker and Docker Compose v2
- Domain DNS A record pointing to the server

## Quick Start

```bash
cd deploy
cp .env.example .env    # 1. Copy env template
vim .env                # 2. Set domain, admin credentials, SMTP
./deploy.sh             # 3. Deploy
```

Caddy obtains TLS certificates automatically from Let's Encrypt.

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
semver tag (`v1.2.3`) or a per-commit tag (`sha-abc1234`) in `.env`. The value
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

If `sqlite3` is not installed on the host, the script falls back to a one-shot
sqlite container, so no host packages are required.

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
Internet → Caddy (:80/:443) → /api/*, /platform/health, /.well-known/* → backend (:8080)
                             → /*                              → frontend (:3000)
```

No ports are exposed except 80 and 443 through Caddy.
