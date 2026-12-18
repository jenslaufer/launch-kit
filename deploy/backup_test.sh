#!/usr/bin/env bash
#
# Tests for backup.sh — WAL recovery and the row-count sanity check (#252).
#
# Reproduction of the bug: a WAL-mode DB whose newest rows live ONLY in the
# -wal sidecar (not yet checkpointed into the main .db file). `.backup` must
# fold those frames into the snapshot, which it can only do with WRITE access
# to the data directory (it rebuilds the -shm index). A read-only mount — what
# `-v VOLUME:/data:ro` produced in the old container fallback — silently drops
# them, so the snapshot misses the most recent writes.
#
# This suite reproduces the data-dir read-only failure with a LOCAL sqlite3 (a
# read-only directory stands in for the `:ro` mount — same mechanism, no nested
# Docker required) and verifies that write access recovers the WAL. It also
# asserts the container fallback in backup.sh no longer uses `:ro` and now runs
# `-u 0`, so restoring `:ro` turns this suite red.
#
set -euo pipefail
cd "$(dirname "$0")"

PASS=0
FAIL=0
ok()  { echo "  PASS  $1"; PASS=$((PASS + 1)); }
bad() { echo "  FAIL  $1"; FAIL=$((FAIL + 1)); }

# Load backup.sh's helper functions without running its main flow.
# shellcheck source=backup.sh disable=SC1091
source ./backup.sh

WORK="$(mktemp -d)"
trap 'chmod -R u+w "$WORK" 2>/dev/null || true; rm -rf "$WORK"' EXIT

# LIVE_ROWS rows are inserted; they live ONLY in the -wal sidecar.
LIVE_ROWS=5

# make_wal_db <dir> : create <dir>/t.db in WAL mode with LIVE_ROWS rows that
# live ONLY in the -wal sidecar (the main .db file still shows 0). The -shm
# file is removed afterwards to mimic a process that exited without a clean
# checkpoint. Does NOT open the DB read-write afterwards — that would recover
# and checkpoint the WAL, defeating the fixture.
make_wal_db() {
    local dir="$1"
    rm -rf "$dir"; mkdir -p "$dir"
    sqlite3 "$dir/t.db" \
        "PRAGMA journal_mode=WAL; CREATE TABLE tenants(id INTEGER PRIMARY KEY, name TEXT);" >/dev/null 2>&1
    # Hold a reader connection open via a FIFO so the writer's close cannot
    # checkpoint — the inserted rows stay resident in the -wal file.
    mkfifo "$dir/cmd"
    sqlite3 "$dir/t.db" < "$dir/cmd" >/dev/null 2>&1 &
    local reader=$!
    exec 3>"$dir/cmd"
    printf 'BEGIN;\nSELECT count(*) FROM tenants;\n' >&3
    sleep 0.3
    sqlite3 "$dir/t.db" \
        "PRAGMA wal_autocheckpoint=0; INSERT INTO tenants(name) VALUES ('a'),('b'),('c'),('d'),('e');" >/dev/null 2>&1
    # Kill the reader UNcleanly (before the FIFO closes) so its exit does not
    # checkpoint the WAL — the rows must stay resident in the -wal file.
    kill -9 "$reader" 2>/dev/null || true
    exec 3>&-
    wait 2>/dev/null || true
    rm -f "$dir/cmd" "$dir/t.db-shm"
}

echo "=== backup.sh tests (#252) ==="

# Sanity: the fixture really puts the rows in the WAL only (main .db shows 0,
# the -wal sidecar is non-empty). immutable=1 reads the main file without
# recovering the WAL.
make_wal_db "$WORK/fix"
MAIN_ONLY="$(sqlite3 "file:$WORK/fix/t.db?immutable=1" 'SELECT count(*) FROM tenants;')"
if [ "$MAIN_ONLY" = "0" ] && [ -s "$WORK/fix/t.db-wal" ]; then
    ok "fixture: $LIVE_ROWS rows WAL-resident, 0 in main .db file"
else
    bad "fixture: expected main=0 with non-empty -wal, got main=$MAIN_ONLY"
fi

# 1. THE FIX — writable data dir: wal_backup folds the WAL into the snapshot.
wal_backup "$WORK/fix/t.db" "$WORK/snap_rw.db"
SNAP_RW="$(host_count "$WORK/snap_rw.db" tenants)"
if [ "$SNAP_RW" = "$LIVE_ROWS" ]; then
    ok "writable mount: snapshot captures all $LIVE_ROWS WAL-resident rows"
else
    bad "writable mount: snapshot has $SNAP_RW rows, expected $LIVE_ROWS"
