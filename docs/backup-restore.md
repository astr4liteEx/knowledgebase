# Backup, restore, export and import

`knowledgebase` is one local binary and one SQLite database at
`<data.dir>/knowledgebase.sqlite`. There is no server, no second cache and no
network step. All four operations are local commands.

## One writer, one database

A local write takes an advisory `flock` on `<data.dir>/knowledgebase.lock`
before it opens the database, and holds it until the command exits. The lock
is the product's one-writer rule: a second `knowledgebase` write, or a stray
old `knowledgebase-server`, is refused instead of interleaving writes. Reads
are lockless, and they see a consistent snapshot; they can run beside a
writer. `backup`, `restore` and `import` take the lock; `export`, `verify`,
`search`, `entry get`, `entry history` and `log` do not.

Stop every reader before a restore. Restore moves the database and its
`-wal`/`-shm` files aside and puts the snapshot in place; a read that started
before the swap may fail, but cannot corrupt the result.

## Back up

```sh
knowledgebase backup
knowledgebase backup --dir /path/to/backups
```

The command takes the lock, snapshots the database with SQLite's `VACUUM INTO`
into a temporary file in `backup.dir` (default `<data.dir>/backups`), runs
`PRAGMA integrity_check`, writes a SHA-256 sidecar and renames the snapshot
into place atomically. A backup name is `kb-YYYYMMDDTHHMMSSZ.sqlite`; a
pre-migration backup adds `-pre-migration-<from>-to-<to>`. A failed backup
leaves no partial file and does not touch earlier backups.

The snapshot carries entries, types, keys, revisions, changes, check runs,
audit history and settings. It does not carry dormant auth/admin/cache tables
as live data; they are only present if the source database had them. Files in
`<data.dir>` that are not the database are not part of a backup.

Backups are not encrypted. If the backup medium is not trusted, copy them
with `age`, `gpg` or `restic`.

## Restore

```sh
knowledgebase restore kb-20261211T120000Z.sqlite
knowledgebase restore --yes /path/to/kb-20261211T120000Z.sqlite
```

A bare file name is looked up in `backup.dir`. Restore verifies the snapshot
and its sidecar, copies it beside the live database, opens the copy with the
current build so migrations run there, checks it, then moves the previous
database and its `-wal`/`-shm` files aside as
`knowledgebase.sqlite.before-restore-<stamp>` and renames the prepared copy
into place. If verification or migration fails, the current database is not
touched. Off a terminal, pass `--yes`.

Keep the `.before-restore-` files until `knowledgebase status` and a known
entry look right, then delete them. To go back, stop readers and rename the
`.before-restore-` files to their original names.

## Verify

```sh
knowledgebase verify
knowledgebase verify kb-20261211T120000Z.sqlite
```

The first form runs `PRAGMA integrity_check` on the live database and prints
its counts. The second also checks the snapshot's SHA-256 sidecar; a missing
sidecar is reported but not a failure, a mismatch is.

## Export and import

An export is for portability and review; it is not a backup. It has one
`kb-export` header, then every type, key and published entry, and no history,
changes, check runs, audit, settings or dormant auth tables.

```sh
knowledgebase export > definitions.jsonl
knowledgebase export definitions.jsonl
knowledgebase import definitions.jsonl
knowledgebase import --dry-run definitions.jsonl
knowledgebase import < definitions.jsonl
```

`import` reads an export from a file or stdin, validates every record,
definition, entry ID and slug, then writes all of it or nothing in one writer
transaction. Identical existing types and keys are kept; a conflicting
definition or an existing entry ID/slug refuses the whole import. Entry
timestamps and revisions survive the round trip. `--dry-run` validates against
an existing database and writes nothing.

## Migrations

Any command that opens the database for writing applies the embedded
migrations first, under the same lock. A read refuses a database whose schema
is behind the build instead of changing it. Current migrations include
`0009_oplog.sql` (the change/oplog history and undo path), `0010_drop_lifecycle.sql`
(the removed lifecycle cache/reference tables), and the earlier FTS
`entry_search_ids` and `fts_rebuild_required` work. Optional-field used state
is the `x-kb-used` extension member and needs no schema migration; old entries
without it still read and fall back to value presence (ADR 0031).

A restore prepares the snapshot with this build's migrations on the staged
copy, so a snapshot from an older schema is brought forward before it replaces
the live database. A snapshot from a newer schema is refused.

## Restore drill

Before relying on backups, make one snapshot, restore it into a temporary data
directory, and compare counts and one entry:

```sh
tmp=$(mktemp -d)
knowledgebase --data "$tmp" restore --yes "$HOME/.local/share/knowledgebase/backups/kb-YYYYMMDDTHHMMSSZ.sqlite"
knowledgebase --data "$tmp" status
knowledgebase --data "$tmp" entry get --limit 1
```

## Filesystem fallback

If the binary is unavailable, the old filesystem procedure still works with
no writer running: copy `knowledgebase.sqlite` (with `sqlite3 .backup` when
available), and restore by moving the database and `-wal`/`-shm` aside before
copying a snapshot back. Do not copy a database that is open for writing.
