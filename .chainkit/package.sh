# shellcheck shell=bash
# Sourced by chainkit's shared release and install scripts.

# knowledgebase releases keep the v on the tag but drop it in versions and names
# (ADR 0012), so the shared scripts strip it consistently.
# shellcheck disable=SC2034
package_name=knowledgebase
# shellcheck disable=SC2034
package_strip_v=1
# shellcheck disable=SC2034
package_version_var=github.com/astr4liteEx/knowledgebase/internal/version.Value
# shellcheck disable=SC2034
package_builds=("bin/knowledgebase=./cmd/knowledgebase" "bin/knowledgebase-server=./cmd/knowledgebase-server")
# config.yaml is what the shipped compose file mounts. The schema and seed are
# reference material for type authoring; the binaries embed the seed they need.
# shellcheck disable=SC2034
package_files=(
	"schema=schema"
	"seed=seed"
	"integrations/report-tui/knowledgebase.yaml=integrations/report-tui/knowledgebase.yaml"
	"config.yaml=config.yaml"
	"README.md=README.md"
	"LICENSE=LICENSE"
)

package_validate() {
	local tag=$1 version=$2 snapshot=$3 source line url sha arch
	# The full image downloads prosecheck by these pins, on both architectures.
	for arch in amd64 arm64; do
		line=$(awk -v a="linux/$arch" '$1 == "prosecheck_asset" && $2 == a' versions)
		if [ -z "$line" ]; then
			echo "release.sh: versions has no prosecheck asset for linux/$arch" >&2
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
	# knowledgebase-stats is a shell extension, not a Go build, so stamp it here.
	sed "s/^VERSION=0.0.0-dev /VERSION=$version /" extensions/knowledgebase-stats >"$stage/bin/knowledgebase-stats"
	chmod 0755 "$stage/bin/knowledgebase-stats"
	sed "s/__VERSION__/$version/g" docker/compose.release.yaml >"$stage/compose.yaml"
	cat >"$stage/.env.example" <<EOF
# Copy to .env and set a long random KNOWLEDGEBASE_ADMIN_TOKEN before docker compose up.
KNOWLEDGEBASE_IMAGE=ghcr.io/astr4liteex/knowledgebase:${version}
KNOWLEDGEBASE_BASE_URL=http://localhost:8080
KNOWLEDGEBASE_PORT=8080
KNOWLEDGEBASE_ADMIN_TOKEN=
KNOWLEDGEBASE_GITHUB_CLIENT_ID=
KNOWLEDGEBASE_GITHUB_CLIENT_SECRET=
KNOWLEDGEBASE_AI_ENABLED=
KNOWLEDGEBASE_AI_MODEL=
KNOWLEDGEBASE_AI_OPENAI_API_KEY=
KNOWLEDGEBASE_LIFECYCLE_ENABLED=
KNOWLEDGEBASE_LIFECYCLE_SOFTWARE_ENABLED=
KNOWLEDGEBASE_LIFECYCLE_USER_AGENT=
KNOWLEDGEBASE_LIFECYCLE_API_KEY=
EOF
	(
		cd "$stage" || return
		sha256sum bin/knowledgebase bin/knowledgebase-server bin/knowledgebase-stats >SHA256SUMS
	)
	# The built binaries report the stamped version. An archive for another
	# architecture is checked by its embedded string instead of running it.
	if [ "$arch" = "$(go env GOARCH)" ] && [ "$(go env GOOS)" = linux ]; then
		for binary in knowledgebase knowledgebase-server; do
			got=$("$stage/bin/$binary" version | head -n 1)
			[ "$got" = "$binary $version" ] || {
				echo "release.sh: the built $binary reports '$got', want '$binary $version'" >&2
				return 1
			}
		done
		desc=$("$stage/bin/knowledgebase-stats" --describe)
		case $desc in
		*"\"version\":\"$version\""*) ;;
		*)
			echo "release.sh: the stamped knowledgebase-stats does not report $version: $desc" >&2
			return 1
			;;
		esac
	else
		grep -aqF -- "$version" "$stage/bin/knowledgebase" || { echo "release.sh: the $arch knowledgebase does not carry the $version version" >&2; return 1; }
		grep -aqF -- "$version" "$stage/bin/knowledgebase-server" || { echo "release.sh: the $arch knowledgebase-server does not carry the $version version" >&2; return 1; }
	fi
	# Directories are not data; keep their modes independent of the caller's umask.
	find "$stage" -type d -exec chmod 755 {} +
}

