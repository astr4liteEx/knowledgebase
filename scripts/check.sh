#!/usr/bin/env bash
# check.sh runs everything CI runs, in order. CI calls only this script, so
# running it locally is running CI.
#
# The scaffold proves the module, the two entry points and the test setup.
# Later build steps add staticcheck and govulncheck (step 02), schema and
# golden tests (02-03), store/API/check tests (04-06), container and
# release smoke tests (13), and the conformance pass (14).
set -euo pipefail
cd "$(dirname "$0")/.."

echo "== gofmt"
unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
	echo "not gofmt'd:" >&2
	echo "$unformatted" >&2
	exit 1
fi

echo "== go mod tidy"
go mod tidy -diff

echo "== go vet"
go vet ./...

echo "== go test -race"
go test -race ./...

echo "== static build"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
CGO_ENABLED=0 go build -trimpath -o "$tmp/kb" ./cmd/kb
CGO_ENABLED=0 go build -trimpath -o "$tmp/kb-server" ./cmd/kb-server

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
