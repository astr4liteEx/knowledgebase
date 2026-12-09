# shellcheck shell=bash
# Sourced by chainkit's shared release and install scripts.

# kb releases keep the v on the tag but drop it in versions and names
# (ADR 0012), so the shared scripts strip it consistently.
# shellcheck disable=SC2034
package_name=kb
# shellcheck disable=SC2034
package_strip_v=1
# shellcheck disable=SC2034
package_version_var=github.com/astr4liteEx/kb/internal/version.Value
# shellcheck disable=SC2034
package_builds=("bin/kb=./cmd/kb" "bin/kb-server=./cmd/kb-server")
# config.yaml is what the shipped compose file mounts. The schema and seed are
# reference material for type authoring; the binaries embed the seed they need.
# shellcheck disable=SC2034
package_files=(
	"schema=schema"
	"seed=seed"
	"integrations/rpt-tui/kb.yaml=integrations/rpt-tui/kb.yaml"
	"config.yaml=config.yaml"
	"README.md=README.md"
	"LICENSE=LICENSE"
)

package_validate() {
	local tag=$1 version=$2 snapshot=$3 source line url sha arch
	# The full image downloads themis by these pins, on both architectures.
	for arch in amd64 arm64; do
		line=$(awk -v a="linux/$arch" '$1 == "themis_asset" && $2 == a' versions)
		if [ -z "$line" ]; then
			echo "release.sh: versions has no themis asset for linux/$arch" >&2
			return 1
		fi
		url=$(printf '%s\n' "$line" | awk '{print $3}')
		sha=$(printf '%s\n' "$line" | awk '{print $4}')
		case $url in https://*) ;; *) echo "release.sh: versions URL for linux/$arch is not https" >&2; return 1 ;; esac
		[[ $sha =~ ^[0-9a-f]{64}$ ]] || { echo "release.sh: versions sha256 for linux/$arch is not 64 hex digits" >&2; return 1; }
	done
	if [ "$snapshot" = 1 ]; then return 0; fi
	# A release tree may carry the dev default, the numeric version or the
	# v-prefixed tag, and is stamped with the numeric version either way.
	source=$(sed -n 's/^var Value = "\(.*\)"$/\1/p' internal/version/version.go)
	if [ -z "$source" ]; then
		echo "release.sh: internal/version.Value is not a simple string" >&2
		return 1
	fi
	if [ "$source" != "0.0.0-dev" ] && [ "$source" != "$version" ] && [ "$source" != "$tag" ]; then
		echo "release.sh: internal/version.Value says $source; leave it 0.0.0-dev or set it to $version" >&2
		return 1
	fi
	return 0
}

package_stage() {
	local stage=$1 tag=$2 version=$3 arch=$4 binary got desc
	# kb-stats is a shell extension, not a Go build, so stamp it here.
	sed "s/^VERSION=0.0.0-dev /VERSION=$version /" extensions/kb-stats >"$stage/bin/kb-stats"
	chmod 0755 "$stage/bin/kb-stats"
	sed "s/__VERSION__/$version/g" docker/compose.release.yaml >"$stage/compose.yaml"
	cat >"$stage/.env.example" <<EOF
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
		cd "$stage" || return
		sha256sum bin/kb bin/kb-server bin/kb-stats >SHA256SUMS
	)
	# The built binaries report the stamped version. An archive for another
	# architecture is checked by its embedded string instead of running it.
	if [ "$arch" = "$(go env GOARCH)" ] && [ "$(go env GOOS)" = linux ]; then
		for binary in kb kb-server; do
			got=$("$stage/bin/$binary" version | head -n 1)
			[ "$got" = "$binary $version" ] || {
				echo "release.sh: the built $binary reports '$got', want '$binary $version'" >&2
				return 1
			}
		done
		desc=$("$stage/bin/kb-stats" --describe)
		case $desc in
		*"\"version\":\"$version\""*) ;;
		*)
			echo "release.sh: the stamped kb-stats does not report $version: $desc" >&2
			return 1
			;;
		esac
	else
		grep -aqF -- "$version" "$stage/bin/kb" || { echo "release.sh: the $arch kb does not carry the $version version" >&2; return 1; }
		grep -aqF -- "$version" "$stage/bin/kb-server" || { echo "release.sh: the $arch kb-server does not carry the $version version" >&2; return 1; }
	fi
	# Directories are not data; keep their modes independent of the caller's umask.
	find "$stage" -type d -exec chmod 755 {} +
}

