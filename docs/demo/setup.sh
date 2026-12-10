#!/usr/bin/env bash
# setup.sh builds the scratch server and client homes the README demo tapes
# record against, in /tmp/knowledgebase-demo. It wipes that folder first and stops a
# previous demo server, so every recording starts the same. Run it from
# anywhere before each `vhs docs/demo/<name>.tape`. Needs go and jq; prosecheck
# is optional and only changes whether policy checks run.
#
# The data is invented: the seed entries, documentation addresses and
# example.test names. Nothing outside /tmp/knowledgebase-demo is touched.
set -euo pipefail
cd "$(dirname "$0")/../.."

demo=/tmp/knowledgebase-demo
if [ -f "$demo/server.pid" ]; then
	kill "$(cat "$demo/server.pid")" 2>/dev/null || true
	rm -f "$demo/server.pid"
fi
rm -rf "$demo"
mkdir -p "$demo/bin" "$demo/admin" "$demo/client" "$demo/work"
cp docs/demo/nessus-results.jsonl "$demo/work/"

version=0.1.0-demo
CGO_ENABLED=0 go build -trimpath \
	-ldflags "-s -w -X github.com/astr4liteEx/knowledgebase/internal/version.Value=$version" \
	-o "$demo/bin/knowledgebase" ./cmd/knowledgebase
CGO_ENABLED=0 go build -trimpath \
	-ldflags "-s -w -X github.com/astr4liteEx/knowledgebase/internal/version.Value=$version" \
	-o "$demo/bin/knowledgebase-server" ./cmd/knowledgebase-server

umask 077
admin=$("$demo/bin/knowledgebase-server" init --data "$demo/data" --admin-name admin --demo 2>"$demo/init.log")
printf '%s\n' "$admin" >"$demo/admin.token"
unset admin
client=$("$demo/bin/knowledgebase-server" token create --data "$demo/data" --name analyst --role client)
printf '%s\n' "$client" >"$demo/client.token"
unset client

port=18090
url="http://127.0.0.1:$port"
checks_env=()
if command -v prosecheck >/dev/null 2>&1; then
	if [ -z "${PROSECHECK_BACKENDS:-}" ]; then
		mkdir -p "$demo/backends"
		for dir in "${XDG_DATA_HOME:-$HOME/.local/share}"/prosecheck/backends/*/; do
			[ -d "$dir" ] || continue
			name=$(basename "$dir" | sed -E 's/-[0-9].*$//')
			[ -e "$demo/backends/$name" ] || ln -s "$dir$name" "$demo/backends/$name"
		done
		if [ -n "$(ls -A "$demo/backends" 2>/dev/null)" ]; then
			export PROSECHECK_BACKENDS="$demo/backends"
		fi
	fi
fi
if [ ! -d "${PROSECHECK_BACKENDS:-/nonexistent}" ]; then
	checks_env=(env KNOWLEDGEBASE_CHECKS_DISABLED=1)
	printf 'setup: prosecheck backends are not available; the demo server runs with checks disabled\n' >&2
fi
"${checks_env[@]}" "$demo/bin/knowledgebase-server" serve --data "$demo/data" --listen "127.0.0.1:$port" \
	--base-url "$url" >"$demo/server.log" 2>&1 &
echo $! >"$demo/server.pid"
for _ in $(seq 1 100); do
	curl -fsS "$url/healthz" >/dev/null 2>&1 && break
	sleep 0.1
done
curl -fsS "$url/healthz" >/dev/null || {
	echo "setup: the demo server did not start; see $demo/server.log" >&2
	exit 1
}

for role in admin client; do
	home="$demo/$role"
	mkdir -p "$home/.config/knowledgebase" "$home/.local/share"
	cat >"$demo/$role.env" <<ENV
export HOME=$home
export XDG_CONFIG_HOME=$home/.config
export XDG_DATA_HOME=$home/.local/share
export PATH=$demo/bin:/usr/local/bin:/usr/bin:/bin
export PS1='\$ '
ENV
	env HOME="$home" XDG_CONFIG_HOME="$home/.config" XDG_DATA_HOME="$home/.local/share" \
		"$demo/bin/knowledgebase" server login --url "$url" --token-file "$demo/$role.token" >/dev/null
	env HOME="$home" XDG_CONFIG_HOME="$home/.config" XDG_DATA_HOME="$home/.local/share" \
		"$demo/bin/knowledgebase" sync --quiet
done

# One ready proposal waits for the admin tape. The client made it; the admin
# reviews it. Checks are real when prosecheck is installed.
env HOME="$demo/client" XDG_CONFIG_HOME="$demo/client/.config" XDG_DATA_HOME="$demo/client/.local/share" \
	"$demo/bin/knowledgebase" entry set --wait --message "Clarify the branch command" \
	git-branch-show content.description "Print the checked-out branch." >"$demo/proposal.json"
jq -r .id "$demo/proposal.json" >"$demo/proposal.id"

echo "demo ready at $url; data, tokens and client homes are in $demo"
