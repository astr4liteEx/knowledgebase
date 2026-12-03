#!/usr/bin/env bash
# install.sh installs kb, kb-server and the starter kb-stats extension into
# <prefix>/bin (default ~/.local/bin, or $PREFIX). From a release archive it
# installs the shipped bin/; from a source tree it builds the requested
# binaries with a git describe version. kb-stats needs bash and jq 1.7.
#
#   scripts/install.sh --client-only --rpt-tui
#   PREFIX=/opt/kb ./install.sh --server-only
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
prefix=${PREFIX:-$HOME/.local}

usage() {
	cat <<'EOF'
Install kb and kb-server

Usage: install.sh [--prefix <dir>] [--client-only | --server-only] [--rpt-tui]

Installs to <dir>/bin, or $PREFIX/bin, or ~/.local/bin. From a release
archive the prebuilt binaries and kb-stats are copied; from a source tree
they are built static with a git describe version. Prints a note when
kb-stats cannot run because jq 1.7 is missing.
By default both binaries are installed. --client-only installs kb and
kb-stats; --server-only installs kb-server. The other binary is left alone.
--rpt-tui also installs the kb chains in rpt-tui's chains.d and needs the
client; an existing different chains file is never overwritten.
EOF
}

rpt_tui=0
mode=both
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
	--rpt-tui)
		rpt_tui=1
		shift
		;;
	--client-only)
		if [ "$mode" = server ]; then
			echo "install.sh: --client-only and --server-only cannot be combined" >&2
			exit 2
		fi
		mode=client
		shift
		;;
	--server-only)
		if [ "$mode" = client ]; then
			echo "install.sh: --client-only and --server-only cannot be combined" >&2
			exit 2
		fi
		mode=server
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

want_client=1
want_server=1
case $mode in
client) want_server=0; components=kb ;;
server) want_client=0; components=kb-server ;;
*) components="kb and kb-server" ;;
esac
if ((rpt_tui && !want_client)); then
	echo "install.sh: --rpt-tui needs the client; omit --server-only" >&2
	exit 2
fi

bindir="$prefix/bin"
mkdir -p "$bindir"

if [ -d "$here/bin" ]; then
	chains="$here/integrations/rpt-tui/kb.yaml"
	binaries=()
	if ((want_client)); then
		[ -x "$here/bin/kb" ] || { echo "install.sh: missing executable bin/kb" >&2; exit 1; }
		binaries+=("$here/bin/kb")
	fi
	if ((want_server)); then
		[ -x "$here/bin/kb-server" ] || { echo "install.sh: missing executable bin/kb-server" >&2; exit 1; }
		binaries+=("$here/bin/kb-server")
	fi
	install -m 0755 "${binaries[@]}" "$bindir/"
	if ((want_client)) && [ -x "$here/bin/kb-stats" ]; then
		install -m 0755 "$here/bin/kb-stats" "$bindir/kb-stats"
	fi
	version_binary=kb
	if ((!want_client)); then version_binary=kb-server; fi
	version=$("$bindir/$version_binary" version | head -n 1 | awk '{print $2}')
	echo "installed $components $version to $bindir (from the release archive)"
else
	root=$here
	if [ -f "$here/../go.mod" ]; then
		root=$(cd "$here/.." && pwd)
	fi
	[ -f "$root/go.mod" ] || {
		echo "install.sh: no bin/ here and no source tree above $here" >&2
		exit 1
	}
	chains="$root/integrations/rpt-tui/kb.yaml"
	version=$(git -C "$root" describe --tags --always --dirty --match 'v*' 2>/dev/null || echo 0.0.0-dev)
	version=${version#v}
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	binaries=()
	if ((want_client)); then
		CGO_ENABLED=0 go -C "$root" build -trimpath \
			-ldflags "-s -w -X github.com/astr4liteEx/kb/internal/version.Value=$version" \
			-o "$tmp/kb" ./cmd/kb
		binaries+=("$tmp/kb")
	fi
	if ((want_server)); then
		CGO_ENABLED=0 go -C "$root" build -trimpath \
			-ldflags "-s -w -X github.com/astr4liteEx/kb/internal/version.Value=$version" \
			-o "$tmp/kb-server" ./cmd/kb-server
		binaries+=("$tmp/kb-server")
	fi
	install -m 0755 "${binaries[@]}" "$bindir/"
	if ((want_client)) && [ -x "$root/extensions/kb-stats" ]; then
		sed "s/^VERSION=0.0.0-dev /VERSION=$version /" "$root/extensions/kb-stats" >"$tmp/kb-stats"
		install -m 0755 "$tmp/kb-stats" "$bindir/kb-stats"
	fi
	echo "built and installed $components $version to $bindir"
fi

if ((rpt_tui)); then
	[ -f "$chains" ] || { echo "install.sh: rpt-tui chains not found: $chains" >&2; exit 1; }
	config_home=${XDG_CONFIG_HOME:-$HOME/.config}
	target="$config_home/rpt-tui/chains.d/kb.yaml"
	mkdir -p "$(dirname "$target")"
	if [ -e "$target" ] || [ -L "$target" ]; then
		if [ -L "$target" ] || ! cmp -s "$chains" "$target"; then
			echo "install.sh: $target already exists and differs; left it unchanged" >&2
			exit 1
		fi
		echo "rpt-tui chains already installed at $target"
	else
		# Noclobber also protects a file created after the existence check.
		(set -o noclobber; cat "$chains" >"$target")
		echo "installed rpt-tui chains to $target"
	fi
fi

# The schema and seed files are reference material for type authoring; the
# binaries embed the seed they need. Install them when the archive has them.
if [ -d "$here/schema" ] && [ -d "$here/seed" ]; then
	mkdir -p "$prefix/share/kb"
	cp -R "$here/schema" "$here/seed" "$prefix/share/kb/"
fi

if ((want_client)) && [ -x "$bindir/kb-stats" ]; then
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