package_images() {
	local tag=$1 version=$2 image=ghcr.io/astr4liteex/kb variant got
	command -v docker >/dev/null 2>&1 || { echo "release.sh: --images needs docker" >&2; return 1; }
	docker build --build-arg VERSION="$version" --build-arg WITH_CHECKS=1 -t "$image:$version" . >/dev/null
	docker build --build-arg VERSION="$version" --build-arg WITH_CHECKS=0 -t "$image:$version-slim" . >/dev/null
	for variant in "$version" "$version-slim"; do
		got=$(docker run --rm --entrypoint /usr/local/bin/kb "$image:$variant" version | head -n 1)
		[ "$got" = "kb $version" ] || { echo "release.sh: $image:$variant reports '$got'" >&2; return 1; }
		got=$(docker run --rm "$image:$variant" version | head -n 1)
		[ "$got" = "kb-server $version" ] || { echo "release.sh: $image:$variant server reports '$got'" >&2; return 1; }
	done
	echo "release.sh: built images $image:$version and $image:$version-slim"
}

package_usage() {
	cat <<'EOF'
Install kb and kb-server

Usage: install.sh [--prefix <dir>] [--client-only | --server-only] [--rpt-tui]

Installs to <dir>/bin, or $PREFIX/bin, or ~/.local/bin. From a release
archive the prebuilt binaries and kb-stats are copied; from a source tree
they are built static with a git describe version. Prints a note when
kb-stats cannot run because jq 1.7 is missing.
By default both binaries are installed. --client-only installs kb and
kb-stats; --server-only installs kb-server. The other binary is left alone.
--rpt-tui also installs the kb chains in rpt-tui's chains.d and needs the
client; an existing different chains file is never overwritten.
EOF
}

