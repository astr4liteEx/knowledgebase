#!/usr/bin/env bash
# Install with chainkit's shared implementation. knowledgebase's --prefix,
# --client-only, --server-only and --report-tui options stay as documented.
set -euo pipefail
root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)
chainkit=${CHAINKIT_DIR:-"$root/../chainkit"}
exec "$chainkit/scripts/install.sh" --root "$root" "$@"
