#!/usr/bin/env bash
# check.sh runs everything CI runs, in order. CI calls only this script, so
# running it locally is running CI.
#
# The scaffold proved the module, the two entry points and the test setup.
# Step 02 added the domain schema and golden tests, staticcheck and
# govulncheck. Later steps add store/API/check tests (04-06), container and
# release smoke tests (13), and the conformance pass (14).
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

echo "== go vet"
go vet ./...

echo "== staticcheck"
go -C tools build -o "$tmp/staticcheck" honnef.co/go/tools/cmd/staticcheck
"$tmp/staticcheck" ./...

echo "== go test -race"
go test -race ./...

echo "== static build"
CGO_ENABLED=0 go build -trimpath -o "$tmp/kb" ./cmd/kb
CGO_ENABLED=0 go build -trimpath -o "$tmp/kb-server" ./cmd/kb-server

echo "== govulncheck"
# Binary mode audits the code that ships and avoids the source loader's
# language-version ceiling. Both binaries are checked.
go -C tools build -o "$tmp/govulncheck" golang.org/x/vuln/cmd/govulncheck
"$tmp/govulncheck" -mode=binary "$tmp/kb"
"$tmp/govulncheck" -mode=binary "$tmp/kb-server"
# The binaries are still stubs, so also audit the packages that are not linked
# into them yet. Remove these two scans once the server and client import the
# render and store packages directly.
CGO_ENABLED=0 go test -c -o "$tmp/render.test" ./internal/render
CGO_ENABLED=0 go test -c -o "$tmp/store.test" ./internal/store
"$tmp/govulncheck" -mode=binary "$tmp/render.test"
"$tmp/govulncheck" -mode=binary "$tmp/store.test"

got=$("$tmp/kb" version)
want="kb 0.0.0-dev"
if [ "$got" != "$want" ]; then
	echo "kb version: got '$got', want '$want'" >&2
	exit 1
fi

got=$("$tmp/kb-server" version)
want="kb-server 0.0.0-dev"
if [ "$got" != "$want" ]; then
	echo "kb-server version: got '$got', want '$want'" >&2
	exit 1
fi

echo "all checks passed"
