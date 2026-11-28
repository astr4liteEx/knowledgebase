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