package_images() {
	local tag=$1 version=$2 image=ghcr.io/astr4liteex/knowledgebase variant got
	command -v docker >/dev/null 2>&1 || { echo "release.sh: --images needs docker" >&2; return 1; }
	docker build --build-arg VERSION="$version" --build-arg WITH_CHECKS=1 -t "$image:$version" . >/dev/null
	docker build --build-arg VERSION="$version" --build-arg WITH_CHECKS=0 -t "$image:$version-slim" . >/dev/null
	for variant in "$version" "$version-slim"; do
		got=$(docker run --rm --entrypoint /usr/local/bin/knowledgebase "$image:$variant" version | head -n 1)
		[ "$got" = "knowledgebase $version" ] || { echo "release.sh: $image:$variant reports '$got'" >&2; return 1; }
		got=$(docker run --rm "$image:$variant" version | head -n 1)
		[ "$got" = "knowledgebase-server $version" ] || { echo "release.sh: $image:$variant server reports '$got'" >&2; return 1; }
	done
	echo "release.sh: built images $image:$version and $image:$version-slim"
}

package_usage() {
	cat <<'EOF'
Install knowledgebase and knowledgebase-server

Usage: install.sh [--prefix <dir>] [--client-only | --server-only] [--report-tui]

Installs to <dir>/bin, or $PREFIX/bin, or ~/.local/bin. From a release
archive the prebuilt binaries and knowledgebase-stats are copied; from a source tree
they are built static with a git describe version. Prints a note when
knowledgebase-stats cannot run because jq 1.7 is missing.
By default both binaries are installed. --client-only installs knowledgebase and
knowledgebase-stats; --server-only installs knowledgebase-server. The other binary is left alone.
--report-tui also installs the knowledgebase chains in report-tui's chains.d and needs the
client; an existing different chains file is never overwritten.
EOF
}

