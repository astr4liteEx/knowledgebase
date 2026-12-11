#!/usr/bin/env bash
# Build the Linux amd64 and arm64 archives of the one local binary through
# chainkit's shared implementation. Replacements are refused; use a fresh
# --output directory.
set -euo pipefail
root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)
chainkit=${CHAINKIT_DIR:-"$root/../chainkit"}
exec "$chainkit/scripts/release.sh" --root "$root" "$@"
