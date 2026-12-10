#!/usr/bin/env bash
# container-smoke.sh exercises a running compose server: login, read,
# propose, check, approve, sync, an offline read, a backup, and a restore
# into a temporary data directory. It is used by CI after
# `docker compose up -d` and can be run locally the same way.
#
#   KNOWLEDGEBASE_ADMIN_TOKEN=... scripts/container-smoke.sh [--slim]
#
# --slim also checks that the image says policy checks are disabled. The
# token is read from KNOWLEDGEBASE_ADMIN_TOKEN or .env and is never printed.
set -euo pipefail
cd "$(dirname "$0")/.."

slim=0
for arg in "$@"; do
	case $arg in
	--slim) slim=1 ;;
	*) echo "container-smoke.sh: unknown argument $arg" >&2; exit 2 ;;
	esac
done

url=${KNOWLEDGEBASE_URL:-http://127.0.0.1:8080}
service=${KNOWLEDGEBASE_SERVICE:-knowledgebase}
token=${KNOWLEDGEBASE_ADMIN_TOKEN:-}
if [ -z "$token" ] && [ -f .env ]; then
	token=$(sed -n 's/^KNOWLEDGEBASE_ADMIN_TOKEN=//p' .env | head -n 1)
fi
[ -n "$token" ] || {
	echo "container-smoke.sh: set KNOWLEDGEBASE_ADMIN_TOKEN (or put it in .env)" >&2
	exit 2
}

fail() {
	echo "container-smoke FAIL: $*" >&2
	exit 1
}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
home="$tmp/home"
token_file="$tmp/token"
mkdir -p "$home/.config/knowledgebase" "$home/.local/share"
printf '%s\n' "$token" >"$token_file"
chmod 600 "$token_file"
kbenv=(env HOME="$home" XDG_CONFIG_HOME="$home/.config" XDG_DATA_HOME="$home/.local/share")

knowledgebase=${KNOWLEDGEBASE_BIN:-}
if [ -z "$knowledgebase" ]; then
	if command -v knowledgebase >/dev/null 2>&1; then
		knowledgebase=$(command -v knowledgebase)
	else
		CGO_ENABLED=0 go build -trimpath -o "$tmp/knowledgebase" ./cmd/knowledgebase
		knowledgebase="$tmp/knowledgebase"
	fi
fi

for _ in $(seq 1 120); do
	curl -fsS "$url/readyz" >/dev/null 2>&1 && break
	sleep 0.5
done
curl -fsS "$url/readyz" >/dev/null || fail "$url/readyz did not answer"

echo "== login and sync"
"${kbenv[@]}" "$knowledgebase" server login --url "$url" --token-file "$token_file" | jq -r '"logged in to " + .server_url + " as " + .auth.name'
"${kbenv[@]}" "$knowledgebase" sync --quiet

if ((slim)); then
	printf 'Authorization: Bearer %s\n' "$token" >"$tmp/header"
	chmod 600 "$tmp/header"
	disabled=$(curl -fsS -H @"$tmp/header" "$url/api/v1/settings" |
		jq -r '.items[] | select(.key == "checks.disabled") | .value')
	[ "$disabled" = "true" ] || fail "slim image checks.disabled is $disabled"
	# Read the whole log before searching it. Piped into grep -q, docker can
	# die of SIGPIPE when grep stops at the match, and pipefail then fails a
	# log that does contain the line (issue 12).
	logs=$(docker compose logs "$service" 2>/dev/null) || fail "could not read the $service logs"
	if ! grep -q "policy checks are disabled" <<<"$logs"; then
		fail "the slim image did not log that checks are disabled"
	fi
	echo "slim: policy checks are disabled in this deployment"
else
	printf 'Authorization: Bearer %s\n' "$token" >"$tmp/header"
	chmod 600 "$tmp/header"
	disabled=$(curl -fsS -H @"$tmp/header" "$url/api/v1/settings" |
		jq -r '.items[] | select(.key == "checks.disabled") | .value')
	[ "$disabled" = "false" ] || fail "full image checks.disabled is $disabled"
fi

echo "== propose, check, approve, sync"
stamp=$(date +%s)
change=$("${kbenv[@]}" "$knowledgebase" entry add --type note --title "Container smoke $stamp" \
	--field body="A note written by the container smoke test." --tag smoke --wait)
id=$(jq -r .id <<<"$change")
slug=$(jq -r .ops[0].after.slug <<<"$change")
[ "$(jq -r .status <<<"$change")" = ready ] || fail "the note is $(jq -r .status <<<"$change")"
"${kbenv[@]}" "$knowledgebase" change get "$id" | jq -r '"change: " + .status'
"${kbenv[@]}" "$knowledgebase" change approve "$id" --note "container smoke" | jq -r '"approved: " + .status'
"${kbenv[@]}" "$knowledgebase" sync --quiet
entry=$("${kbenv[@]}" "$knowledgebase" entry get "$slug")
[ "$(jq -r .status <<<"$entry")" = published ] || fail "the entry is not published"
if ! "${kbenv[@]}" "$knowledgebase" --offline entry get "$slug" >/dev/null 2>&1; then
	fail "the offline read did not answer"
fi
echo "read: $(jq -r .slug <<<"$entry")"

echo "== backup and restore"
backup=$(docker compose exec -T "$service" /usr/local/bin/knowledgebase-server backup now --dir /backups | head -n 1)
[ -n "$backup" ] || fail "backup now printed no path"
docker compose exec -T "$service" /usr/local/bin/knowledgebase-server backup verify --dir /backups >/dev/null
docker compose exec -T "$service" sh -c \
	"rm -rf /tmp/restore-smoke && /usr/local/bin/knowledgebase-server restore --from '$backup' --data /tmp/restore-smoke >/dev/null && /usr/local/bin/knowledgebase-server verify --data /tmp/restore-smoke >/dev/null"
echo "restored $(basename "$backup") into a temporary data directory and verified it"
