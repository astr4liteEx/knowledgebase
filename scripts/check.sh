#!/usr/bin/env bash
# check.sh runs everything CI runs, in order. CI calls only this script, so
# running it locally is running CI.
#
# The scaffold proved the module, the two entry points and the test setup.
# Step 02 added the domain schema and golden tests, staticcheck and
# govulncheck; steps 04-12 the store, API, check, UI, operations, client
# foundation, cache, sync, reads, writes, match and render tests, and the
# starter extension. Step 13 adds the versions pins, completion scripts, a
# real client/server end-to-end run and the release archive smoke test;
# container smoke tests run in CI. Step 18 adds the dependency licence
# inventory. Step 14 adds the conformance pass.
set -euo pipefail
cd "$(dirname "$0")/.."

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

echo "== gofmt"
unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
	echo "not gofmt'd:" >&2
	echo "$unformatted" >&2
	exit 1
fi

echo "== go mod tidy"
go mod tidy -diff

echo "== tools go mod tidy"
(cd tools && go mod tidy -diff)

echo "== dependency licences"
# docs/dependencies.md lists every module linked into the binaries, at the
# version linked, with its licence: nothing more and nothing less.
go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{end}}{{end}}' ./cmd/knowledgebase |
	sort -u >"$tmp/linked"
sed -n 's/^| `\([^`]*\)` | \([^ |]*\) |.*/\1 \2/p' docs/dependencies.md | sort -u >"$tmp/listed"
if ! diff -u "$tmp/listed" "$tmp/linked" >"$tmp/licences.diff"; then
	echo "docs/dependencies.md does not match the linked modules (- listed, + linked):" >&2
	cat "$tmp/licences.diff" >&2
	exit 1
fi

echo "== versions pins"
prosecheck_version=$(awk '$1 == "prosecheck" {print $2}' versions)
[ -n "$prosecheck_version" ] || { echo "versions: no prosecheck version" >&2; exit 1; }
case $prosecheck_version in
v[0-9]*) ;;
*) echo "versions: prosecheck version $prosecheck_version is not v*" >&2; exit 1 ;;
esac
for arch in amd64 arm64; do
	line=$(awk -v a="linux/$arch" '$1 == "prosecheck_asset" && $2 == a' versions)
	[ -n "$line" ] || { echo "versions: no prosecheck asset for linux/$arch" >&2; exit 1; }
	read -r _ platform url sha <<<"$line"
	case $url in
	https://*"/$prosecheck_version/"*) ;;
	*) echo "versions: $platform URL does not name $prosecheck_version: $url" >&2; exit 1 ;;
	esac
	case $sha in
	*[!0-9a-f]* | "") echo "versions: $platform sha256 is not lowercase hex: $sha" >&2; exit 1 ;;
	esac
	[ "${#sha}" = 64 ] || { echo "versions: $platform sha256 is not 64 digits" >&2; exit 1; }
done
for name in secrets spell style lint; do
	if ! awk -v name="$name" '$1 == "-" && $2 == "name:" && $3 == name {found=1} found && /env_from: \[PROSECHECK_BACKENDS\]/ {ok=1} found && /^  - name:/ && $3 != name {exit} END {exit !ok}' seed/checks.yaml; then
		echo "seed/checks.yaml: $name does not pass PROSECHECK_BACKENDS" >&2
		exit 1
	fi
done

echo "== go vet"
go vet ./...

echo "== staticcheck"
go -C tools build -o "$tmp/staticcheck" honnef.co/go/tools/cmd/staticcheck
"$tmp/staticcheck" ./...

echo "== go test -race"
go test -race ./...

echo "== static build"
CGO_ENABLED=0 go build -trimpath -o "$tmp/knowledgebase" ./cmd/knowledgebase

echo "== govulncheck"
# Binary mode audits the code that ships and avoids the source loader's
# language-version ceiling. Both binaries are checked; between them they link
# every package the binary links.
go -C tools build -o "$tmp/govulncheck" golang.org/x/vuln/cmd/govulncheck
"$tmp/govulncheck" -mode=binary "$tmp/knowledgebase"

for shell in bash zsh fish; do
	if ! "$tmp/knowledgebase" completion "$shell" | grep -q '__complete'; then
		echo "knowledgebase completion $shell: no __complete call" >&2
		exit 1
	fi
done
"$tmp/knowledgebase" completion bash | bash -n
if ! "$tmp/knowledgebase" help --json | grep -q '"name":"completion"'; then
	echo "knowledgebase help does not list completion" >&2
	exit 1
fi
if "$tmp/knowledgebase" help --json | grep -q '"name":"mcp"'; then
	echo "knowledgebase help still lists the removed mcp command" >&2
	exit 1
