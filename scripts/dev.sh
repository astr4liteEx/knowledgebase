#!/usr/bin/env bash
# dev.sh builds knowledgebase and knowledgebase-server from this tree, starts a server on temporary
# data with the built-in definitions, logs in as the admin, syncs a temporary
# client home and stays in the foreground. Ctrl-C stops the server and leaves
# the data, token and client home in place for the next run.
#
#   scripts/dev.sh [<data-dir>]
#   KNOWLEDGEBASE_DEV_PORT=18080 scripts/dev.sh /tmp/knowledgebase-dev
#
# The admin token is written to <home>/token, never printed. Use the printed
# HOME to run the client (or paste its environment into another terminal).
set -euo pipefail
cd "$(dirname "$0")/.."

data=${1:-${KNOWLEDGEBASE_DEV_DATA:-$(mktemp -d)}}
port=${KNOWLEDGEBASE_DEV_PORT:-18080}
url="http://127.0.0.1:$port"
home=${KNOWLEDGEBASE_DEV_HOME:-$(mktemp -d)}
token="$home/token"
config="$home/.config/knowledgebase/config.yaml"

version=$(git describe --tags --always --dirty --match 'v*' 2>/dev/null || echo 0.0.0-dev)
version=${version#v}
bindir="$home/bin"
mkdir -p "$bindir" "$home/.config/knowledgebase" "$home/.local/share"
CGO_ENABLED=0 go build -trimpath \
	-ldflags "-s -w -X github.com/astr4liteEx/knowledgebase/internal/version.Value=$version" \
	-o "$bindir/knowledgebase" ./cmd/knowledgebase
CGO_ENABLED=0 go build -trimpath \
	-ldflags "-s -w -X github.com/astr4liteEx/knowledgebase/internal/version.Value=$version" \
	-o "$bindir/knowledgebase-server" ./cmd/knowledgebase-server

checks_env=()
if command -v prosecheck >/dev/null 2>&1; then
	if [ -z "${PROSECHECK_BACKENDS:-}" ]; then
		mkdir -p "$home/backends"
		for dir in "${XDG_DATA_HOME:-$HOME/.local/share}"/prosecheck/backends/*/; do
			[ -d "$dir" ] || continue
			name=$(basename "$dir" | sed -E 's/-[0-9].*$//')
			[ -e "$home/backends/$name" ] || ln -s "$dir$name" "$home/backends/$name"
		done
		if [ -n "$(ls -A "$home/backends" 2>/dev/null)" ]; then
			export PROSECHECK_BACKENDS="$home/backends"
		fi
	fi
fi
if [ ! -d "${PROSECHECK_BACKENDS:-/nonexistent}" ]; then
	checks_env=(env KNOWLEDGEBASE_CHECKS_DISABLED=1)
	echo "dev.sh: prosecheck backends are not available; policy checks are disabled" >&2
fi

out=$("$bindir/knowledgebase-server" init --data "$data" --admin-name admin 2>"$home/init.err")
printf '%s\n' "$out" | head -n 1 >"$token"
chmod 600 "$token"
cat >"$config" <<EOF
server:
  url: $url
  token_file: $token
EOF

"${checks_env[@]}" "$bindir/knowledgebase-server" serve --data "$data" --listen "127.0.0.1:$port" \
	--base-url "$url" >"$home/server.log" 2>&1 &
server_pid=$!
trap 'kill "$server_pid" 2>/dev/null || true; wait "$server_pid" 2>/dev/null || true' EXIT

for _ in $(seq 1 100); do
	curl -fsS "$url/healthz" >/dev/null 2>&1 && break
	sleep 0.1
done
curl -fsS "$url/healthz" >/dev/null || {
	echo "dev.sh: the server did not start; see $home/server.log" >&2
	exit 1
}

kbenv=(env HOME="$home" XDG_CONFIG_HOME="$home/.config" XDG_DATA_HOME="$home/.local/share")
"${kbenv[@]}" "$bindir/knowledgebase" sync --quiet
echo "knowledgebase-server $version is at $url"
echo "data:    $data"
echo "client:  HOME=$home"
echo "config:  $config"
echo "log:     $home/server.log"
echo
"${kbenv[@]}" "$bindir/knowledgebase" status
echo
echo "Run the client in another terminal with:"
echo "  HOME=$home XDG_CONFIG_HOME=$home/.config XDG_DATA_HOME=$home/.local/share $bindir/knowledgebase entry get"
echo
echo "Ctrl-C stops the server; the data directory stays."
wait "$server_pid"
