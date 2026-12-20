#!/usr/bin/env bash
#
# Consistent SQLite backup for launch-kit.
#
# Uses `sqlite3 ".backup"` to take a crash-safe snapshot of the live WAL
# database — a plain `cp` of a WAL DB can produce a torn or stale file.
# Output is timestamped; backups older than the retention window are pruned.
# Safe to run unattended from cron.
#
# WAL recovery: `.backup` reads the source DB *and* folds in any frames still
# sitting in the -wal sidecar. To do that SQLite must open the source
# read-write (it rebuilds the -shm shared-memory index). The container
# fallback below therefore mounts the data volume read-write and runs as root
# (-u 0). A read-only mount silently drops the WAL frames — the snapshot then
# misses the most recent writes (observed in the 2026-06-11 deploy). See #252.
#
# After the snapshot we compare a core-table row count between the live DB and
# the snapshot. A mismatch means the WAL was not captured; the backup is
# rejected with a non-zero exit rather than quietly aged in.
#
# Usage:
#   ./backup.sh [OUTPUT_DIR]
#
# Environment:
#   BACKUP_DIR            Destination directory   (default: ./backups, or $1)
#   RETENTION_DAYS        Prune backups older than (default: 14)
#   VOLUME                Docker volume name       (default: deploy_launch-kit-data)
#   DB_NAME               Database file name       (default: launch-kit.db)
#   CORE_TABLE            Table used for the sanity row-count (default: tenants)
#   SQLITE_IMAGE          Image for the container fallback (default: keinos/sqlite3:latest)
#   BACKUP_USE_CONTAINER  Force the container path even if host sqlite3 exists (tests)
#
set -euo pipefail

# --- Pure helpers (host sqlite3); exercised directly by backup_test.sh --------

# wal_backup <src_db> <dest_file>
# Crash-safe snapshot via host sqlite3. `.backup` opens the source read-write,
# so frames still in the -wal sidecar are recovered into the snapshot.
wal_backup() {
    sqlite3 "$1" ".backup '$2'"
}

# host_count <db> <table>  ->  row count (host sqlite3)
host_count() {
    sqlite3 "$1" "SELECT count(*) FROM \"$2\";"
}

# assert_counts <live> <snapshot> <table> <snapshot_file>
# Fail (and delete the snapshot) unless both counts are numeric and equal.
# A mismatch is the signal that the WAL was not captured.
assert_counts() {
    local live="$1" snap="$2" table="$3" out="$4"
    if ! [[ "$live" =~ ^[0-9]+$ ]] || ! [[ "$snap" =~ ^[0-9]+$ ]]; then
        echo "error: could not read '$table' row counts (live='$live' snapshot='$snap')" >&2
        rm -f "$out"
        return 1
    fi
    if [ "$live" != "$snap" ]; then
        echo "error: '$table' row-count mismatch — live=$live snapshot=$snap" >&2
        echo "       the WAL was not captured; snapshot is incomplete and was discarded" >&2
        rm -f "$out"
        return 1
    fi
}

# --- Mode-dispatched operations (host fast path or container fallback) --------

do_backup() {
    case "$MODE" in
        host)      wal_backup "$DB_PATH" "$OUT" ;;
        container) docker run --rm -u 0 \
                       -v "$VOLUME:/data" \
                       -v "$BACKUP_DIR:/backup" \
                       "$SQLITE_IMAGE" \
                       sh -c "umask 077 && sqlite3 '/data/$DB_NAME' \".backup '/backup/$BASENAME'\" \
                              && chown $(id -u):$(id -g) '/backup/$BASENAME'" ;;
    esac
}

count_live() {
    case "$MODE" in
        host)      host_count "$DB_PATH" "$CORE_TABLE" ;;
        container) docker run --rm -u 0 -v "$VOLUME:/data" "$SQLITE_IMAGE" \
                       sqlite3 "/data/$DB_NAME" "SELECT count(*) FROM \"$CORE_TABLE\";" ;;
    esac
}

