# 0028 — The solo core is one binary, one database and one writer; the CLI authors definitions before the admin UI leaves

Status: accepted (2026-12-10)

## Context

The approved solo-first direction replaces the client/server product with one
local binary: one SQLite database, local configuration, no network default and
no account system. The current admin UI is still the richest editor for types,
keys, relations, renderers and emits. Removing it before the CLI can author
the same definitions would remove real capability (decision K1).

This step establishes the local shape and the authoring path. It does not
remove the server, authentication, the admin UI, the cache or the two-binary
packaging; those are later steps in the same rehaul.

## Decision

### One module, one binary

The repository stays one Go module. `knowledgebase` is the solo core and the
default binary. `knowledgebase-server` remains a transitional build in this
step; later steps remove the server command tree from the default product and
ship one local archive. The module split is not repeated: domain, store,
render, check and record code are shared libraries, not a second product.

### One local SQLite file and local configuration

- Data directory: `data.dir`, default `$XDG_DATA_HOME/knowledgebase`.
- Database: `<data.dir>/knowledgebase.sqlite`, created mode `0600` in a
  directory created `0700`.
- Lock: `<data.dir>/knowledgebase.lock`, an advisory `flock` released by the
  kernel when the process exits.
- Settings: `$XDG_CONFIG_HOME/knowledgebase/config.yaml`, laid over by
  `--config`, the environment and flags as before. `KNOWLEDGEBASE_DATA` and
  `--data <dir>` select the data directory; `data.dir` in the settings file
  selects it too.

There is one database file, not a server database plus a client cache. A
database created by a local write is seeded with the built-in types, keys,
checks and aliases; an existing database is migrated in place and its stored
entries are never deleted by this change. A server-created database can be
used as the local database, but the server must be stopped: it holds the same
lock.

### One writer

Every local write takes the data-directory lock before opening the database and
holds it until the write finishes. `knowledgebase-server serve` holds the lock
for its whole life, so a local authoring command refuses beside a running
server instead of interleaving writes. Read commands open the database
read-only, without the lock. SQLite WAL remains, but the product rule is one
writer, not "SQLite will sort it out".

Type and key writes are audited local configuration writes in this step, in the
same style as the admin UI; they are not entry changes and do not enter the
review queue. Entry authoring keeps its existing change path. The local actor
is `local` plus the operating-system user name, so the later oplog can carry
an actor without inventing an account system.

### CLI authoring and the admin mapping

The CLI now covers the definition work the admin UI did:

| Admin UI capability | CLI path |
| --- | --- |
| List and inspect types | `type get [<name>...]` |
| Export a type as YAML | `type get <name> --format yaml` |
| Create or edit a type (fields, key bindings, relations, renderers, emits, check binding, `x-*` extras) | `type set <file|->` with one `kb-type` record or one YAML document; `--if-rev` replaces an existing type |
| Delete a type | `type remove [--yes] <name>...` |
| Preview a type: every published entry revalidates, templates parse | `type set --dry-run`; render a real entry with `entry get --emit` or `render` |
| List and inspect keys | `key get [<name>...]` |
| Create or edit a key (input path, normalisation, pattern, `x-*` extras) | `key set <file|->` with one `kb-key` record; `--if-rev` replaces an existing key |
| Delete a key | `key remove [--yes] <name>...` |
| `x-*` extras on entries | `entry add --extra <name>=<json>` and `entry set <id> x-<name> <json>` or `content.x-<name> <json>`; `entry unset` clears them. Record input already carries extras. |
| Emits (record projections) | Part of the type definition in `type set`; `type set` parses every emit template before saving. `entry get --emit` and `render` preview them on real entries. |

`type set` and `key set` refuse a non-`x-*` unknown member, preserve `x-*`
extras at every level, and validate every published entry of the type or every
entry using the key before writing. A YAML type keeps its extras through
`type get --format yaml` and back. Entry extra values are JSON when the value
parses as JSON and text otherwise; `entry add --extra` accepts both top-level
`x-<name>` and `content.x-<name>`.

The admin UI remains available for checks, settings, backups, import/export
and review while it exists. Those surfaces are not replaced here.

## Consequences

- A solo machine can create its database, author a type, its emit and its
  extras, and read them back without a server, a token or a browser.
- A local write beside a running server fails with a clear "in use" message.
  Stopping the server and retrying is the documented path; there is no second
  writer.
- `type get`/`key get` read the local database when the data directory was
  explicitly selected, or when no server is configured and the local database
  exists. A configured server keeps the transitional client behaviour.
- Type and key changes have no history/undo of their own yet; the store's
  audit row is the record. The review/undo rework is a later step.
- The admin UI can still drop entry extras on an edit until the later extras
  step; the CLI is now the lossless authoring path for those values.
- No table is dropped and no existing entry is deleted. Server/auth/admin
  tables and routes stay until their own step.

## Alternatives

- **Remove the admin UI first and add CLI authoring later.** Rejected by K1:
  it trades a working editor for a smaller line count.
- **Keep the client/server split in the core.** Rejected: the local product
  would keep an HTTP service, token flow and second database no solo user
  needs.
- **Let the CLI open the server's database without the lock.** Rejected: two
  processes writing one SQLite file can interleave migrations and writes.
- **Store type/key edits as changes.** Deferred: the current admin contract is
  an audited configuration write; the solo review/undo rework is a separate
  step and would be redefined here otherwise.
- **Drop `x-*` extras in the YAML authoring form.** Rejected: it would make
  the CLI a lossy editor exactly where the admin UI already lost data.
