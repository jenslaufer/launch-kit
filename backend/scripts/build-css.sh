#!/bin/sh
# Builds the hosted auth page stylesheet with the pinned Tailwind standalone CLI.
#   scripts/build-css.sh          write iam/static/auth.css
#   scripts/build-css.sh --check  fail if the committed iam/static/auth.css is stale
# Run from anywhere; paths resolve relative to backend/.
set -eu

TAILWIND_VERSION=v4.2.1
# Alpine (Docker build) needs the musl build; glibc hosts the plain one.
if [ -e /lib/ld-musl-x86_64.so.1 ]; then
	ASSET=tailwindcss-linux-x64-musl
	TAILWIND_SHA256=503b54a19983361403f25d3a9d8f5c3821a1c03dd8225eed39325d7943b40dbe
else
	ASSET=tailwindcss-linux-x64
	TAILWIND_SHA256=39e8d4e24b3c83b0a6e69e100a972fbc75d5fef8dce47b3ddac3cf92dea81fe3
fi

cd "$(dirname "$0")/.."
BIN=.bin/$ASSET-$TAILWIND_VERSION
if [ ! -x "$BIN" ]; then
	mkdir -p .bin
	wget -qO "$BIN.tmp" "https://github.com/tailwindlabs/tailwindcss/releases/download/$TAILWIND_VERSION/$ASSET"
	echo "$TAILWIND_SHA256  $BIN.tmp" | sha256sum -c - >/dev/null
	chmod +x "$BIN.tmp"
	mv "$BIN.tmp" "$BIN"
fi

OUT=iam/static/auth.css
if [ "${1:-}" = "--check" ]; then
	TMP=$(mktemp)
	"$BIN" --input iam/styles/auth.css --output "$TMP" --minify 2>/dev/null
	if ! cmp -s "$TMP" "$OUT"; then
		echo "auth.css is stale: run backend/scripts/build-css.sh" >&2
		exit 1
	fi
	rm -f "$TMP"
else
	"$BIN" --input iam/styles/auth.css --output "$OUT" --minify
fi
