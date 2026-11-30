#!/usr/bin/env bash
# install.sh installs kb, kb-server and the starter kb-stats extension into
# <prefix>/bin (default ~/.local/bin, or $PREFIX). From a release archive it
# installs the shipped bin/; from a source tree it builds both binaries with a
# git describe version. kb-stats needs bash and jq 1.7 at run time.
#
#   scripts/install.sh --prefix ~/.local
#   PREFIX=/opt/kb ./install.sh
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
prefix=${PREFIX:-$HOME/.local}

usage() {
	cat <<'EOF'
Install kb and kb-server

Usage: install.sh [--prefix <dir>]

Installs to <dir>/bin, or $PREFIX/bin, or ~/.local/bin. From a release
archive the prebuilt binaries and kb-stats are copied; from a source tree
they are built static with a git describe version. Prints a note when
kb-stats cannot run because jq 1.7 is missing.
EOF
}

while (($#)); do
	case $1 in
	--prefix)
		prefix=${2:?--prefix needs a directory}
		shift 2
		;;
	--prefix=*)
		prefix=${1#*=}
		shift
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		echo "install.sh: unknown argument $1 (see --help)" >&2
		exit 2
		;;
	esac
done

bindir="$prefix/bin"
mkdir -p "$bindir"

if [ -x "$here/bin/kb" ] && [ -x "$here/bin/kb-server" ]; then
	install -m 0755 "$here/bin/kb" "$here/bin/kb-server" "$bindir/"
	if [ -x "$here/bin/kb-stats" ]; then
		install -m 0755 "$here/bin/kb-stats" "$bindir/kb-stats"
	fi
	version=$("$bindir/kb" version | head -n 1 | awk '{print $2}')
	echo "installed $version to $bindir (from the release archive)"
else
	root=$here
	if [ -f "$here/../go.mod" ]; then
		root=$(cd "$here/.." && pwd)
	fi
	[ -f "$root/go.mod" ] || {
		echo "install.sh: no bin/ here and no source tree above $here" >&2
		exit 1
	}
	version=$(git -C "$root" describe --tags --always --dirty --match 'v*' 2>/dev/null || echo 0.0.0-dev)
	version=${version#v}
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	CGO_ENABLED=0 go -C "$root" build -trimpath \
		-ldflags "-s -w -X github.com/astr4liteEx/kb/internal/version.Value=$version" \
		-o "$tmp/kb" ./cmd/kb
	CGO_ENABLED=0 go -C "$root" build -trimpath \
		-ldflags "-s -w -X github.com/astr4liteEx/kb/internal/version.Value=$version" \
		-o "$tmp/kb-server" ./cmd/kb-server
	install -m 0755 "$tmp/kb" "$tmp/kb-server" "$bindir/"
	if [ -x "$root/extensions/kb-stats" ]; then
		sed "s/^VERSION=0.0.0-dev /VERSION=$version /" "$root/extensions/kb-stats" >"$tmp/kb-stats"
		install -m 0755 "$tmp/kb-stats" "$bindir/kb-stats"
	fi
	echo "built and installed kb $version to $bindir"
fi

# The schema and seed files are reference material for type authoring; the
# binaries embed the seed they need. Install them when the archive has them.
if [ -d "$here/schema" ] && [ -d "$here/seed" ]; then
	mkdir -p "$prefix/share/kb"
	cp -R "$here/schema" "$here/seed" "$prefix/share/kb/"
fi

if [ -x "$bindir/kb-stats" ]; then
	if ! command -v jq >/dev/null 2>&1; then
		echo "note: kb-stats needs jq 1.7 or later, and no jq is on PATH" >&2
	else
		jq_version=$(jq --version 2>/dev/null)
		case ${jq_version#jq-} in
		1.7* | 1.[89]* | [2-9].*) ;;
		*) echo "note: kb-stats needs jq 1.7 or later, and this is $jq_version" >&2 ;;
		esac
	fi
fi

case ":$PATH:" in
*":$bindir:"*) ;;
*) echo "note: $bindir is not on your PATH" >&2 ;;
esac
