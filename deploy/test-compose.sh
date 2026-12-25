#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")"

PASS=0
FAIL=0

check() {
    local desc="$1"
    shift
    if "$@" >/dev/null 2>&1; then
        echo "  PASS  $desc"
        PASS=$((PASS + 1))
    else
        echo "  FAIL  $desc"
        FAIL=$((FAIL + 1))
    fi
}

echo "=== Deploy validation ==="

# 1. docker-compose.prod.yml syntax
check "docker-compose.prod.yml is valid" \
    docker compose -f docker-compose.prod.yml config --quiet

# 2. .env.example has all vars referenced in compose file
MISSING_VARS=()
for var in $(grep -oP '\$\{\K\w+' docker-compose.prod.yml | sort -u); do
    if ! grep -q "^${var}=" .env.example && ! grep -q "^# ${var}=" .env.example; then
        MISSING_VARS+=("$var")
    fi
done
check ".env.example covers all compose vars" test ${#MISSING_VARS[@]} -eq 0
if [ ${#MISSING_VARS[@]} -gt 0 ]; then
    echo "         Missing: ${MISSING_VARS[*]}"
fi

# 3. deploy.sh is executable with proper shebang
check "deploy.sh is executable" test -x deploy.sh
SHEBANG=$(head -1 deploy.sh)
check "deploy.sh has bash shebang" test "$SHEBANG" = "#!/usr/bin/env bash" -o "$SHEBANG" = "#!/bin/bash"

# 4. Caddyfile basic checks
check "Caddyfile exists" test -f Caddyfile
check "Caddyfile has domain placeholder" grep -q 'DOMAIN' Caddyfile
check "Caddyfile has reverse_proxy directives" grep -q 'reverse_proxy' Caddyfile
check "Caddyfile has security headers" grep -q 'X-Frame-Options' Caddyfile
# The backend sets a stricter CSP on some responses (the sandbox on SVG logos);
# the edge may only fill in a missing one, never replace it.
check "Caddyfile sets CSP only when the upstream sent none" grep -q '?Content-Security-Policy' Caddyfile
check "Caddyfile proxies /api/* to backend" grep -q 'reverse_proxy launch-kit:8080' Caddyfile
check "Caddyfile proxies default to frontend" grep -q 'reverse_proxy frontend:3000' Caddyfile

# 5. README exists
check "README.md exists" test -f README.md

# 6. deploy.sh probes /platform/health (not legacy /health)
check "deploy.sh probes /platform/health" grep -q '/platform/health' deploy.sh

# 7. backup.sh WAL-recovery + row-count sanity tests (#252)
check "backup.sh WAL/row-count tests pass" ./backup_test.sh

# 8. deploy.sh recreates the app containers, never the shared Caddy
check "deploy.sh force-recreates launch-kit and frontend only" ./deploy_test.sh

echo ""
echo "Results: $PASS passed, $FAIL failed"
[ "$FAIL" -eq 0 ] || exit 1
