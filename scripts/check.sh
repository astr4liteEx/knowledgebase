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
go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{end}}{{end}}' ./cmd/knowledgebase ./cmd/knowledgebase-server |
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
CGO_ENABLED=0 go build -trimpath -o "$tmp/knowledgebase-server" ./cmd/knowledgebase-server

echo "== govulncheck"
# Binary mode audits the code that ships and avoids the source loader's
# language-version ceiling. Both binaries are checked; between them they link
# every package, the store, render and cache ones included.
go -C tools build -o "$tmp/govulncheck" golang.org/x/vuln/cmd/govulncheck
"$tmp/govulncheck" -mode=binary "$tmp/knowledgebase"
"$tmp/govulncheck" -mode=binary "$tmp/knowledgebase-server"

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
if "$tmp/knowledgebase-server" help | grep -q -- '--demo'; then
	echo "knowledgebase-server help still lists --demo" >&2
	exit 1
fi
status=0
"$tmp/knowledgebase-server" init --data "$tmp/refuse-demo" --admin-name admin --demo >/dev/null 2>&1 || status=$?
if [ "$status" != 2 ]; then
	echo "knowledgebase-server init --demo: exit $status, want 2" >&2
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

# The client's offline basics, in an empty home and with no network: status
# answers from no cache without making one, and sync refuses --offline.
home="$tmp/home"
mkdir -p "$home"
kbenv=(env -i HOME="$home" XDG_CONFIG_HOME="$home/.config" XDG_DATA_HOME="$home/.local/share" PATH=/usr/bin:/bin)
got=$("${kbenv[@]}" "$tmp/knowledgebase" --offline status)
case "$got" in
'{"kind":"kb-status",'*'"reachable":false,'*) ;;
*) echo "knowledgebase --offline status: got '$got'" >&2; exit 1 ;;
esac
if [ -e "$home/.local/share/knowledgebase/cache.sqlite" ]; then
	echo "knowledgebase --offline status made a cache" >&2
	exit 1
fi
status=0
"${kbenv[@]}" "$tmp/knowledgebase" --offline sync >/dev/null 2>&1 || status=$?
if [ "$status" != 3 ]; then
	echo "knowledgebase --offline sync: exit $status, want 3" >&2
	exit 1
fi

got=$("$tmp/knowledgebase-server" version)
want="knowledgebase-server 0.0.0-dev"
if [ "$got" != "$want" ]; then
	echo "knowledgebase-server version: got '$got', want '$want'" >&2
	exit 1
fi

echo "== client/server end-to-end"
KNOWLEDGEBASE_BIN="$tmp/knowledgebase" KNOWLEDGEBASE_SERVER_BIN="$tmp/knowledgebase-server" scripts/e2e.sh

echo "== release snapshot"
# A fresh output directory: release.sh refuses to replace existing archives.
mkdir -p "$tmp/release"
scripts/release.sh --snapshot --output "$tmp/dist" >/dev/null
for arch in amd64 arm64; do
	archive="$tmp/dist/knowledgebase_snapshot_linux_${arch}.tar.gz"
	[ -f "$archive" ] || { echo "release: $archive is missing" >&2; exit 1; }
	name="knowledgebase_snapshot_linux_${arch}"
	tar -tzf "$archive" >"$tmp/contents-$arch"
	for entry in bin/knowledgebase bin/knowledgebase-server bin/knowledgebase-stats schema/kb-entry.schema.json \
		seed/checks.yaml integrations/report-tui/knowledgebase.yaml compose.yaml config.yaml \
		.env.example install.sh .chainkit/package.sh README.md LICENSE SHA256SUMS; do
		grep -Fx "$name/$entry" "$tmp/contents-$arch" >/dev/null || {
			echo "release: $archive lacks $entry" >&2
			exit 1
		}
	done
	# The inner checksums cover the three shipped executables.
	tar -xzf "$archive" -C "$tmp/release" || exit 1
	(cd "$tmp/release/$name" && sha256sum --check SHA256SUMS >/dev/null)
done
(cd "$tmp/dist" && sha256sum --check SHA256SUMS >/dev/null)

echo "== selective release installation"
host_arch=$(go env GOARCH)
case $host_arch in
amd64 | arm64)
	mkdir -p "$tmp/release" "$tmp/install-home"
	tar -xzf "$tmp/dist/knowledgebase_snapshot_linux_${host_arch}.tar.gz" -C "$tmp/release"
	installer="$tmp/release/knowledgebase_snapshot_linux_${host_arch}/install.sh"
	HOME="$tmp/install-home" XDG_CONFIG_HOME="$tmp/install-home/config" \
		bash "$installer" --prefix "$tmp/client" --client-only --report-tui
	HOME="$tmp/install-home" XDG_CONFIG_HOME="$tmp/install-home/config" \
		bash "$installer" --prefix "$tmp/server" --server-only
	if [ ! -x "$tmp/client/bin/knowledgebase" ] || [ ! -x "$tmp/client/bin/knowledgebase-stats" ] ||
		[ -e "$tmp/client/bin/knowledgebase-server" ] || [ ! -f "$tmp/install-home/config/report-tui/chains.d/knowledgebase.yaml" ]; then
		echo "release: client-only install did not install only the client and its chains" >&2
		exit 1
	fi
	if [ ! -x "$tmp/server/bin/knowledgebase-server" ] || [ -e "$tmp/server/bin/knowledgebase" ] ||
		[ -e "$tmp/server/bin/knowledgebase-stats" ]; then
		echo "release: server-only install did not install only the server" >&2
		exit 1
	fi
	# The source installer keeps the same selection without an archive.
	HOME="$tmp/install-home" XDG_CONFIG_HOME="$tmp/install-home/config" \
		bash scripts/install.sh --prefix "$tmp/source-client" --client-only
	if [ ! -x "$tmp/source-client/bin/knowledgebase" ] || [ ! -x "$tmp/source-client/bin/knowledgebase-stats" ] ||
		[ -e "$tmp/source-client/bin/knowledgebase-server" ]; then
		echo "release: source client-only install did not install only the client" >&2
		exit 1
	fi
	if [ -d "$tmp/source-client/share/knowledgebase" ]; then
		echo "release: source install installed archive reference assets" >&2
		exit 1
	fi
	;;
*) echo "release: cannot run a selective install for host architecture $host_arch" >&2; exit 1 ;;
esac

echo "all checks passed"
