<div align="center">

# knowledgebase

**A typed, reviewable knowledge base for report content, scanner correlations and command cheatsheets**

[![License: MIT](https://img.shields.io/badge/license-MIT-yellow.svg)](LICENSE)
![Go 1.27](https://img.shields.io/badge/go-1.27-00ADD8?logo=go&logoColor=white)
![Status: v0.1](https://img.shields.io/badge/status-v0.1-orange)

[Overview](#overview) • [Install](#install) • [Quick start](#quick-start) • [Commands](#commands) • [Records](#records) • [Extensions](#extensions) • [Settings](#settings) • [Exit codes](#exit-codes) • [Recipes](#recipes) • [Development](#development)

</div>

## Overview

`knowledgebase` is a central store for knowledge that other tools reuse: report finding
and page text, scanner-to-report correlations, and command cheatsheets for
tools such as [navi](https://github.com/denisidoro/navi) and
[Arsenal](https://github.com/Orange-Cyberdefense/arsenal). `knowledgebase-server` holds
the data, its admin UI and its review pipeline. `knowledgebase` reads and caches it,
proposes changes, reviews them, matches scanner records and renders
documents.

This is v0.1: a single server process with one SQLite database, one admin UI,
and static Linux client binaries. The solo-core rehaul adds the local
definition path first: one `knowledgebase` binary can open one local SQLite
file, with no server, token or cache, and author type and key definitions.
Entry changes still use the server until the later rehaul steps remove it.

- **Typed entries, not fixed tables.** A type declares fields, keys, links,
  render templates and record projections. A new kind of knowledge is a
  type definition, not a code change.
- **Scanner-agnostic correlation.** Global keys such as `nessus.plugin_id`
  and `cve` map scanner records to entries. `knowledgebase match` groups a stream of
  results and emits report findings with hosts and ports carried into targets.
  Shared `observation` records choose their key from `scanner` and read
  `check_id`, so a scanner-neutral stream needs no `--key`.
- **Review before publication.** Every entry change is an atomic proposal
  with a diff, staged checks, approval and an audit history. Force exists,
  but structural validity never bends.
- **Pipelines first.** JSON Lines when piped, tables on a terminal, report
  `problem` records on stdout, `--describe` on every command, and
  `kb-<name>` extensions.
- **Offline reads when asked.** A local SQLite cache, an explicit `knowledgebase sync`,
  and pending proposals that stay visible until they are approved or rejected.
- **Lifecycle evidence.** `knowledgebase lifecycle get` says when a switch or
  firewall stops being supported. The server, when its operator enables it,
  gets the dates from [eol.network](https://eol.network) and caches them for
  the team. An independently enabled software dataset provides release
  lifecycle evidence through structured, locally correlated queries.

It is not a document editor, a scanner, a report renderer or a multi-tenant
service. It stores reusable content and the decisions around it.

Guides: [type authoring](docs/type-authoring.md), [checks](docs/checks.md),
[deployment](docs/deployment.md), [backup and restore](docs/backup-restore.md),
[API](docs/api.md), the [scanner pipeline](docs/pipeline.md), the
[report-tui chains](docs/report-tui.md), [proxy cookies](docs/proxy-cookies.md),
[lifecycle lookups](docs/lifecycle.md) and the
[dependencies](docs/dependencies.md).

## Install

**From a release.** Download the archive for Linux amd64 or arm64, check it
against `SHA256SUMS`, and run the installer:

```sh
version=0.1.0
arch=$(uname -m)
case "$arch" in
  x86_64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) echo "unsupported architecture: $arch" >&2; exit 1 ;;
esac
curl -fsSLO "https://github.com/astr4liteEx/knowledgebase/releases/download/v${version}/kb_${version}_linux_${arch}.tar.gz"
tar -xzf "kb_${version}_linux_${arch}.tar.gz"
cd "kb_${version}_linux_${arch}"
sha256sum --check SHA256SUMS
bash install.sh --prefix "$HOME/.local"
```

By default, `install.sh` copies both `knowledgebase` and `knowledgebase-server`, plus the starter
`knowledgebase-stats` extension, to `<prefix>/bin` (`~/.local/bin` by default). To install
only one side, use either option with the release installer or the source
installer:

```sh
bash install.sh --client-only          # knowledgebase and knowledgebase-stats
bash install.sh --server-only          # knowledgebase-server
```

An unselected binary already in the prefix is left untouched. The client
installer prints a note when `jq` 1.7 or later is missing, because `knowledgebase-stats`
needs it at run time. Add `--report-tui` to a client or default install to include
the optional report-tui chains; a different existing `chains.d/knowledgebase.yaml` is left
untouched.

**From source** (Go 1.27):

```sh
git clone https://github.com/astr4liteEx/knowledgebase
cd knowledgebase
scripts/install.sh --prefix "$HOME/.local"
```

The source installer builds the selected binaries static with a `git describe`
version. It installs `knowledgebase-stats` when the client is selected. For example:

```sh
scripts/install.sh --client-only --report-tui
scripts/install.sh --server-only --prefix /opt/knowledgebase
```

To build both binaries without installing:

```sh
go build ./cmd/knowledgebase ./cmd/knowledgebase-server
```

**Shell completion.** `knowledgebase` prints a script that calls `knowledgebase __complete` on each
tab. It completes commands, flags, types, keys, tags, entries, change IDs,
formats, emits and file names from the local cache.

```sh
eval "$(knowledgebase completion bash)"          # in ~/.bashrc
eval "$(knowledgebase completion zsh)"           # after compinit, in ~/.zshrc
knowledgebase completion fish | source           # in ~/.config/fish/config.fish
```

## Quick start

The server runs in one container. It needs a long random admin token; the
server refuses to start without one. Generate a token with the shape
`kb_<8 characters>_<secret>` and write it to `.env`, so it is never in a
shell history or in argv:

```sh
cp .env.example .env
token=$(printf 'kb_%s_%s' "$(openssl rand -hex 4)" "$(openssl rand -hex 24)")
sed -i "s/^KNOWLEDGEBASE_ADMIN_TOKEN=.*/KNOWLEDGEBASE_ADMIN_TOKEN=$token/" .env
unset token
docker compose up -d
docker compose ps
```

The first start creates the admin token from `KNOWLEDGEBASE_ADMIN_TOKEN`, seeds the
built-in types, keys and checks, and takes a backup schedule from
`config.yaml`. The image tag is pinned to `0.1.0`; this compose file builds
it from the tree. The full image bundles the pinned `prosecheck` and its
backends. Use `WITH_CHECKS=0` in `.env` for the slim image, which starts with
policy checks disabled and says so in the log, the admin UI and
`GET /api/v1/info`. A release archive uses a compose file without the build
section and pulls the same pinned image.

Log the client in with the same token, without putting it in argv:

```sh
mkdir -p "$HOME/.config/knowledgebase"
grep '^KNOWLEDGEBASE_ADMIN_TOKEN=' .env | cut -d= -f2- >"$HOME/.config/knowledgebase/admin.token"
chmod 600 "$HOME/.config/knowledgebase/admin.token"
knowledgebase server login --url http://localhost:8080 --token-file "$HOME/.config/knowledgebase/admin.token"
knowledgebase sync
knowledgebase status
```

When upgrading an older cache, stop older knowledgebase processes sharing it. knowledgebase may ask
for a one-time `knowledgebase sync --full` to discard type and key definitions deleted
before the upgrade; pending changes are preserved. Update the server too:
older servers cannot report those deletions incrementally.

Add a note, review it and sync the published entry:

The examples use `jq` for the records. The quick start's propose step needs
the full image (or a slim image with checks deliberately off):

```sh
change=$(knowledgebase entry add --type note --title "First note" \
  --field body="A note from the quick start." --wait)
id=$(jq -r .id <<<"$change")
knowledgebase change approve "$id" --note "first note"
knowledgebase sync
knowledgebase entry get first-note
```

The admin UI is at <http://localhost:8080/admin/>; sign in with the same
token. For a local server and client without a container, run
`scripts/dev.sh`.

### Local authoring without a server

`knowledgebase` can read and author type and key definitions in one local
SQLite database. Set `data.dir` in the settings file or pass `--data <dir>`.
On a fresh machine, start from a YAML file such as `seed/types/note.yaml` and
run `type set` once; the first write creates and seeds the database, and later
`type get` reads it.

```sh
data="$HOME/.local/share/knowledgebase"
knowledgebase --data "$data" type get note --format yaml >note.yaml
# edit note.yaml, then check and save it
knowledgebase --data "$data" type set --dry-run note.yaml
rev=$(knowledgebase --data "$data" type get note | jq -r .rev)
knowledgebase --data "$data" type set note.yaml --if-rev "$rev"
knowledgebase --data "$data" key get cve >cve.json
# edit cve.json, then
knowledgebase --data "$data" key set cve.json --if-rev <current rev>
```

The database is `<data.dir>/knowledgebase.sqlite`; the first write creates and
seeds it with the built-in definitions. A write takes
`<data.dir>/knowledgebase.lock`, so stop a running server on the same
directory first: there is one writer. `type set` takes one YAML document or
one `kb-type` record, preserves `x-*` extras at every level, revalidates every
published entry and parses every renderer and emit template. `key set` takes
one `kb-key` record. `type remove` and `key remove` refuse while entries or
bindings use the definition. Entry extras use the change path:
`entry add --extra x-name='<json>'` or `entry set <id> x-name <json>`; entry
changes still need the server in this step.

## Commands

### Client

`knowledgebase` reads a `knowledgebase-server` online by default and writes what it reads through to
a local SQLite cache. `--offline` reads the cache alone. Records go to stdout
as JSON Lines when piped and as tables or detail views on a terminal.

| Command | Does |
| --- | --- |
| `knowledgebase server login [--url <url>] [--token-file <file>] [--cookie\|--cookie-file <file>]` | Checks the server and token, then remembers them; optional proxy cookies go in a private file |
| `knowledgebase server info` / `knowledgebase server logout` | Shows the server and who you are; forgets the token and saved proxy cookies |
| `knowledgebase sync [--full] [--watch]` | Brings the cache up to date in resumable batches; `--full` rebuilds it; `--watch` keeps it current until interrupted |
| `knowledgebase entry get [<id\|slug>...]` | Reads entries, or selects them with `--type`, `--tag`, `--key`, `--query`, `--sort` and `--limit`; `--emit finding` projects them; your pending entries are included and marked |
| `knowledgebase entry pick` | Interactively chooses one entry from the server or, with `--offline`, the cache; supports the same filters and emits |
| `knowledgebase entry add`, `set`, `unset`, `remove`, `revert` | Proposes changes: new entries from records or flags, one value, cleared fields, removals with `--cleanup`, and a revert to a revision |
| `knowledgebase change get` | Lists your changes, the review queue (`--review`) or every author's (`--all`); one change in detail with its diff and checks |
| `knowledgebase change withdraw`, `recheck`, `approve`, `reject`, `force` | Stops, re-runs, approves, rejects or forces a change; force needs the scope and a reason |
| `knowledgebase match [--key <name>] --type <t> [--emit finding]` | Turns scanner records or bare values into the entries their keys point at, with every matching input for an emit; observations choose their key from `scanner` |
| `knowledgebase render [<id\|slug>...] [--format navi\|arsenal\|json] [--out <file>]` | Renders selected entries with a type's templates; entry scope concatenates documents, selection scope writes one document |
| `knowledgebase entry history <id\|slug>` | Lists an entry's revisions |
| `knowledgebase type get`, `key get` | Prints type and key definitions; with `--data`/`data.dir` reads the local database, and `type get --format yaml` prints the authoring form |
| `knowledgebase type set`, `type remove` | Creates or replaces a type from YAML or a `kb-type` record (`--if-rev`), or deletes an unused one; local, audited and validation-first |
| `knowledgebase key set`, `key remove` | Creates or replaces a key definition from a `kb-key` record (`--if-rev`), or deletes an unused one; local and audited |
| `knowledgebase entry add --extra`, `entry set <id> x-*` | Authors entry `x-*` extras through the normal change path |
| `knowledgebase lifecycle get [--vendor <vendor>] [<model>...]` | Looks up when hardware products stop being sold and supported, from the server's cache or eol.network; see [`docs/lifecycle.md`](docs/lifecycle.md) |
| `knowledgebase lifecycle get --queries-jsonl` | Answers structured hardware and software lifecycle queries, keeping correlation IDs local |
| `knowledgebase log [--since 7d]` | Prints the changelog of applied changes |
| `knowledgebase status` | Shows the server's health, the cache cursor and age, and pending changes |
| `knowledgebase cache verify` / `knowledgebase cache clear` | Checks and empties the cache; never drops pending changes quietly |
| `knowledgebase completion bash\|zsh\|fish` | Prints a shell completion script |
| `knowledgebase config get`, `set`, `unset` | Reads and edits the client settings file, keeping comments and `x-*` keys |
| `knowledgebase stats` (extension) | Counts entries by type and tag; the starter `kb-<name>` extension |

### Server

`knowledgebase-server` holds a lock on its data directory while it serves. Commands that
only read the database are safe beside it; commands that write it refuse to
run until the server stops.

| Command | Does | Beside a running server |
| --- | --- | --- |
| `knowledgebase-server serve` | Serves the API and admin UI | — |
| `knowledgebase-server init` | Creates the first admin token and seeds built-in definitions | no |
| `knowledgebase-server seed` | Seeds the built-in types, keys and checks | no |
| `knowledgebase-server token create\|revoke` | Creates or revokes a token; a created token is shown once. Use the UI or API while serving | no |
| `knowledgebase-server token list` | Lists token metadata without secrets | yes |
| `knowledgebase-server backup now` | Takes a verified `VACUUM INTO` snapshot with a SHA-256 sidecar and prunes old backups | yes |
| `knowledgebase-server backup list` / `backup verify` | Lists backups, or checks sidecars and integrity | yes |
| `knowledgebase-server verify` | Checks the live database schema and integrity | yes |
| `knowledgebase-server export [--out file]` | Writes the JSON Lines export: header, types, keys, published entries | yes |
| `knowledgebase-server restore --from file --data dir` | Verifies a backup and puts it in place, keeping the old database | no |
| `knowledgebase-server import [--dry-run] <file\|->` | Imports an export, all or nothing | no |
| `knowledgebase-server healthcheck --url url` | Checks `/readyz`, for containers and monitoring | yes |

## Records

Every record is one JSON object on one line with `kind` and `schema_version`.
An entry looks like this:

```json
{"kind":"kb-entry","schema_version":1,"id":"kb_01jd0000000000000000000201","type":"report-finding","slug":"reflected-xss","title":"Reflected cross-site scripting","summary":"User input is reflected in the response without encoding.","content":{"severity":"high","description":"User-controlled input is reflected without encoding.","remediation":"Encode output for the context it lands in.","poc":"Send a parameter containing a script tag."},"tags":["web","xss"],"keys":{"nessus.plugin_id":["11219"],"cve":["CVE-2024-0001"]},"links":[],"rev":"sha256:…","created_at":"2026-11-30T12:00:00Z","updated_at":"2026-11-30T12:00:00Z","status":"published"}
```

- `id` is a client-generated `kb_<ULID>` and never changes.
- `slug` is globally unique, immutable and used by links and commands.
- `type` names a type definition; `content` holds that type's fields.
- `keys` maps lookup keys to values; `knowledgebase match` uses them.
- `links` records relations to other entries.
- `rev` is the content hash a write must name as its base revision.
- `x-*` members and unknown fields are preserved.

`kb-change`, `kb-problem`, `kb-entry` and the other kinds are in
[`schema/`](schema/) and [`.design/03-domain-model.md`](.design/03-domain-model.md).

## Extensions

`knowledgebase <name>` runs the first `kb-<name>` on `PATH` when no built-in matches.
Built-ins win. Arguments pass unchanged; stdin, stdout, stderr and the exit
code are the extension's. `KNOWLEDGEBASE_BIN` points at the running `knowledgebase`. Every extension
answers `--describe` and `--help`; one that declares `"output":"records"` has
its records drawn as knowledgebase tables on a terminal.

`knowledgebase-stats` ships as the template. It reads `kb-entry` records, counts entries
by type and tag, needs bash and jq 1.7, and refuses a terminal stdin:

```sh
knowledgebase entry get --json | knowledgebase stats
knowledgebase entry get --type report-finding --json | knowledgebase stats --json
knowledgebase stats entries.jsonl
```

`knowledgebase help` lists built-ins and every extension it finds, and the installer puts
`knowledgebase-stats` on `PATH` beside `knowledgebase`.

## Settings

### Client

The client settings file is `$XDG_CONFIG_HOME/knowledgebase/config.yaml` (usually
`~/.config/knowledgebase/config.yaml`). `knowledgebase config set` writes it through the YAML tree,
so comments and unknown `x-*` keys survive.

```yaml
data:
  dir: ~/.local/share/knowledgebase
server:
  url: https://kb.example.ts.net
  token_file: ~/.config/knowledgebase/token
  cookie_file: ""         # set by login --cookie or --cookie-file
  cookie_url: ""          # URL the saved cookies are bound to
  cookie_managed: false   # whether knowledgebase owns the cookie file
  ca_file: ""
cache:
  path: ~/.local/share/knowledgebase/cache.sqlite
defaults:
  emit: kb-entry
  format: ""
network:
  timeout: 30s
  retry_reads: false
```

| Environment variable | Meaning |
| --- | --- |
| `KNOWLEDGEBASE_DATA` | Local data directory for `data.dir`, overridden by `--data` |
| `KNOWLEDGEBASE_URL` | Server URL, overridden by `--server` |
| `KNOWLEDGEBASE_TOKEN` | Token value; wins over the configured token file, but not `--token-file` |
| `KNOWLEDGEBASE_TOKEN_FILE` | Token file, default `~/.config/knowledgebase/token` |
| `KNOWLEDGEBASE_COOKIE` | Proxy Cookie header value; wins over the configured cookie file |
| `KNOWLEDGEBASE_COOKIE_FILE` | Proxy Cookie header file, mode `0600` |
| `KNOWLEDGEBASE_CONFIG` | Client settings file in place of the XDG file |
| `KNOWLEDGEBASE_CACHE` | Cache database in place of the XDG path |
| `KNOWLEDGEBASE_TIMEOUT` | Request timeout, such as `30s` |

A token or cookie file readable by group or others is refused, with the
`chmod 600` that fixes it. Credentials are never read from argv or printed.
For a Pangolin-protected server, run `knowledgebase server login --url <url> --cookie`
and paste the proxy Cookie header when prompted. See
[proxy cookies](docs/proxy-cookies.md) for file-based login and expiry.

### Server

`knowledgebase-server` reads `/etc/knowledgebase/config.yaml` unless `--config` or `KNOWLEDGEBASE_CONFIG` names
another file. The file is optional; unknown keys are errors except `x-*`.

```yaml
listen: 127.0.0.1:8080
base_url: https://kb.example.ts.net
data_dir: /data
log:
  level: info
  format: text
limits:
  request_body: 32MiB
checks:
  workers: 2
  timeout: 120s
  change_budget: 10m
  disabled: false
backup:
  enabled: true
  dir: /backups
  every: 24h
  keep: 14
  on_start: false
  after: ""
lifecycle:
  enabled: false
  software_enabled: false
  user_agent: lifecycle-lookup/1.0
```

| Environment variable | Meaning |
| --- | --- |
| `KNOWLEDGEBASE_CONFIG` | Configuration file in place of `/etc/knowledgebase/config.yaml` |
| `KNOWLEDGEBASE_LISTEN` | Listen address |
| `KNOWLEDGEBASE_BASE_URL` | Public URL used for links and secure cookies |
| `KNOWLEDGEBASE_DATA_DIR` | Data directory |
| `KNOWLEDGEBASE_LOG_LEVEL`, `KNOWLEDGEBASE_LOG_FORMAT` | `debug`, `info`, `warn`, `error`; `text` or `json` |
| `KNOWLEDGEBASE_LIMITS_REQUEST_BODY` | Largest API request, such as `32MiB` |
| `KNOWLEDGEBASE_CHECKS_DISABLED` | `1` records one skipped check per change instead of running policy checks |
| `KNOWLEDGEBASE_ADMIN_TOKEN` | First admin token, used only when no admin exists |
| `KNOWLEDGEBASE_ADMIN_TOKEN_FILE` | File holding the first admin token |
| `KNOWLEDGEBASE_LIFECYCLE_ENABLED` | Explicitly enable hardware lifecycle lookups at eol.network |
| `KNOWLEDGEBASE_LIFECYCLE_SOFTWARE_ENABLED` | Independently enable the endoflife.date software dataset |
| `KNOWLEDGEBASE_LIFECYCLE_USER_AGENT` | How the server names itself to lifecycle sources |
| `KNOWLEDGEBASE_LIFECYCLE_API_KEY` | Optional eol.network key, environment only |

Application settings (backup schedule, check defaults) live in the database
and are edited in the admin UI. Process settings (listen, data directory, log
format, disabled checks) come from the file, the environment and flags and
need a restart. The UI and `GET /api/v1/settings` name each value's source.
See [`docs/deployment.md`](docs/deployment.md).

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | Success; warnings may have been reported |
| 1 | Problems in the data or the request: unknown ID, stale revision, blocked change, missing entry |
| 2 | Usage error only |
| 3 | Couldn't do the work: server unreachable, cache unreadable, timeout, check infrastructure failure |
| 126 | An extension couldn't start |
| 128+n | An extension was killed by signal `n` |

`knowledgebase match` passes upstream `problem` records on unchanged and exits by its own
result. With missing entries it exits 0 and prints a summary; `--require-all`
makes it 1. `knowledgebase entry add --wait` exits 0 when checks pass and the change is
`ready` or already `applied`; blocked, failed, rejected, withdrawn and stale
exit 1. Without `--wait`, `knowledgebase change get` prints what it found and exits 0;
scripts test the `status` member with `jq`.

## Recipes

**Choose an entry.**

```sh
knowledgebase entry pick --type report-finding
knowledgebase --offline entry pick --type command
knowledgebase entry pick --type report-finding --published-only --emit finding > finding.jsonl
```

Type `/` and search words to filter the menu, `n` or `p` to turn pages, and
the displayed number to select. `q` cancels. The menu uses terminal stdin and
stderr, so the selected record can go to a pipe or file. It needs no fzf.

**Find every web finding and its scanner key.**

```sh
knowledgebase entry get --type report-finding --tag web --json |
  jq -c '{slug, severity: .content.severity, nessus: .keys["nessus.plugin_id"]}'
```

**Turn Nessus results into report findings.**

```sh
knowledgebase match --key nessus.plugin_id --type report-finding --emit finding --dedupe \
  results.jsonl > findings.jsonl &&
  report scope match < findings.jsonl > findings-scoped.jsonl &&
  report finding add < findings-scoped.jsonl
```

The fixture in [`docs/nessus-results.jsonl`](docs/nessus-results.jsonl)
uses documentation addresses only. `knowledgebase match` groups repeated plugin IDs into
one finding and carries targets and nested `x-kb` provenance. Port zero and
protocols other than `tcp` and `udp` are omitted; `report scope match` maps targets
to the report's scope. This requires an report version that accepts nested extra
members, not report v0.2.0. See [the pipeline guide](docs/pipeline.md) and
[the report-tui guide](docs/report-tui.md).

**Find unsupported hardware in an inventory.**

```sh
jq .model inventory.jsonl | knowledgebase lifecycle get |
  jq -c 'select(.status == "end_of_life" and .match == "exact") | {query, end_of_support, link: .source.url}'
```

A model with no record is a warning, not proof of support. Confirm a date in
the vendor's notice before you report it.

**Export cheat sheets.**

```sh
knowledgebase render --type command --format navi > commands.cheat
knowledgebase render --type command --tag git --format arsenal --out git.yml
```

**Back up before an upgrade.**

```sh
knowledgebase-server backup now --dir /backups
knowledgebase-server backup verify --dir /backups
```

**Check a change without waiting for a reviewer.**

```sh
knowledgebase entry set --wait reflected-xss content.remediation "Encode output in context."
knowledgebase change get --checks
```

## Development

The toolchain is Go 1.27 and Docker. From the repository root:

```sh
scripts/check.sh
```

`scripts/check.sh` is CI: formatting, module tidiness, vet, staticcheck,
govulncheck, race tests, schema and golden tests, the store and API suites,
the change and check pipelines, the admin UI pages and permissions, backups
and restore drills, the export/import round trip, the client cache, sync,
reads, writes and review commands, `knowledgebase match` and `knowledgebase render` with the
Nessus-to-report pipeline, the starter extension, a local client/server
end-to-end flow, a static build of both
binaries, and the [dependency licence](docs/dependencies.md) inventory. A
missing audit tool fails the run.

Other entry points:

```sh
scripts/dev.sh                  # local server with built-in definitions and a client home
scripts/container-smoke.sh      # the compose login → propose → approve → backup flow
scripts/release.sh --snapshot   # reproducible archives for the current tree
scripts/release.sh              # archives for the v* tag on HEAD
scripts/release.sh --images     # the same, plus local full and slim images
```

Archives default to `dist/`; `--output DIR` writes to a fresh directory. The
release script refuses existing archive files rather than replacing them.

The container jobs in `.github/workflows/ci.yml` build both images, run the
compose smoke test, and check that the slim image reports disabled checks.
The release workflow builds the archives and the multi-arch full and slim
images for a `v*` tag.

## Status

Steps 01–13 and 15–16 of [`.build/README.md`](.build/README.md) are
complete: v0.1 is packaged as a container and release archives, with CI,
guides, GitHub accounts and live updates. AI-assisted drafting, the local
MCP server and the product demo were removed. Step 14's hardening and release
pass is next. The design in [`.design/`](.design/README.md) distinguishes
current behaviour from planned additions; the build plan is the source of
truth for order and acceptance.
