#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")"

if [ ! -f .env ]; then
    echo "No .env file found. Creating from .env.example..."
    cp .env.example .env
    echo "Edit .env with your settings, then re-run this script."
    exit 1
fi

# Pull and recreate the app services only. caddy also serves other sites on
# this host: a bare pull/up would replace it on any new caddy:2-alpine. Caddy
# changes (image pin, ports, volumes) therefore need a manual recreate.
# The explicit recreate is there because a plain `up -d` after a pull was
# observed to keep the old app containers (2026-10-21/22). It runs first:
# `up --no-recreate` checks caddy's depends_on (launch-kit healthy) and would
# abort the rollout while the old launch-kit is unhealthy.
echo "Pulling latest images..."
docker compose -f docker-compose.prod.yml pull launch-kit frontend

echo "Starting services..."
docker compose -f docker-compose.prod.yml up -d --no-deps --force-recreate launch-kit frontend
docker compose -f docker-compose.prod.yml up -d --no-recreate

echo "Waiting for health check..."
for i in $(seq 1 30); do
    if docker compose -f docker-compose.prod.yml exec -T launch-kit wget --no-verbose --tries=1 --spider http://localhost:8080/platform/health 2>/dev/null; then
        echo "launch-kit is healthy."
        break
    fi
    if [ "$i" -eq 30 ]; then
        echo "Health check failed after 30 attempts."
        docker compose -f docker-compose.prod.yml logs --tail=20
        exit 1
    fi
    sleep 2
done

echo ""
echo "Status:"
docker compose -f docker-compose.prod.yml ps
