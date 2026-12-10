# 0006 — SQLite is the store

Status: accepted (2026-11-28)

## Context

One admin hosts the server for a handful of clients on a tailnet. The data is
small (thousands of entries and changes, text only). Backups must be simple
and restorable. The server runs in one container with a volume.

## Decision

SQLite with WAL, foreign keys on, a single writer and `modernc.org/sqlite`
(pure Go, CGO-free). Migrations are embedded and applied on start, after a
pre-migration backup. Backups use `VACUUM INTO` plus an integrity check.
FTS5 powers search, with a `LIKE` fallback if the driver build lacks it.

## Alternatives

- **PostgreSQL.** Better concurrency and operations at scale, but adds a
  service, credentials, backup tooling and container complexity for a
  single-admin tool. The API and store interfaces leave a future move open.
- **Files plus JSON indexes.** Easy to inspect, but links, revisions, search
  and atomic batches become application code.
- **An embedded key-value store (bbolt).** Fast, but no SQL queries, FTS or
  backup story as good as SQLite's.

## Consequences

- One server process only. Do not run two replicas against one database.
- Long writes (a large change, a backup) block other writers briefly; WAL
  keeps readers working.
- The database and its backups are the unit of disaster recovery. JSONL
  export is for portability, not the primary backup.
- If multi-instance or heavy concurrency is needed, a Postgres store is a new
  ADR and a new implementation behind the store interface, not a tweak.

## Amended 2026-11-29

Build step 08 makes the single writer a lock, not only a rule. `knowledgebase-server
serve` holds an exclusive advisory lock on `<data>/knowledgebase.lock` for its whole
life. `init`, `restore` and `import` take it and refuse to run beside a
server; it is also the migration lock. Commands that only read (`backup now`,
`backup list`, `backup verify`, `verify`, `export`) open the database
read-only and run beside the server. A command that writes without the lock
(`token`) refuses a schema that needs a migration.

The pre-migration backup is a verified `VACUUM INTO` snapshot named
`kb-<time>-pre-migration-<from>-to-<to>.sqlite` in the backup directory. If
it fails, the database is not migrated and the server does not start.
Retention never deletes it. A database newer than the binary is refused.
`serve` runs `PRAGMA integrity_check` before it serves and refuses a damaged
database.

We considered detecting a running server by its WAL files or its listen
address. We rejected both: a crash leaves the files, and the address comes
from configuration the offline command may not share.

Consequences:

- Two servers cannot share a data directory by mistake.
- The lock is advisory and Linux-only (flock); knowledgebase-server ships for Linux.

## Amended 2026-12-01

The exception for `token` writes above contradicts the single-writer rule and
bypasses in-process access invalidations. `token create` and `token revoke`
now take the data directory lock and refuse beside a server; they do not
create or migrate a database. While the server runs, admins manage tokens
through the UI or API instead. `token list` opens the existing database
read-only and remains safe beside the server. All three refuse a schema that
is not current. `seed` is also an offline writer and takes the lock.

The search index uses stable integer IDs mapped to entry IDs, so replacing an
FTS row does not scan the whole index. These IDs are explicit SQLite integer
primary keys rather than implicit entry rowids: `VACUUM INTO` may renumber
implicit rowids when making a backup. Migration records a rebuild marker;
the server rebuilds the optional FTS index transactionally from published
entries before using it. A failed or unavailable rebuild leaves the marker
in place and read-only opens use the LIKE fallback until it succeeds.

Before creating a missing database or taking its data-directory lock, `serve`
checks that a usable bootstrap token is available. A missing, unreadable or
malformed token leaves the data directory untouched. An existing recovery
admin does not depend on the bootstrap environment or file.