# The shared installer sets root before calling this hook.
# shellcheck disable=SC2154
package_install() {
	local prefix=${PREFIX:-$HOME/.local} rpt_tui=0 mode=both
	local want_client want_server components bindir chains binaries=() binary version_binary version tmp target config_home jq_version
	while (($#)); do
		case $1 in
		# The shared installer consumed --root to find this definition.
		--root) shift 2 ;;
		--root=*) shift ;;
		--prefix)
			prefix=${2:?--prefix needs a directory}
			shift 2
			;;
		--prefix=*)
			prefix=${1#*=}
			shift
			;;
		--rpt-tui)
			rpt_tui=1
			shift
			;;
		--client-only)
			if [ "$mode" = server ]; then
				echo "install.sh: --client-only and --server-only cannot be combined" >&2
				return 2
			fi
			mode=client
			shift
			;;
		--server-only)
			if [ "$mode" = client ]; then
				echo "install.sh: --client-only and --server-only cannot be combined" >&2
				return 2
			fi
			mode=server
			shift
			;;
		-h | --help)
			package_usage
			return 0
			;;
		*)
			echo "install.sh: unknown argument $1 (see --help)" >&2
			return 2
			;;
		esac
	done

	want_client=1
	want_server=1
	case $mode in
	client) want_server=0; components=kb ;;
	server) want_client=0; components=kb-server ;;
	*) components="kb and kb-server" ;;
	esac
	if ((rpt_tui && !want_client)); then
		echo "install.sh: --rpt-tui needs the client; omit --server-only" >&2
		return 2
	fi

	bindir="$prefix/bin"
	mkdir -p "$bindir"

	# An archive has prebuilt binaries; a source tree has go.mod instead.
	if [ -f "$root/go.mod" ]; then
		chains="$root/integrations/rpt-tui/kb.yaml"
		version=$(git -C "$root" describe --tags --always --dirty --match 'v*' 2>/dev/null || echo 0.0.0-dev)
		version=${version#v}
		tmp=$(mktemp -d)
		# shellcheck disable=SC2064
		trap "rm -rf '$tmp'" RETURN
		if ((want_client)); then
			CGO_ENABLED=0 go -C "$root" build -trimpath \
				-ldflags "-s -w -X github.com/astr4liteEx/kb/internal/version.Value=$version" \
				-o "$tmp/kb" ./cmd/kb
			binaries+=("$tmp/kb")
		fi
		if ((want_server)); then
			CGO_ENABLED=0 go -C "$root" build -trimpath \
				-ldflags "-s -w -X github.com/astr4liteEx/kb/internal/version.Value=$version" \
				-o "$tmp/kb-server" ./cmd/kb-server
			binaries+=("$tmp/kb-server")
		fi
		install -m 0755 "${binaries[@]}" "$bindir/"
		if ((want_client)) && [ -x "$root/extensions/kb-stats" ]; then
			sed "s/^VERSION=0.0.0-dev /VERSION=$version /" "$root/extensions/kb-stats" >"$tmp/kb-stats"
			install -m 0755 "$tmp/kb-stats" "$bindir/kb-stats"
		fi
		echo "built and installed $components $version to $bindir"
	else
		chains="$root/integrations/rpt-tui/kb.yaml"
		binaries=()
		if ((want_client)); then
			[ -x "$root/bin/kb" ] || { echo "install.sh: missing executable bin/kb" >&2; return 1; }
			binaries+=("$root/bin/kb")
		fi
		if ((want_server)); then
			[ -x "$root/bin/kb-server" ] || { echo "install.sh: missing executable bin/kb-server" >&2; return 1; }
			binaries+=("$root/bin/kb-server")
		fi
		install -m 0755 "${binaries[@]}" "$bindir/"
		if ((want_client)) && [ -x "$root/bin/kb-stats" ]; then
			install -m 0755 "$root/bin/kb-stats" "$bindir/kb-stats"
		fi
		version_binary=kb
		if ((!want_client)); then version_binary=kb-server; fi
		version=$("$bindir/$version_binary" version | head -n 1 | awk '{print $2}')
		echo "installed $components $version to $bindir (from the release archive)"
	fi

	if ((rpt_tui)); then
		[ -f "$chains" ] || { echo "install.sh: rpt-tui chains not found: $chains" >&2; return 1; }
		config_home=${XDG_CONFIG_HOME:-$HOME/.config}
		target="$config_home/rpt-tui/chains.d/kb.yaml"
		mkdir -p "$(dirname "$target")"
		if [ -e "$target" ] || [ -L "$target" ]; then
			if [ -L "$target" ] || ! cmp -s "$chains" "$target"; then
				echo "install.sh: $target already exists and differs; left it unchanged" >&2
				return 1
			fi
			echo "rpt-tui chains already installed at $target"
		else
			# Noclobber also protects a file created after the existence check.
			(set -o noclobber; cat "$chains" >"$target")
			echo "installed rpt-tui chains to $target"
		fi
	fi

	# The schema and seed files are reference material for type authoring; the
	# binaries embed the seed they need. Only a release archive carries them,
	# as the old installer did.
	if [ ! -f "$root/go.mod" ] && [ -d "$root/schema" ] && [ -d "$root/seed" ]; then
		mkdir -p "$prefix/share/kb"
		cp -R "$root/schema" "$root/seed" "$prefix/share/kb/"
	fi

	if ((want_client)) && [ -x "$bindir/kb-stats" ]; then
		if ! command -v jq >/dev/null 2>&1; then
			echo "note: kb-stats needs jq 1.7 or later, and no jq is on PATH" >&2
		else
			jq_version=$(jq --version 2>/dev/null)
			case ${jq_version#jq-} in
			1.7* | 1.[89]* | [2-9].*) ;;
			*) echo "note: kb-stats needs jq 1.7 or later, and this is $jq_version" >&2 ;;
			esac
		fi
	fi

	case ":$PATH:" in
	*":$bindir:"*) ;;
	*) echo "note: $bindir is not on your PATH" >&2 ;;
	esac
}
