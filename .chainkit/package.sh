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
package_builds=("bin/knowledgebase=./cmd/knowledgebase")
# The schema and seed are reference material for type authoring; the binary
# embeds the seed it needs. The archive is one local binary and its data shape,
# not a container or a client/server pair.
# shellcheck disable=SC2034
package_files=(
	"schema=schema"
	"seed=seed"
	"integrations/report-tui/knowledgebase.yaml=integrations/report-tui/knowledgebase.yaml"
	"README.md=README.md"
	"LICENSE=LICENSE"
)

package_validate() {
	local tag=$1 version=$2 snapshot=$3 source line url sha arch
	# Policy checks use the pinned prosecheck release when it is installed.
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
	local stage=$1 tag=$2 version=$3 arch=$4 got desc
	# knowledgebase-stats is a shell extension, not a Go build, so stamp it here.
	sed "s/^VERSION=0.0.0-dev /VERSION=$version /" extensions/knowledgebase-stats >"$stage/bin/knowledgebase-stats"
	chmod 0755 "$stage/bin/knowledgebase-stats"
	(
		cd "$stage" || return
		sha256sum bin/knowledgebase bin/knowledgebase-stats >SHA256SUMS
	)
	# The built binary reports the stamped version. An archive for another
	# architecture is checked by its embedded string instead of running it.
	if [ "$arch" = "$(go env GOARCH)" ] && [ "$(go env GOOS)" = linux ]; then
		got=$("$stage/bin/knowledgebase" --version)
		case $got in
		*'"kind":"version"'*'"version":"'"$version"'"'*) ;;
		*)
			echo "release.sh: the built knowledgebase --version reports: $got" >&2
			return 1
			;;
		esac
		desc=$("$stage/bin/knowledgebase" --describe)
		case $desc in
		'{"summary":'*) ;;
		*)
			echo "release.sh: the built knowledgebase --describe printed: $desc" >&2
			return 1
			;;
		esac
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
	fi
	# Directories are not data; keep their modes independent of the caller's umask.
	find "$stage" -type d -exec chmod 755 {} +
}

package_usage() {
	cat <<'EOF'
Install knowledgebase

Usage: install.sh [--prefix <dir>] [--report-tui]

Installs the one local knowledgebase binary and the optional
knowledgebase-stats extension to <dir>/bin, or $PREFIX/bin, or
~/.local/bin. From a release archive the prebuilt binary and extension are
copied; from a source tree they are built static with a git describe version.
Prints a note when knowledgebase-stats cannot run because jq 1.7 is missing.
--report-tui also installs the knowledgebase chains in report-tui's chains.d;
an existing different chains file is never overwritten.
EOF
}

# The shared installer sets root before calling this hook.
# shellcheck disable=SC2154
package_install() {
	local prefix=${PREFIX:-$HOME/.local} report_tui=0
	local chains bindir version version_binary tmp config_home jq_version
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

	bindir="$prefix/bin"
	mkdir -p "$bindir"

	# An archive has a prebuilt binary; a source tree has go.mod instead.
	if [ -f "$root/go.mod" ]; then
		chains="$root/integrations/report-tui/knowledgebase.yaml"
		version=$(git -C "$root" describe --tags --always --dirty --match 'v*' 2>/dev/null || echo 0.0.0-dev)
		version=${version#v}
		tmp=$(mktemp -d)
		# shellcheck disable=SC2064
		trap "rm -rf '$tmp'" RETURN
		CGO_ENABLED=0 go -C "$root" build -trimpath \
			-ldflags "-s -w -X github.com/astr4liteEx/knowledgebase/internal/version.Value=$version" \
			-o "$tmp/knowledgebase" ./cmd/knowledgebase
		install -m 0755 "$tmp/knowledgebase" "$bindir/"
		if [ -x "$root/extensions/knowledgebase-stats" ]; then
			sed "s/^VERSION=0.0.0-dev /VERSION=$version /" "$root/extensions/knowledgebase-stats" >"$tmp/knowledgebase-stats"
			install -m 0755 "$tmp/knowledgebase-stats" "$bindir/knowledgebase-stats"
		fi
		echo "built and installed knowledgebase $version to $bindir"
	else
		chains="$root/integrations/report-tui/knowledgebase.yaml"
		[ -x "$root/bin/knowledgebase" ] || { echo "install.sh: missing executable bin/knowledgebase" >&2; return 1; }
		install -m 0755 "$root/bin/knowledgebase" "$bindir/"
		if [ -x "$root/bin/knowledgebase-stats" ]; then
			install -m 0755 "$root/bin/knowledgebase-stats" "$bindir/knowledgebase-stats"
		fi
		version_binary=knowledgebase
		version=$("$bindir/$version_binary" version | head -n 1 | awk '{print $2}')
		echo "installed knowledgebase $version to $bindir (from the release archive)"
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
	# binary embeds the seed it needs. Only a release archive carries them.
	if [ ! -f "$root/go.mod" ] && [ -d "$root/schema" ] && [ -d "$root/seed" ]; then
		mkdir -p "$prefix/share/knowledgebase"
		cp -R "$root/schema" "$root/seed" "$prefix/share/knowledgebase/"
	fi

	if [ -x "$bindir/knowledgebase-stats" ]; then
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
