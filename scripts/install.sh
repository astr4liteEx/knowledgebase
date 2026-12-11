#!/usr/bin/env bash
# Install the one local knowledgebase binary and the optional stats extension
# with chainkit's shared implementation. --prefix and --report-tui stay as
# documented.
set -euo pipefail
root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)
chainkit=${CHAINKIT_DIR:-"$root/../chainkit"}
exec "$chainkit/scripts/install.sh" --root "$root" "$@"
