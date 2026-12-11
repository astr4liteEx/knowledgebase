# knowledgebase

A typed, local knowledge base for report content, scanner correlations and
command cheatsheets.

`knowledgebase` is one local binary and one SQLite database. It has no server,
accounts, tokens, HTTP API or admin UI. It stores types, keys, entries,
revisions, changes and an audit trail in `<data.dir>/knowledgebase.sqlite`
and runs offline by construction.

- **Typed entries.** A type declares fields, key bindings, relations, render
  templates, emits, checks and `x-*` extras. A new kind of knowledge is a
  type, not a code change.
- **Scanner correlation.** `knowledgebase match` turns scanner records or bare
  values into the entries their keys point at, including shared
  `observation` records.
- **Lifecycle belongs elsewhere.** Lifecycle facts are the source platform's;
  assetcheck asks `sources query`, not knowledgebase.
- **Local review.** Entry writes stage an atomic change with a diff and
  checks; `change apply` publishes it or writes nothing; `change undo`
  restores the prior entry or definition from the oplog without rewriting
  history.
- **Search and selection.** The local full-text index answers `search` and
  `--query`; `entry pick` selects one or several entries with a fuzzy picker,
  a line-menu fallback and `--ids` for pipelines.
- **Pipelines first.** JSON Lines when piped, tables on a terminal, report
  `problem` records on stdout, `--describe` on every command and
  `kb-<name>` extensions.
- **No network.** Reads use the local database directly. There is no sync,
  cache or `--offline` switch to think about.

It is not a document editor, a scanner, a report renderer or a multi-tenant
service.

Guides: [type authoring](docs/type-authoring.md), [checks](docs/checks.md),
[backup and restore](docs/backup-restore.md), the
[scanner pipeline](docs/pipeline.md), the
[report-tui chains](docs/report-tui.md), the
[solo migration](docs/solo-migration.md) and the
[dependencies](docs/dependencies.md).

## Install

From a checkout (Go 1.27), build one binary:

```sh
go build ./cmd/knowledgebase
install -m 0755 knowledgebase "$HOME/.local/bin/knowledgebase"
```

From a release archive, the same one binary and its optional
`knowledgebase-stats` extension install with the shared installer:

```sh
bash install.sh --prefix "$HOME/.local" --report-tui
```

The archive also carries `schema/`, `seed/` and the report-tui chains. It has
no server binary and no container files; the data directory is created on the
first write.

## Quick start

The default data directory is `$XDG_DATA_HOME/knowledgebase`. Use `--data` or
`data.dir` in `$XDG_CONFIG_HOME/knowledgebase/config.yaml` to select another
one. The first write creates and seeds `knowledgebase.sqlite`.

```sh
# Inspect and author a type; the first write creates the database.
knowledgebase type get note --format yaml >note.yaml
$EDITOR note.yaml
knowledgebase type set note.yaml
knowledgebase key get cve

# Add an entry, inspect it, then apply the change.
change=$(knowledgebase entry add --type note --title "First note" \
  --field body="A note from the quick start." --wait)
id=$(jq -r .id <<<"$change")
knowledgebase change diff "$id"
knowledgebase change apply "$id"
knowledgebase entry get first-note
knowledgebase change undo "$id"   # restores the prior state
```

Run `knowledgebase tasks` for the task index, and `entry pick --multi` to
select several entries; `entry pick --ids` prints IDs without a terminal.

`entry get`, `render` and `match` read the local database. `entry add`,
`entry set`, `entry unset` and `entry remove` stage changes; `change validate`,
`change check`, `change diff`, `change apply` and `change undo` inspect and
settle them. A change that fails a required check cannot be applied. There is
no reviewer, approval queue, withdraw or force. `entry history`, `entry revert`
and `log` show or restore what was applied.

A local write takes `<data.dir>/knowledgebase.lock`: there is one writer. A
read opens the database read-only and needs no lock.

## Commands

| Command | Purpose |
| --- | --- |
| `type get`, `type new`, `type set`, `type remove` | Read and author type definitions |
| `key get`, `key new`, `key set`, `key remove` | Read and author key definitions |
| `entry get`, `entry history`, `entry fields`, `entry pick` | Read entries, used fields and revisions |
| `entry add`, `entry set`, `entry unset`, `entry remove`, `entry revert` | Stage entry changes |
| `entry extras`, `entry field` | Edit `x-*` extras and optional fields |
| `change get`, `change validate`, `change check`, `change diff`, `change apply` | Stage, inspect and publish local changes |
| `change undo`, `type undo`, `key undo` | Restore the prior state from the oplog |
| `change rescue` | Read pending drafts out of an old client cache without changing it |
| `log`, `status` | Read the changelog and database status |
| `match`, `render`, `search` | Correlate scanner input, render documents and search entries |
| `backup`, `restore`, `verify`, `export`, `import` | Snapshot, move and check the local database |
| `tasks`, `table`, `config`, `version`, `completion`, `help` | Task index, filter records, settings and CLI plumbing |

Every command answers `--describe`; `knowledgebase help --json` lists the
built-ins and extensions on `PATH`.

## Settings

`config get` shows the local settings: `data.dir`, `backup.dir`,
`defaults.emit` and `defaults.format`, plus any `x-*` extras. Set one with
`config set <path> <value>`; the file is at
`$XDG_CONFIG_HOME/knowledgebase/config.yaml`.

## Migration from the server product

An old server database opens as-is at the same data directory. Accounts,
sessions, tokens, OAuth, roles and cache tables are left dormant. Lifecycle
cache/reference tables are gone: migration 0010 drops them because the source
platform owns lifecycle facts. No stored entry is deleted. The client cache is
not imported automatically. A draft that lived only there can be exported
first with `change rescue --from <cache.sqlite>`, which only reads the old
file. See [solo-migration.md](docs/solo-migration.md).

## Exit codes

- `0`: success
- `1`: problems on stdout, such as a validation error or a missing entry
- `2`: usage error
- `3`: a command could not do its work (I/O or database failure)

## Development

```sh
scripts/check.sh
```

The check runs gofmt, module tidiness, vet, staticcheck, the race tests, a
static build, govulncheck and a one-binary archive/install smoke test. Linux
only.