# The shared installer sets root before calling this hook.
# shellcheck disable=SC2154
package_install() {
	local prefix=${PREFIX:-$HOME/.local} report_tui=0 mode=both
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
		--report-tui)
			report_tui=1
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
	client) want_server=0; components=knowledgebase ;;
	server) want_client=0; components=knowledgebase-server ;;
	*) components="knowledgebase and knowledgebase-server" ;;
	esac
	if ((report_tui && !want_client)); then
		echo "install.sh: --report-tui needs the client; omit --server-only" >&2
		return 2
	fi

	bindir="$prefix/bin"
	mkdir -p "$bindir"

	# An archive has prebuilt binaries; a source tree has go.mod instead.
	if [ -f "$root/go.mod" ]; then
		chains="$root/integrations/report-tui/knowledgebase.yaml"
		version=$(git -C "$root" describe --tags --always --dirty --match 'v*' 2>/dev/null || echo 0.0.0-dev)
		version=${version#v}
		tmp=$(mktemp -d)
		# shellcheck disable=SC2064
		trap "rm -rf '$tmp'" RETURN
		if ((want_client)); then
			CGO_ENABLED=0 go -C "$root" build -trimpath \
				-ldflags "-s -w -X github.com/astr4liteEx/knowledgebase/internal/version.Value=$version" \
				-o "$tmp/knowledgebase" ./cmd/knowledgebase
			binaries+=("$tmp/knowledgebase")
		fi
		if ((want_server)); then
			CGO_ENABLED=0 go -C "$root" build -trimpath \
				-ldflags "-s -w -X github.com/astr4liteEx/knowledgebase/internal/version.Value=$version" \
				-o "$tmp/knowledgebase-server" ./cmd/knowledgebase-server
			binaries+=("$tmp/knowledgebase-server")
		fi
		install -m 0755 "${binaries[@]}" "$bindir/"
		if ((want_client)) && [ -x "$root/extensions/knowledgebase-stats" ]; then
			sed "s/^VERSION=0.0.0-dev /VERSION=$version /" "$root/extensions/knowledgebase-stats" >"$tmp/knowledgebase-stats"
			install -m 0755 "$tmp/knowledgebase-stats" "$bindir/knowledgebase-stats"
		fi
		echo "built and installed $components $version to $bindir"
	else
		chains="$root/integrations/report-tui/knowledgebase.yaml"
		binaries=()
		if ((want_client)); then
			[ -x "$root/bin/knowledgebase" ] || { echo "install.sh: missing executable bin/knowledgebase" >&2; return 1; }
			binaries+=("$root/bin/knowledgebase")
		fi
		if ((want_server)); then
			[ -x "$root/bin/knowledgebase-server" ] || { echo "install.sh: missing executable bin/knowledgebase-server" >&2; return 1; }
			binaries+=("$root/bin/knowledgebase-server")
		fi
		install -m 0755 "${binaries[@]}" "$bindir/"
		if ((want_client)) && [ -x "$root/bin/knowledgebase-stats" ]; then
			install -m 0755 "$root/bin/knowledgebase-stats" "$bindir/knowledgebase-stats"
		fi
		version_binary=knowledgebase
		if ((!want_client)); then version_binary=knowledgebase-server; fi
		version=$("$bindir/$version_binary" version | head -n 1 | awk '{print $2}')
		echo "installed $components $version to $bindir (from the release archive)"
	fi

	if ((report_tui)); then
		[ -f "$chains" ] || { echo "install.sh: report-tui chains not found: $chains" >&2; return 1; }
		config_home=${XDG_CONFIG_HOME:-$HOME/.config}
		target="$config_home/report-tui/chains.d/knowledgebase.yaml"
		mkdir -p "$(dirname "$target")"
		if [ -e "$target" ] || [ -L "$target" ]; then
			if [ -L "$target" ] || ! cmp -s "$chains" "$target"; then
				echo "install.sh: $target already exists and differs; left it unchanged" >&2
				return 1
			fi
			echo "report-tui chains already installed at $target"
		else
			# Noclobber also protects a file created after the existence check.
			(set -o noclobber; cat "$chains" >"$target")
			echo "installed report-tui chains to $target"
		fi
	fi

	# The schema and seed files are reference material for type authoring; the
	# binaries embed the seed they need. Only a release archive carries them,
	# as the old installer did.
	if [ ! -f "$root/go.mod" ] && [ -d "$root/schema" ] && [ -d "$root/seed" ]; then
		mkdir -p "$prefix/share/knowledgebase"
		cp -R "$root/schema" "$root/seed" "$prefix/share/knowledgebase/"
	fi

	if ((want_client)) && [ -x "$bindir/knowledgebase-stats" ]; then
		if ! command -v jq >/dev/null 2>&1; then
			echo "note: knowledgebase-stats needs jq 1.7 or later, and no jq is on PATH" >&2
		else
			jq_version=$(jq --version 2>/dev/null)
			case ${jq_version#jq-} in
			1.7* | 1.[89]* | [2-9].*) ;;
			*) echo "note: knowledgebase-stats needs jq 1.7 or later, and this is $jq_version" >&2 ;;
			esac
		fi
	fi

	case ":$PATH:" in
	*":$bindir:"*) ;;
	*) echo "note: $bindir is not on your PATH" >&2 ;;
	esac
}
