#!/bin/sh
# The knowledgebase image entrypoint. The slim image (no prosecheck) starts knowledgebase-server with
# policy checks disabled unless the operator says otherwise; a full image, or
# a slim one with prosecheck mounted, runs them. A command that names a knowledgebase-server
# subcommand is run by knowledgebase-server; anything else (knowledgebase, sh, ...) is exec'd.
set -eu

if [ -z "${KNOWLEDGEBASE_CHECKS_DISABLED:-}" ] && [ ! -x /usr/local/bin/prosecheck ]; then
	export KNOWLEDGEBASE_CHECKS_DISABLED=1
fi

case "${1:-}" in
serve | init | seed | token | backup | restore | verify | export | import | healthcheck | version | --version | help | -h | --help | --describe)
	set -- /usr/local/bin/knowledgebase-server "$@"
	;;
esac
exec "$@"