fi
status=0
"$tmp/knowledgebase" mcp >/dev/null 2>&1 || status=$?
if [ "$status" != 2 ]; then
	echo "removed knowledgebase mcp: exit $status, want 2" >&2
	exit 1
fi
got=$("$tmp/knowledgebase" version | head -n 1)
want="knowledgebase 0.0.0-dev"
if [ "$got" != "$want" ]; then
	echo "knowledgebase version: got '$got', want '$want'" >&2
	exit 1
fi

# The client binary's conformance basics: one --describe line, records
# passed through off a terminal, a usage error for a bare knowledgebase, and a quiet
# end (exit 0, nothing on stderr) when the reader goes.
"$tmp/knowledgebase" --describe | grep -q '^{"summary":' || { echo "knowledgebase --describe: no summary line" >&2; exit 1; }
got=$(printf '{"kind":"kb-key","name":"cve"}\n' | "$tmp/knowledgebase" table)
if [ "$got" != '{"kind":"kb-key","name":"cve"}' ]; then
	echo "knowledgebase table: got '$got'" >&2
	exit 1
fi
status=0
"$tmp/knowledgebase" >/dev/null 2>&1 || status=$?
if [ "$status" != 2 ]; then
	echo "bare knowledgebase: exit $status, want 2" >&2
	exit 1
fi
awk 'BEGIN { for (i = 0; i < 200000; i++) print "{\"kind\":\"kb-key\",\"name\":\"cve\"}" }' >"$tmp/many.jsonl"
if ! "$tmp/knowledgebase" table <"$tmp/many.jsonl" 2>"$tmp/head.err" | head -n 1 >/dev/null || [ -s "$tmp/head.err" ]; then
	echo "knowledgebase table | head -1 did not exit quietly:" >&2
	cat "$tmp/head.err" >&2
	exit 1
fi

# The starter extension: standalone, dispatched as knowledgebase stats, and listed by
# knowledgebase help as an extension.
echo "== starter extension"
ext="$PWD/extensions/knowledgebase-stats"
if [ ! -x "$ext" ]; then
	echo "extensions/knowledgebase-stats is missing or not executable" >&2
	exit 1
fi
desc=$("$ext" --describe)
case "$desc" in
'{"summary":'*) ;;
*) echo "knowledgebase-stats --describe: $desc" >&2; exit 1 ;;
esac
ext_path="$PWD/extensions:$PATH"
stats_input=$(printf '%s\n' '{"kind":"kb-entry","type":"note","tags":["a"]}' '{"kind":"kb-entry","type":"note","tags":["a","b"]}' '{"kind":"kb-entry","type":"command","tags":[]}')
got=$(printf '%s\n' "$stats_input" | PATH="$ext_path" "$tmp/knowledgebase" stats)
for want in '^note ' '^command ' '^3 entries$' '^a ' '^b '; do
	if ! grep -q "$want" <<<"$got"; then
		echo "knowledgebase stats lacks $want:" >&2
		echo "$got" >&2
		exit 1
	fi
done
got=$(printf '%s\n' "$stats_input" | PATH="$ext_path" "$tmp/knowledgebase" stats --json)
if ! grep -q '^{"kind":"kb-stats","entries":3,' <<<"$got"; then
	echo "knowledgebase stats --json: $got" >&2
	exit 1
fi
if ! PATH="$ext_path" "$tmp/knowledgebase" help --json | grep -q '"name":"stats"'; then
	echo "knowledgebase help does not list the stats extension" >&2
	exit 1
fi

# The CLI's local-only basics, in an empty home and with no network: a
# missing database is reported, no client cache is created, and the old
# cache rescue is a built-in read-only command.
home="$tmp/home"
mkdir -p "$home"
kbenv=(env -i HOME="$home" XDG_CONFIG_HOME="$home/.config" XDG_DATA_HOME="$home/.local/share" PATH=/usr/bin:/bin)
got=$("${kbenv[@]}" "$tmp/knowledgebase" status)
case "$got" in
'{"kind":"kb-status","schema_version":1,"database_path":"'*'","exists":false,"cursor":0,"open_changes":0,"error":"no local database yet"}'*) ;;
*) echo "knowledgebase status: got '$got'" >&2; exit 1 ;;
esac
if [ -e "$home/.local/share/knowledgebase/cache.sqlite" ]; then
	echo "knowledgebase status made a cache" >&2
	exit 1
fi
if ! "$tmp/knowledgebase" help --json | grep '"name":"change rescue"' >/dev/null; then
	echo "knowledgebase help does not list change rescue" >&2
	exit 1
fi

echo "all checks passed"
