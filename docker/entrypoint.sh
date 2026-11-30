#!/bin/sh
# The kb image entrypoint. The slim image (no themis) starts kb-server with
# policy checks disabled unless the operator says otherwise; a full image, or
# a slim one with themis mounted, runs them. A command that names a kb-server
# subcommand is run by kb-server; anything else (kb, sh, ...) is exec'd.
set -eu

if [ -z "${KB_CHECKS_DISABLED:-}" ] && [ ! -x /usr/local/bin/themis ]; then
	export KB_CHECKS_DISABLED=1
fi

case "${1:-}" in
serve | init | seed | token | backup | restore | verify | export | import | healthcheck | version | --version | help | -h | --help | --describe)
	set -- /usr/local/bin/kb-server "$@"
	;;
esac
exec "$@"
