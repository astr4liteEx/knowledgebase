#!/usr/bin/env bash
# e2e.sh runs a real kb-server and the real kb client against a temporary data
# directory and client home: init, serve, login, sync, propose, check (with
# policy checks deliberately disabled), approve, sync, read online and
# offline, a watched sync, and completion. It is called by scripts/check.sh
# and can be run alone. It never prints the token.
#
#   scripts/e2e.sh
#   KB_BIN=/path/to/kb KB_SERVER_BIN=/path/to/kb-server scripts/e2e.sh
set -euo pipefail
cd "$(dirname "$0")/.."

tmp=$(mktemp -d)
server_pid=
watch_pid=
cleanup() {
	if [ -n "$watch_pid" ]; then
		kill "$watch_pid" 2>/dev/null || true
		wait "$watch_pid" 2>/dev/null || true
	fi
	if [ -n "$server_pid" ]; then
		kill "$server_pid" 2>/dev/null || true
		wait "$server_pid" 2>/dev/null || true
	fi
	rm -rf "$tmp"
}
trap cleanup EXIT

kb=${KB_BIN:-}
server=${KB_SERVER_BIN:-}
if [ -z "$kb" ] || [ -z "$server" ]; then
	CGO_ENABLED=0 go build -trimpath -o "$tmp/kb" ./cmd/kb
	CGO_ENABLED=0 go build -trimpath -o "$tmp/kb-server" ./cmd/kb-server
	kb=$tmp/kb
	server=$tmp/kb-server
fi

data=$tmp/data
home=$tmp/home
mkdir -p "$home/.config/kb" "$home/.local/share"
token=$("$server" init --data "$data" --admin-name admin 2>"$tmp/init.err")
printf '%s\n' "$token" >"$tmp/token"
unset token
chmod 600 "$tmp/token"

port=$(python3 - <<'PY'
import socket
s = socket.socket()
s.bind(("127.0.0.1", 0))
print(s.getsockname()[1])
s.close()
PY
)
url="http://127.0.0.1:$port"
KB_CHECKS_DISABLED=1 "$server" serve --data "$data" --listen "127.0.0.1:$port" \
	--base-url "$url" >"$tmp/server.log" 2>&1 &
server_pid=$!
for _ in $(seq 1 100); do
	curl -fsS "$url/healthz" >/dev/null 2>&1 && break
	sleep 0.1
done
curl -fsS "$url/healthz" >/dev/null || {
	echo "e2e: the server did not start:" >&2
	cat "$tmp/server.log" >&2
	exit 1
}

kbenv=(env HOME="$home" XDG_CONFIG_HOME="$home/.config" XDG_DATA_HOME="$home/.local/share")
"${kbenv[@]}" "$kb" server login --url "$url" --token-file "$tmp/token" >/dev/null
"${kbenv[@]}" "$kb" sync --quiet

change=$("${kbenv[@]}" "$kb" entry add --type note --title "E2E note" \
	--field body="A note written by the end-to-end test." --wait)
id=$(jq -r .id <<<"$change")
[ "$(jq -r .status <<<"$change")" = ready ] || {
	echo "e2e: the proposal is $(jq -r .status <<<"$change")" >&2
	exit 1
}
[ "$(jq -r '.checks[0].status' <<<"$change")" = skipped ] || {
	echo "e2e: checks were not reported as disabled" >&2
	exit 1
}

"${kbenv[@]}" "$kb" change approve "$id" --note "e2e" >/dev/null
"${kbenv[@]}" "$kb" sync --quiet
entry=$("${kbenv[@]}" "$kb" entry get e2e-note)
[ "$(jq -r .status <<<"$entry")" = published ] || {
	echo "e2e: the entry is not published" >&2
	exit 1
}
"${kbenv[@]}" "$kb" --offline entry get e2e-note >/dev/null

# A watched sync picks up a change approved after it started, without another
# kb sync, and a TERM ends it with exit 0 and valid kb-sync records.
"${kbenv[@]}" "$kb" sync --watch >"$tmp/watch.jsonl" 2>"$tmp/watch.err" &
watch_pid=$!
change=$("${kbenv[@]}" "$kb" entry add --type note --title "E2E watched" \
	--field body="A note the watcher syncs." --wait)
"${kbenv[@]}" "$kb" change approve "$(jq -r .id <<<"$change")" --note "e2e watch" >/dev/null
for _ in $(seq 1 100); do
	"${kbenv[@]}" "$kb" --offline entry get e2e-watched >/dev/null 2>&1 && break
	sleep 0.1
done
"${kbenv[@]}" "$kb" --offline entry get e2e-watched >/dev/null 2>&1 || {
	echo "e2e: kb sync --watch did not sync the approved note:" >&2
	cat "$tmp/watch.err" >&2
	exit 1
}
kill -TERM "$watch_pid"
status=0
wait "$watch_pid" || status=$?
watch_pid=
[ "$status" = 0 ] || {
	echo "e2e: kb sync --watch exited $status after TERM:" >&2
	cat "$tmp/watch.err" >&2
	exit 1
}
jq -e -s 'length >= 2 and all(.[]; .kind == "kb-sync")' "$tmp/watch.jsonl" >/dev/null || {
	echo "e2e: kb sync --watch printed:" >&2
	cat "$tmp/watch.jsonl" >&2
	exit 1
}

info=$(curl -fsS "$url/api/v1/info")
[ "$(jq -r '.capabilities | index("checks-disabled")' <<<"$info")" != null ] || {
	echo "e2e: /info does not report disabled checks" >&2
	exit 1
}

"$kb" completion bash | bash -n
if "${kbenv[@]}" "$kb" help --json | grep -q '"name":"completion"'; then
	:
else
	echo "e2e: help does not list completion" >&2
	exit 1
fi

echo "e2e: login, sync, propose, approve, read online and offline, and a watched sync passed"