count_snapshot() {
    case "$MODE" in
        host)      host_count "$OUT" "$CORE_TABLE" ;;
        container) docker run --rm -u 0 -v "$BACKUP_DIR:/backup" "$SQLITE_IMAGE" \
                       sqlite3 "/backup/$BASENAME" "SELECT count(*) FROM \"$CORE_TABLE\";" ;;
    esac
}

integrity_check() {
    case "$MODE" in
        host)      sqlite3 "$OUT" "PRAGMA integrity_check;" ;;
        container) docker run --rm -u 0 -v "$BACKUP_DIR:/backup" "$SQLITE_IMAGE" \
                       sqlite3 "/backup/$BASENAME" "PRAGMA integrity_check;" ;;
    esac
}

main() {
    BACKUP_DIR="${1:-${BACKUP_DIR:-$(cd "$(dirname "$0")" && pwd)/backups}}"
    RETENTION_DAYS="${RETENTION_DAYS:-14}"
    VOLUME="${VOLUME:-deploy_launch-kit-data}"
    DB_NAME="${DB_NAME:-launch-kit.db}"
    CORE_TABLE="${CORE_TABLE:-tenants}"
    SQLITE_IMAGE="${SQLITE_IMAGE:-keinos/sqlite3:latest}"
    BACKUP_USE_CONTAINER="${BACKUP_USE_CONTAINER:-0}"

    # Snapshots hold password hashes and sealed secrets: owner-only files.
    umask 077
    mkdir -p "$BACKUP_DIR"

    local timestamp
    timestamp="$(date +%Y%m%d-%H%M%S)"
    OUT="$BACKUP_DIR/${DB_NAME%.db}-${timestamp}.db"
    BASENAME="$(basename "$OUT")"

    # Resolve the DB path inside the Docker volume.
    local mount
    mount="$(docker volume inspect "$VOLUME" --format '{{ .Mountpoint }}')"
    DB_PATH="$mount/$DB_NAME"

    # Host sqlite3 needs read-write access to the volume's files (root, usually).
    if [ "$BACKUP_USE_CONTAINER" != "1" ] && command -v sqlite3 >/dev/null 2>&1 \
        && [ -r "$DB_PATH" ] && [ -w "$mount" ]; then
        MODE="host"
    else
        MODE="container"
    fi

    echo "Backing up $DB_PATH -> $OUT (mode: $MODE)"
    do_backup

    # Sanity-compare a core-table row count between the live DB and the
    # snapshot. Counts diverge when the WAL was not folded into the snapshot.
    local live snap
    live="$(count_live)"
    snap="$(count_snapshot)"
    if ! assert_counts "$live" "$snap" "$CORE_TABLE" "$OUT"; then
        exit 1
    fi

    # Verify the snapshot is a well-formed SQLite database. integrity_check
    # reports corruption as result rows with exit code 0, so the output — not
    # the exit code — is the signal. A corrupt snapshot must never count as a
    # backup (the prune below would age out the good ones).
    local check
    check="$(integrity_check)"
    if [ "$check" != "ok" ]; then
        echo "error: integrity check FAILED for $OUT:" >&2
        echo "$check" >&2
        rm -f "$OUT"
        exit 1
    fi

    echo "Backup complete: $OUT ($(du -h "$OUT" | cut -f1)) — $CORE_TABLE rows: $snap"

    # Prune snapshots older than the retention window.
    local pruned
    pruned="$(find "$BACKUP_DIR" -maxdepth 1 -name "${DB_NAME%.db}-*.db" -type f -mtime "+${RETENTION_DAYS}" -print -delete | wc -l)"
    echo "Pruned $pruned backup(s) older than ${RETENTION_DAYS} days."
}

# Run only when executed directly; sourcing (tests) just loads the helpers.
if [ "${BASH_SOURCE[0]:-$0}" = "$0" ]; then
    main "$@"
fi
