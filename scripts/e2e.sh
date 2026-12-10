#!/usr/bin/env bash
# e2e.sh runs a real knowledgebase-server and the real knowledgebase client against a temporary data
# directory and client home: init, serve, login, sync, propose, check (with
# policy checks deliberately disabled), approve, sync, read online and
# offline, a watched sync, knowledgebase mcp on real pipes, a backup/restore drill with
# a second live server, and completion. It is called by scripts/check.sh and
# can be run alone. It never prints the token.
#
#   scripts/e2e.sh
#   KNOWLEDGEBASE_BIN=/path/to/knowledgebase KNOWLEDGEBASE_SERVER_BIN=/path/to/knowledgebase-server scripts/e2e.sh
set -euo pipefail
cd "$(dirname "$0")/.."

tmp=$(mktemp -d)
server_pid=
restored_pid=
watch_pid=
cleanup() {
	if [ -n "$restored_pid" ]; then
		kill "$restored_pid" 2>/dev/null || true
		wait "$restored_pid" 2>/dev/null || true
	fi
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

knowledgebase=${KNOWLEDGEBASE_BIN:-}
server=${KNOWLEDGEBASE_SERVER_BIN:-}
if [ -z "$knowledgebase" ] || [ -z "$server" ]; then
	CGO_ENABLED=0 go build -trimpath -o "$tmp/knowledgebase" ./cmd/knowledgebase
	CGO_ENABLED=0 go build -trimpath -o "$tmp/knowledgebase-server" ./cmd/knowledgebase-server
	knowledgebase=$tmp/knowledgebase
	server=$tmp/knowledgebase-server
fi

data=$tmp/data
home=$tmp/home
mkdir -p "$home/.config/knowledgebase" "$home/.local/share" "$tmp/server-home"
: >"$tmp/server.yaml"
serverenv=(env -i PATH="$PATH" HOME="$tmp/server-home" TMPDIR="$tmp" KNOWLEDGEBASE_CHECKS_DISABLED=1)
token=$("${serverenv[@]}" "$server" init --config "$tmp/server.yaml" --data "$data" --admin-name admin 2>"$tmp/init.err")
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
"${serverenv[@]}" "$server" serve --config "$tmp/server.yaml" --data "$data" --listen "127.0.0.1:$port" \
	--base-url "$url" >"$tmp/server.log" 2>&1 &
server_pid=$!
for _ in $(seq 1 100); do
	curl -q --noproxy '*' -fsS "$url/healthz" >/dev/null 2>&1 && break
	sleep 0.1
done
curl -q --noproxy '*' -fsS "$url/healthz" >/dev/null || {
	echo "e2e: the server did not start:" >&2
	cat "$tmp/server.log" >&2
	exit 1
}

kbenv=(env -i PATH="$PATH" HOME="$home" XDG_CONFIG_HOME="$home/.config" XDG_DATA_HOME="$home/.local/share" TMPDIR="$tmp")
"${kbenv[@]}" "$knowledgebase" server login --url "$url" --token-file "$tmp/token" >/dev/null
"${kbenv[@]}" "$knowledgebase" sync --quiet

change=$("${kbenv[@]}" "$knowledgebase" entry add --type note --title "E2E note" \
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

"${kbenv[@]}" "$knowledgebase" change approve "$id" --note "e2e" >/dev/null
"${kbenv[@]}" "$knowledgebase" sync --quiet
entry=$("${kbenv[@]}" "$knowledgebase" entry get e2e-note)
[ "$(jq -r .status <<<"$entry")" = published ] || {
	echo "e2e: the entry is not published" >&2
	exit 1
}
"${kbenv[@]}" "$knowledgebase" --offline entry get e2e-note >/dev/null

# A watched sync picks up a change approved after it started, without another
# knowledgebase sync, and a TERM ends it with exit 0 and valid kb-sync records.
"${kbenv[@]}" "$knowledgebase" sync --watch >"$tmp/watch.jsonl" 2>"$tmp/watch.err" &
watch_pid=$!
change=$("${kbenv[@]}" "$knowledgebase" entry add --type note --title "E2E watched" \
	--field body="A note the watcher syncs." --wait)
"${kbenv[@]}" "$knowledgebase" change approve "$(jq -r .id <<<"$change")" --note "e2e watch" >/dev/null
for _ in $(seq 1 100); do
	"${kbenv[@]}" "$knowledgebase" --offline entry get e2e-watched >/dev/null 2>&1 && break
	sleep 0.1
done
"${kbenv[@]}" "$knowledgebase" --offline entry get e2e-watched >/dev/null 2>&1 || {
	echo "e2e: knowledgebase sync --watch did not sync the approved note:" >&2
	cat "$tmp/watch.err" >&2
	exit 1
}
kill -TERM "$watch_pid"
status=0
wait "$watch_pid" || status=$?
watch_pid=
[ "$status" = 0 ] || {
	echo "e2e: knowledgebase sync --watch exited $status after TERM:" >&2
	cat "$tmp/watch.err" >&2
	exit 1
}
jq -e -s 'length >= 2 and all(.[]; .kind == "kb-sync")' "$tmp/watch.jsonl" >/dev/null || {
	echo "e2e: knowledgebase sync --watch printed:" >&2
	cat "$tmp/watch.jsonl" >&2
	exit 1
}

info=$(curl -q --noproxy '*' -fsS "$url/api/v1/info")
[ "$(jq -r '.capabilities | index("checks-disabled")' <<<"$info")" != null ] || {
	echo "e2e: /info does not report disabled checks" >&2
	exit 1
}

# Lifecycle lookups send queries to a third party, so a server that was not
# told to do so refuses them. The lookups themselves are tested against a fake
# source; this run never leaves the host.
status=0
"${kbenv[@]}" "$knowledgebase" lifecycle get SW-100 >"$tmp/lifecycle.out" 2>"$tmp/lifecycle.err" || status=$?
if [ "$status" != 3 ] || [ -s "$tmp/lifecycle.out" ] || ! grep -q 'does not offer lifecycle lookups' "$tmp/lifecycle.err"; then
	echo "e2e: knowledgebase lifecycle get on a server with lookups off exited $status:" >&2
	cat "$tmp/lifecycle.err" >&2
	exit 1
fi

# knowledgebase mcp on real pipes, as an MCP client starts it: initialize, list the
# tools, read an entry and propose one. Every stdout line is a JSON-RPC
# message, and the end of stdin ends it with exit 0. The proposal is marked
# agent-assisted, so not even the admin token can approve it.
mcp_change=$("${kbenv[@]}" python3 -I - "$knowledgebase" "$tmp/mcp.err" <<'PY'
import json, subprocess, sys

knowledgebase, err = sys.argv[1], sys.argv[2]
proc = subprocess.Popen([knowledgebase, "mcp", "--enable-proposals"], stdin=subprocess.PIPE,
                        stdout=subprocess.PIPE, stderr=open(err, "w"), text=True)

def send(msg):
    proc.stdin.write(json.dumps(msg) + "\n")
    proc.stdin.flush()

def answer(id):
    while True:
        line = proc.stdout.readline()
        if not line:
            sys.exit(f"e2e: knowledgebase mcp ended before answering request {id}")
        msg = json.loads(line)
        if msg.get("jsonrpc") != "2.0":
            sys.exit(f"e2e: knowledgebase mcp wrote a line that is not JSON-RPC: {line[:80]!r}")
        if msg.get("id") == id:
            return msg

def call(id, name, arguments):
    send({"jsonrpc": "2.0", "id": id, "method": "tools/call",
          "params": {"name": name, "arguments": arguments}})
    result = answer(id)["result"]
    if result.get("isError"):
        sys.exit(f"e2e: knowledgebase mcp {name} failed: {result['content'][0]['text'][:200]}")
    return result["structuredContent"]

send({"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {
    "protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "e2e", "version": "0"}}})
answer(1)
send({"jsonrpc": "2.0", "method": "notifications/initialized"})
send({"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
tools = {tool["name"] for tool in answer(2)["result"]["tools"]}
if "propose_new_entry" not in tools or any("approve" in name or "force" in name for name in tools):
    sys.exit(f"e2e: knowledgebase mcp offers {sorted(tools)}")
entries = call(3, "get_entries", {"entries": ["e2e-note"]})["entries"]
if [entry["slug"] for entry in entries] != ["e2e-note"]:
    sys.exit(f"e2e: knowledgebase mcp read {entries}")
proposal = call(4, "propose_new_entry", {"type": "note", "title": "E2E agent note",
                                         "content": {"body": "Proposed through knowledgebase mcp."}})
if proposal["assistance"]["source"] != "agent":
    sys.exit(f"e2e: the proposal is not marked: {proposal}")
proc.stdin.close()
code = proc.wait(timeout=10)
if proc.stdout.read().strip():
    sys.exit("e2e: knowledgebase mcp wrote after the end of stdin")
if code != 0:
    sys.exit(f"e2e: knowledgebase mcp exited {code}")
print(proposal["change_id"])
PY
)
if grep -q -F -f "$tmp/token" "$tmp/mcp.err"; then
	echo "e2e: knowledgebase mcp printed the token" >&2
	exit 1
fi
grep -q 'knowledgebase: mcp: serving .* with proposals for human review' "$tmp/mcp.err" || {
	echo "e2e: knowledgebase mcp stderr:" >&2
	cat "$tmp/mcp.err" >&2
	exit 1
}
status=0
"${kbenv[@]}" "$knowledgebase" change approve "$mcp_change" --note "e2e" >/dev/null 2>&1 || status=$?
[ "$status" = 1 ] || {
	echo "e2e: approving the agent-assisted change with a token: exit $status, want 1" >&2
	exit 1
}
[ "$("${kbenv[@]}" "$knowledgebase" change get "$mcp_change" | jq -r .assistance.source)" = agent ] || {
	echo "e2e: the MCP proposal is not agent-assisted" >&2
	exit 1
}

# Restore the latest backup into a fresh data directory while the source
# server stays up. Compare the whole invented published dataset, definitions,
# changelog tail and server counts before changing the restored instance.
backup=$("${serverenv[@]}" "$server" backup now --config "$tmp/server.yaml" --data "$data" --dir "$tmp/backups" 2>"$tmp/backup.err")
"${serverenv[@]}" "$server" backup verify --config "$tmp/server.yaml" --data "$data" --dir "$tmp/backups" "$(basename "$backup")" >/dev/null
restored=$tmp/restored
"${serverenv[@]}" "$server" restore --config "$tmp/server.yaml" --from "$backup" --data "$restored" >"$tmp/restore.out" 2>"$tmp/restore.err"
port2=$(python3 - <<'PY'
import socket
s = socket.socket()
s.bind(("127.0.0.1", 0))
print(s.getsockname()[1])
s.close()
PY
)
url2="http://127.0.0.1:$port2"
"${serverenv[@]}" "$server" serve --config "$tmp/server.yaml" --data "$restored" --listen "127.0.0.1:$port2" \
	--base-url "$url2" >"$tmp/restored.log" 2>&1 &
restored_pid=$!
for _ in $(seq 1 100); do
	curl -q --noproxy '*' -fsS "$url2/readyz" >/dev/null 2>&1 && break
	sleep 0.1
done
curl -q --noproxy '*' -fsS "$url/readyz" >/dev/null || { echo "e2e: source server stopped during restore" >&2; exit 1; }
curl -q --noproxy '*' -fsS "$url2/readyz" >/dev/null || { echo "e2e: restored server did not start" >&2; exit 1; }
restored_home="$tmp/restored-home"
mkdir -p "$restored_home/.config/knowledgebase" "$restored_home/.local/share"
restoredenv=(env -i PATH="$PATH" HOME="$restored_home" XDG_CONFIG_HOME="$restored_home/.config" XDG_DATA_HOME="$restored_home/.local/share" TMPDIR="$tmp")
"${restoredenv[@]}" "$knowledgebase" server login --url "$url2" --token-file "$tmp/token" >/dev/null
"${serverenv[@]}" "$server" verify --config "$tmp/server.yaml" --data "$data" >"$tmp/source-counts"
"${serverenv[@]}" "$server" verify --config "$tmp/server.yaml" --data "$restored" >"$tmp/restored-counts"
cmp -s "$tmp/source-counts" "$tmp/restored-counts" || { echo "e2e: restored counts or cursor differ" >&2; exit 1; }
printf 'e2e: restore comparison: %s\n' "$(<"$tmp/source-counts")"
for kind in types keys entries log; do
	case $kind in
	types) args=(type get) ;;
	keys) args=(key get) ;;
	entries) args=(entry get --published-only) ;;
	log) args=(log --limit 20) ;;
	esac
	"${kbenv[@]}" "$knowledgebase" "${args[@]}" >"$tmp/source-$kind"
	"${restoredenv[@]}" "$knowledgebase" "${args[@]}" >"$tmp/restored-$kind"
	cmp -s "$tmp/source-$kind" "$tmp/restored-$kind" || { echo "e2e: restored $kind differ" >&2; exit 1; }
done
"${restoredenv[@]}" "$knowledgebase" sync --quiet
"${restoredenv[@]}" "$knowledgebase" --offline entry get e2e-note >/dev/null
restore_change=$("${restoredenv[@]}" "$knowledgebase" entry add --type note --title "Restore drill note" \
	--field body="A note written to the restored server." --wait)
"${restoredenv[@]}" "$knowledgebase" change approve "$(jq -r .id <<<"$restore_change")" --note "restore drill" >/dev/null
"${restoredenv[@]}" "$knowledgebase" sync --quiet
"${restoredenv[@]}" "$knowledgebase" --offline entry get restore-drill-note >/dev/null
status=0
"${kbenv[@]}" "$knowledgebase" entry get restore-drill-note >"$tmp/source-missing" 2>"$tmp/source-missing.err" || status=$?
if [ "$status" != 1 ] || ! jq -e 'select(.kind == "problem" and .rule == "exists")' "$tmp/source-missing" >/dev/null; then
	echo "e2e: source did not report the restored-only note as missing" >&2
	exit 1
fi
echo "e2e: backup/restore counts, definitions, entries, changelog and restored client flow passed"

"$knowledgebase" completion bash | bash -n
if "${kbenv[@]}" "$knowledgebase" help --json | grep -q '"name":"completion"'; then
	:
else
	echo "e2e: help does not list completion" >&2
	exit 1
fi

echo "e2e: login, sync, propose, approve, read online and offline, a watched sync and knowledgebase mcp passed"
