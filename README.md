<div align="center">

# kb

**A typed, reviewable knowledge base for report content, scanner correlations and command cheatsheets**

[![License: MIT](https://img.shields.io/badge/license-MIT-yellow.svg)](LICENSE)
![Go 1.27](https://img.shields.io/badge/go-1.27-00ADD8?logo=go&logoColor=white)
![Status: implementation](https://img.shields.io/badge/status-implementation-orange)

[Design](.design/README.md) • [Build plan](.build/README.md) • [Glossary](GLOSSARY.md) • [Decisions](docs/adr/)

</div>

> [!IMPORTANT]
> This repository is in implementation, against the locked design in [`.design/`](.design/README.md) and the steps in [`.build/`](.build/README.md). `kb-server` serves the read, change and check API and the admin UI, takes scheduled and manual backups, restores, exports and imports. `kb` logs in, reads, syncs and caches, proposes changes, follows and reviews them, matches scanner records to entries and renders them. Packaging, release and hardening are still to come. Nothing is released yet.

`kb` is a central store for knowledge that other tools reuse: report finding and page text, scanner-to-report correlations, and command cheatsheets for tools such as [navi](https://github.com/denisidoro/navi) and [Arsenal](https://github.com/Orange-Cyberdefense/arsenal). A server holds the data, its admin UI and its review pipeline. A CLI queries it, caches it and proposes changes, and emits records that chain with [rpt](https://github.com/astr4liteEx/rpt), [nessie](https://github.com/astr4liteEx/nessie) and [themis](https://github.com/astr4liteEx/themis).

## What it will be

- **Typed entries, not fixed tables.** An entry's type declares its fields, lookup keys, links, output templates and record projections. A new kind of knowledge is a type definition, not a code change.
- **Scanner-agnostic correlation.** Global keys such as `nessus.plugin_id` and `cve` map scanner output to entries. `kb match` groups a stream of scanner records and emits report findings, with hosts and ports carried into targets.
- **Review before publication.** Every entry change is an atomic proposal with a diff, staged checks (schema, links, spelling, secrets and custom commands), approval and a full audit history. Force exists, but structural validity never bends.
- **A CLI that behaves in pipelines.** JSON Lines when piped, tables on a terminal, rpt `problem` records on stdout, exit codes that distinguish usage from failure, `--describe` for every command, and `kb-<name>` extensions.
- **Offline reads when asked.** A local SQLite cache, an explicit `kb sync`, and pending proposals that stay visible in your own store until they are approved, rejected or superseded.

## Repository map

```text
cmd/kb/             the client
cmd/kb-server/      the server
internal/           domain, rendering, storage, checks, API, cache, CLI
web/                embedded admin UI
schema/             JSON Schemas for the records the tools exchange
seed/               built-in types, keys and demo entries
extensions/         starter kb-<name> extensions
.design/            the locked design
.build/             the implementation plan and status
docs/adr/           hard-to-reverse decisions
```

## Client

`kb` reads a `kb-server` online by default, writing what it reads through to
a local SQLite cache, and reads that cache alone with `--offline`. Records go
to stdout as JSON Lines when piped and as tables or detail views on a
terminal.

| Command | Does |
| --- | --- |
| `kb server login [--url <url>] [--token-file <file>]` | Checks the server and the token, then remembers both (the token in a `0600` file, never in argv or settings) |
| `kb server info` / `kb server logout` | Shows the server and who you are; forgets the token |
| `kb sync [--full]` | Brings the cache up to date in resumable batches; `--full` rebuilds it |
| `kb entry get [<id\|slug>...]` | Reads entries, or selects them with `--type`, `--tag`, `--key`, `--query`, `--sort` and `--limit`; `--emit finding` projects them; your own pending entries are included and marked (`--published-only` leaves them out) |
| `kb entry add`, `set`, `unset`, `remove`, `revert` | Proposes changes: new entries from records or flags, one value, cleared fields, removals with `--cleanup`, and a revert to a revision |
| `kb change get` | Lists your changes, the review queue (`--review`) or every author's (`--all`); one change in detail with its diff and checks |
| `kb change withdraw`, `recheck`, `approve`, `reject`, `force` | Stops, re-runs, approves, rejects or forces a change; force needs the scope and a reason |
| `kb match --key <name> --type <t> [--emit finding]` | Turns scanner records or bare values into the entries their keys point at, with every matching input for an emit; your pending entries are included and marked |
| `kb render [<id\|slug>...] [--format navi\|arsenal\|json] [--out <file>]` | Renders selected entries with a type's templates, concatenating entry documents or writing one selection document; `--json` gives records and `--out` writes atomically |
| `kb entry history <id\|slug>` | Lists an entry's revisions |
| `kb type get`, `kb key get` | Print type and key definitions |
| `kb log [--since 7d]` | Prints the changelog of applied changes |
| `kb status` | Shows the server's health, the cache's cursor and age, and pending changes |
| `kb cache verify` / `kb cache clear` | Checks and empties the cache; never drops pending changes quietly |
| `kb stats` (extension) | Counts entries by type and tag from `kb entry get --json`; the starter `kb-<name>` extension |

```sh
kb server login --url https://kb.example.test
kb sync
kb entry get --type report-finding --tag web
kb entry get --offline --query "remediation" --json | jq -r .slug

kb entry set --wait reflected-xss content.remediation "Encode output in context."
kb change get                       # ready, blocked or still checking
kb change approve chg_... --note "clearer"
kb sync                             # the overlay becomes the published entry

kb render --type command --format navi > commands.cheat
kb render --type command --format arsenal --out commands.yml
cat results.jsonl | kb match --key nessus.plugin_id --type report-finding --emit finding
```

An unreachable server is exit 3 with a hint, never a silent fall back to the
cache; `--offline` says how old the cache is. A cache belongs to one server
URL: point `kb` at another and it refuses the cache until `kb cache clear`.
A proposal is validated locally against the cached type and sent with a base
revision and a client-generated change ID; an applied change arrives on the
next `kb sync`, and a rejected one keeps its reason in `kb change get`. See
[10 — CLI](.design/10-cli.md) and
[11 — Client cache and sync](.design/11-client-cache-and-sync.md).

## Server operations

`kb-server` holds a lock on its data directory while it serves. The commands
that only read the database are safe beside it; the ones that write it refuse
to run until the server stops.

| Command | Does | Beside a running server |
| --- | --- | --- |
| `kb-server backup now` | Takes a verified `VACUUM INTO` snapshot with a SHA-256 sidecar, prunes to `backup.keep` and runs `backup.after` | yes (read-only) |
| `kb-server backup list` | Lists the backups in the backup directory | yes |
| `kb-server backup verify [name\|path]...` | Checks each backup's sidecar hash and integrity | yes |
| `kb-server verify` | Checks the live database's schema and integrity | yes (read-only) |
| `kb-server export [--out file]` | Writes the JSON Lines export: header, types, keys, published entries | yes (read-only) |
| `kb-server restore --from file --data dir` | Verifies a backup and puts it in place, keeping the old database | no |
| `kb-server import [--dry-run] <file\|->` | Imports an export, all or nothing | no (use `POST /api/v1/import`) |

The admin UI's Settings page edits the backup schedule and check defaults,
takes and downloads backups, and links the export and import pages. A backup
is the database; an export is records for portability and review. See
[13 — Operations](.design/13-operations.md).

## Development

The toolchain is Go 1.27. From the repository root:

```sh
scripts/check.sh
```

At this stage the script checks formatting, module and tools tidiness, vet, staticcheck, govulncheck, race tests, the domain schema and golden tests, the render goldens and seeded types, the SQLite store tests, the HTTP API and OpenAPI route tests, the change pipeline, the check runner, the admin UI pages, permissions, CSRF and page goldens, backups, restore drills, the export golden and import round trips, settings, the client's cache, sync, read, write and review commands, `kb match` and `kb render` with the Nessus-to-rpt pipeline and their goldens, the starter `kb-stats` extension, a pseudo-terminal login, and a static build of both binaries with the client's conformance basics. Later steps add the container and release smoke tests and the conformance pass.

## Status

The next work is build step 13 in [`.build/README.md`](.build/README.md). The design is the source of truth for behaviour; the build plan is the source of truth for order and acceptance.
