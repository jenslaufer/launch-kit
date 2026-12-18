#!/usr/bin/env bash
# Runs deploy.sh against a fake docker and checks the compose calls it makes.
# Why (2026-10-21/22): after a pull, `compose up -d` was observed to keep the
# old frontend (then backend) container; only a digest comparison caught it.
# deploy.sh must pull and recreate the app services only: the shared caddy
# also serves other sites on the droplet, so no call may pull or recreate it.
set -euo pipefail
cd "$(dirname "$0")"

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
cp deploy.sh "$TMP/"
touch "$TMP/.env"
mkdir "$TMP/bin"
# FAIL_ON: a substring; the matching docker call exits 1 (simulates e.g. an
# unhealthy launch-kit failing caddy's depends_on check).
cat > "$TMP/bin/docker" <<'FAKE'
#!/usr/bin/env bash
echo "$*" >> "$DOCKER_LOG"
if [ -n "${FAIL_ON:-}" ] && [[ "$*" == *"$FAIL_ON"* ]]; then exit 1; fi
exit 0
FAKE
chmod +x "$TMP/bin/docker"

fail=0
run() { : > "$TMP/docker.log"; DOCKER_LOG="$TMP/docker.log" PATH="$TMP/bin:$PATH" FAIL_ON="${1:-}" "$TMP/deploy.sh" > "$TMP/out.log" 2>&1; }
line() { grep -nF -- "$1" "$TMP/docker.log" | head -1 | cut -d: -f1 || true; }
PULL="compose -f docker-compose.prod.yml pull launch-kit frontend"
RECREATE="compose -f docker-compose.prod.yml up -d --no-deps --force-recreate launch-kit frontend"
START="compose -f docker-compose.prod.yml up -d --no-recreate"

# 1. Happy path: pull, recreate the apps, start whatever is missing, health check.
if ! run; then cat "$TMP/out.log"; echo "FAIL  deploy.sh exited non-zero"; fail=1; fi
p=$(line "$PULL"); r=$(line "$RECREATE"); s=$(line "$START"); h=$(line "/platform/health")
if [ -z "$p" ] || [ -z "$r" ] || [ -z "$s" ] || [ -z "$h" ]; then
  echo "FAIL  missing call (pull=$p recreate=$r start=$s health=$h)"; fail=1
elif ! { [ "$p" -lt "$r" ] && [ "$r" -lt "$s" ] && [ "$s" -lt "$h" ]; }; then
  echo "FAIL  order must be pull, recreate, up --no-recreate, health check"; fail=1
fi
# Allow-list: every compose call is one of these; anything else could touch caddy.
while IFS= read -r c; do
  case "$c" in
    "$PULL"|"$RECREATE"|"$START") ;;
    "compose -f docker-compose.prod.yml exec -T launch-kit "*) ;;
    "compose -f docker-compose.prod.yml logs "*|"compose -f docker-compose.prod.yml ps") ;;
    *) echo "FAIL  unexpected docker call: $c"; fail=1 ;;
  esac
done < "$TMP/docker.log"
if grep -q caddy "$TMP/docker.log"; then echo "FAIL  caddy named in a docker call"; fail=1; fi

# 2. An unhealthy old launch-kit must not block the rollout: the recreate runs
#    before the depends_on-checked start.
run "up -d --no-recreate" || true
[ -n "$(line "$RECREATE")" ] || { echo "FAIL  recreate skipped when the start step fails"; fail=1; }

[ "$fail" -eq 0 ] && echo "PASS  deploy.sh pulls and recreates launch-kit and frontend only, recreate first"
exit $fail
