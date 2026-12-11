# Backup and restore

> **Solo core (02.5).** `knowledgebase` is one local binary and one SQLite
> database. The old server backup/restore/export/import commands, their admin
> UI and the container restore drill are removed. Local backup, restore,
> export and import commands arrive in step 02.10; until then use the
> filesystem procedure below.

A backup is a consistent copy of `<data.dir>/knowledgebase.sqlite`. It carries
entries, types, keys, changes, check runs, audit history and settings. Files in
`<data.dir>` that are not the database are not part of the knowledge base; the
old `cache.sqlite`, if one exists, is not imported (see
[solo-migration.md](solo-migration.md)).

## Back up

Stop every `knowledgebase` writer first. A local write takes
`<data.dir>/knowledgebase.lock`; one writer is the product rule. With no writer
running, either copy the files or ask SQLite for a consistent snapshot:

```sh
data=${KNOWLEDGEBASE_DATA:-${XDG_DATA_HOME:-$HOME/.local/share}/knowledgebase}
mkdir -p "$HOME/backups"
sqlite3 "$data/knowledgebase.sqlite" ".backup '$HOME/backups/kb-$(date -u +%Y%m%dT%H%M%SZ).sqlite'"
sqlite3 "$HOME/backups/kb-YYYYMMDDTHHMMSSZ.sqlite" 'PRAGMA integrity_check;'
```

If `sqlite3` is not installed, a plain `cp` of `knowledgebase.sqlite` while no
writer runs is enough. Do not copy a database that is open for writing. Copying
the `-wal` and `-shm` files is only necessary if they exist and the database was
not checkpointed.

Backups are not encrypted. If the backup medium is not trusted, copy them with
`age`, `gpg` or `restic`.

## Restore

Live restore is not supported. Stop every writer, then move the current
database and any `-wal`/`-shm` files aside before copying the backup into place:

```sh
stamp=$(date -u +%Y%m%dT%H%M%SZ)
mv "$data/knowledgebase.sqlite" "$data/knowledgebase.sqlite.before-restore-$stamp"
mv "$data/knowledgebase.sqlite-wal" "$data/knowledgebase.sqlite-wal.before-restore-$stamp" 2>/dev/null || true
mv "$data/knowledgebase.sqlite-shm" "$data/knowledgebase.sqlite-shm.before-restore-$stamp" 2>/dev/null || true
cp "$HOME/backups/kb-YYYYMMDDTHHMMSSZ.sqlite" "$data/knowledgebase.sqlite"
chmod 600 "$data/knowledgebase.sqlite"
sqlite3 "$data/knowledgebase.sqlite" 'PRAGMA integrity_check;'
```

Read `knowledgebase status` and one known entry afterwards. If the restore is
wrong, stop the writer, move the current database aside and move the
`.before-restore-` files back. The old database stays beside the new one until
you delete it.

## Restore drill

Before relying on backups, make one snapshot, restore it into a temporary
data directory, and compare counts and one entry:

```sh
tmp=$(mktemp -d)
cp "$data/knowledgebase.sqlite" "$tmp/knowledgebase.sqlite"
KNOWLEDGEBASE_DATA="$tmp" knowledgebase status
KNOWLEDGEBASE_DATA="$tmp" knowledgebase entry get --limit 1
```

A missing database is reported by `status`; it is not recreated by a read.