fi

# 2. THE BUG — read-only data dir (stands in for the old :ro mount): the WAL
#    cannot be recovered, so the snapshot is missing rows (or fails outright).
make_wal_db "$WORK/ro"
chmod -R a-w "$WORK/ro"
SNAP_RO_COUNT="missing"
if wal_backup "$WORK/ro/t.db" "$WORK/snap_ro.db" 2>/dev/null && [ -f "$WORK/snap_ro.db" ]; then
    SNAP_RO_COUNT="$(host_count "$WORK/snap_ro.db" tenants 2>/dev/null || echo error)"
fi
chmod -R u+w "$WORK/ro"
if [ "$SNAP_RO_COUNT" != "$LIVE_ROWS" ]; then
    ok "read-only mount reproduces the bug (snapshot=$SNAP_RO_COUNT, live=$LIVE_ROWS)"
else
    bad "read-only mount unexpectedly captured the WAL — bug not reproduced"
fi

# 3. assert_counts: the sanity check rejects a mismatch and deletes the bad snapshot.
echo placeholder > "$WORK/victim.db"
if assert_counts 5 5 tenants "$WORK/victim.db" 2>/dev/null; then
    ok "assert_counts: equal counts pass"
else
    bad "assert_counts: equal counts should pass"
fi
if assert_counts 5 4 tenants "$WORK/victim.db" 2>/dev/null; then
    bad "assert_counts: mismatch should fail"
elif [ -f "$WORK/victim.db" ]; then
    bad "assert_counts: should delete the bad snapshot"
else
    ok "assert_counts: mismatch fails and deletes the snapshot"
fi
echo placeholder > "$WORK/victim2.db"
if assert_counts 5 "" tenants "$WORK/victim2.db" 2>/dev/null; then
    bad "assert_counts: non-numeric count should fail"
else
    ok "assert_counts: unreadable/non-numeric count fails"
fi

# 4. Regression guard on the container fallback flags — restoring :ro or
#    dropping -u 0 turns these red without needing Docker.
DO_BACKUP="$(declare -f do_backup)"
# shellcheck disable=SC2016  # literal source text, no expansion intended
if grep -q -- '-v "\$VOLUME:/data:ro"' backup.sh; then
    bad "container backup must NOT mount the data volume read-only (:ro)"
else
    ok "container backup mounts the data volume read-write"
fi
if printf '%s' "$DO_BACKUP" | grep -q -- '-u 0'; then
    ok "container backup runs as root (-u 0)"
else
    bad "container backup must run as root (-u 0)"
fi

# 5. Authoritative end-to-end through backup.sh's real container path (Docker).
#    Skipped (not failed) when Docker / the image / a network pull is unavailable.
if docker info >/dev/null 2>&1; then
    IMG="${SQLITE_IMAGE:-keinos/sqlite3:latest}"
    VOL="lk252_backup_test"
    setup_ok=1
    docker volume rm "$VOL" >/dev/null 2>&1 || true
    docker volume create "$VOL" >/dev/null 2>&1 || setup_ok=0
    make_wal_db "$WORK/vol"
    docker run --rm -u 0 -v "$VOL:/data" -v "$WORK/vol:/src" "$IMG" \
        cp /src/t.db /src/t.db-wal /data/ >/dev/null 2>&1 || setup_ok=0
    if [ "$setup_ok" = "1" ]; then
        OUTDIR="$WORK/cbackup"; mkdir -p "$OUTDIR"
        if BACKUP_USE_CONTAINER=1 VOLUME="$VOL" BACKUP_DIR="$OUTDIR" DB_NAME=t.db \
               CORE_TABLE=tenants SQLITE_IMAGE="$IMG" ./backup.sh >/dev/null 2>&1; then
            CSNAP="$(find "$OUTDIR" -name 't-*.db' | head -1)"
            CNT="$(sqlite3 "$CSNAP" 'SELECT count(*) FROM tenants;' 2>/dev/null || echo error)"
            if [ "$CNT" = "5" ]; then
                ok "container path: backup.sh captures all 5 WAL rows"
            else
                bad "container path: snapshot has $CNT rows, expected 5"
            fi
        else
            bad "container path: backup.sh exited non-zero (WAL not captured / verify failed)"
        fi
    else
        echo "  SKIP  container path: could not provision Docker fixture"
    fi
    docker volume rm "$VOL" >/dev/null 2>&1 || true
else
    echo "  SKIP  container path: Docker unavailable"
fi

echo ""
echo "Results: $PASS passed, $FAIL failed"
[ "$FAIL" -eq 0 ] || exit 1
