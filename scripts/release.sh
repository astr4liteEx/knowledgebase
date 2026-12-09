#!/usr/bin/env bash
# release.sh builds the release archives for the v* tag at HEAD, for linux
# amd64 and arm64: dist/kb_<tag>_linux_<arch>.tar.gz, each holding
# bin/kb, bin/kb-server, bin/kb-stats, schema/, seed/, compose.yaml,
# config.yaml, .env.example, integrations/, install.sh, README.md, LICENSE and a SHA256SUMS
# of the binaries; plus dist/SHA256SUMS of the archives. It refuses a dirty
# tree, a non-v* tag, a tag off HEAD, and a source version that is neither
# 0.0.0-dev nor the tag.
#
# The archives are reproducible: the same commit gives the same bytes.
# Binaries are built with -trimpath and no build ID; every timestamp is the
# commit's; entries have fixed owners and order; gzip stores no name or time.
#
#   scripts/release.sh --snapshot   builds HEAD as version "snapshot",
#                                   for checking, without the tag checks
#   scripts/release.sh --images     also builds the full and slim images
#                                   locally with the release version
set -euo pipefail
cd "$(dirname "$0")/.."

fail() {
	echo "release.sh: $*" >&2
	exit 1
}

snapshot=0
images=0
for arg in "$@"; do
	case $arg in
	--snapshot) snapshot=1 ;;
	--images) images=1 ;;
	*) fail "unknown argument $arg (see the header)" ;;
	esac
done

if ((snapshot)); then
	tag=snapshot
	version=snapshot
else
	[ -z "$(git status --porcelain)" ] || fail "the working tree has changes; commit or stash them first"
	tag=$(git describe --tags --exact-match --match 'v*' HEAD 2>/dev/null) || fail "HEAD is not on a v* tag"
	[ "$(git rev-parse "$tag^{commit}")" = "$(git rev-parse HEAD)" ] || fail "$tag is not on HEAD"
	version=${tag#v}
	source=$(sed -n 's/^var Value = "\(.*\)"$/\1/p' internal/version/version.go)
	[ -n "$source" ] || fail "internal/version.Value is not a simple string"
	if [ "$source" != "0.0.0-dev" ] && [ "$source" != "$version" ] && [ "$source" != "$tag" ]; then
		fail "internal/version.Value says $source; leave it 0.0.0-dev or set it to $version"
	fi
fi

# The full image downloads themis by the pins in versions. Check both Linux
# architectures before calling the release buildable.
for arch in amd64 arm64; do
	line=$(awk -v a="linux/$arch" '$1 == "themis_asset" && $2 == a' versions)
	[ -n "$line" ] || fail "versions has no themis asset for linux/$arch"
	url=$(printf '%s\n' "$line" | awk '{print $3}')
	sha=$(printf '%s\n' "$line" | awk '{print $4}')
	case $url in https://*) ;; *) fail "versions URL for linux/$arch is not https" ;; esac
	[[ $sha =~ ^[0-9a-f]{64}$ ]] || fail "versions sha256 for linux/$arch is not 64 hex digits"
done

epoch=$(git log -1 --format=%ct HEAD)
rm -rf dist
mkdir -p dist

for arch in amd64 arm64; do
	name="kb_${version}_linux_${arch}"
	dir=$(mktemp -d)
	build="$dir/$name"
	mkdir -p "$build/bin" "$build/schema" "$build/seed"
	ldflags="-s -w -buildid= -X github.com/astr4liteEx/kb/internal/version.Value=$version"
	CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags "$ldflags" -o "$build/bin/kb" ./cmd/kb
	CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags "$ldflags" -o "$build/bin/kb-server" ./cmd/kb-server
	sed "s/^VERSION=0.0.0-dev /VERSION=$version /" extensions/kb-stats >"$build/bin/kb-stats"
	chmod 0755 "$build/bin/kb-stats"
	cp schema/*.json "$build/schema/"
	cp -R seed/. "$build/seed/"
	mkdir -p "$build/integrations/rpt-tui"
	cp integrations/rpt-tui/kb.yaml "$build/integrations/rpt-tui/"
	cp README.md LICENSE "$build/"
	cp scripts/install.sh "$build/install.sh"
	chmod 0644 "$build/install.sh"
	sed "s/__VERSION__/$version/g" docker/compose.release.yaml >"$build/compose.yaml"
	cat >"$build/.env.example" <<EOF
# Copy to .env and set a long random KB_ADMIN_TOKEN before docker compose up.
KB_IMAGE=ghcr.io/astr4liteex/kb:${version}
KB_BASE_URL=http://localhost:8080
KB_PORT=8080
KB_ADMIN_TOKEN=
KB_GITHUB_CLIENT_ID=
KB_GITHUB_CLIENT_SECRET=
KB_AI_ENABLED=
KB_AI_MODEL=
KB_AI_OPENAI_API_KEY=
KB_LIFECYCLE_ENABLED=
KB_LIFECYCLE_SOFTWARE_ENABLED=
KB_LIFECYCLE_USER_AGENT=
KB_LIFECYCLE_API_KEY=
EOF
	(
		cd "$build"
		sha256sum bin/kb bin/kb-server bin/kb-stats >SHA256SUMS
	)
	find "$dir" -exec touch -h -d "@$epoch" {} +
	tar -C "$dir" --sort=name --mtime="@$epoch" --owner=0 --group=0 --numeric-owner \
		--format=gnu -cf - "$name" | gzip -n -9 >"dist/$name.tar.gz"
	# The built binaries report the stamped version. An archive for another
	# architecture is checked by its embedded string instead of running it.
	if [ "$arch" = "$(go env GOARCH)" ] && [ "$(go env GOOS)" = linux ]; then
		for binary in kb kb-server; do
			got=$("$build/bin/$binary" version | head -n 1)
			[ "$got" = "$binary $version" ] || fail "the built $binary reports '$got', want '$binary $version'"
		done
		desc=$("$build/bin/kb-stats" --describe)
		case $desc in
		*"\"version\":\"$version\""*) ;;
		*) fail "the stamped kb-stats does not report $version: $desc" ;;
		esac
	else
		grep -aqF -- "$version" "$build/bin/kb" || fail "the $arch kb does not carry the $version version"
		grep -aqF -- "$version" "$build/bin/kb-server" || fail "the $arch kb-server does not carry the $version version"
	fi
	rm -rf "$dir"
done

(
	cd dist
	sha256sum ./*.tar.gz | sed 's# \./# #' >SHA256SUMS
)
if ((images)); then
	command -v docker >/dev/null 2>&1 || fail "--images needs docker"
	image=ghcr.io/astr4liteex/kb
	docker build --build-arg VERSION="$version" --build-arg WITH_CHECKS=1 -t "$image:$version" . >/dev/null
	docker build --build-arg VERSION="$version" --build-arg WITH_CHECKS=0 -t "$image:$version-slim" . >/dev/null
	for variant in "$version" "$version-slim"; do
		got=$(docker run --rm --entrypoint /usr/local/bin/kb "$image:$variant" version | head -n 1)
		[ "$got" = "kb $version" ] || fail "$image:$variant reports '$got'"
		got=$(docker run --rm "$image:$variant" version | head -n 1)
		[ "$got" = "kb-server $version" ] || fail "$image:$variant server reports '$got'"
	done
	echo "release.sh: built images $image:$version and $image:$version-slim"
fi

echo "release.sh: built $version (tag $tag):"
ls -1 dist
