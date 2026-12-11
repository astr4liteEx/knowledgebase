# Backup and restore

> **Solo core (02.3).** The server, admin UI and client cache are removed.
> `knowledgebase-server backup` commands and the server restore drill below are
> historical until step 02.10 moves backup/restore/export/import to local
> `knowledgebase` commands. See `docs/solo-migration.md`.
A backup is a consistent snapshot of the SQLite database, not an export of
records. It carries entries, types, keys, changes, check runs, audit history,
tokens, GitHub accounts and grants, sessions and settings. Restoring a backup
restores the server as it was at that point, except for clients' local caches,
process configuration and anything written after the snapshot.

An export is different: JSON Lines for portability and review, with no
history, changes, audit, settings, accounts or tokens. Use a backup for disaster
recovery and an export to move content to another server. See
[`.design/13-operations.md`](../.design/13-operations.md).

## What a backup contains

The server writes `kb-YYYYMMDDTHHMMSSZ.sqlite` and a sidecar
`kb-YYYYMMDDTHHMMSSZ.sqlite.sha256`. The sidecar is in `sha256sum` format, so
this works in the backup directory:

```sh
sha256sum --check kb-20261130T120000Z.sqlite.sha256
```

A backup is made with `VACUUM INTO`, then opened read-only and checked with
`PRAGMA integrity_check`, then hashed and renamed into place. A failure before
the rename leaves earlier backups alone. A file left by a crash is removed at
the next backup.

Pre-migration backups are named
`kb-YYYYMMDDTHHMMSSZ-pre-migration-<from>-to-<to>.sqlite`. Retention never
deletes them.

Backups are not encrypted. If the backup medium is not trusted, copy them with
`age`, `gpg` or `restic` in the post-backup hook.

## Schedule and retention

The defaults are every 24 hours, keep 14, in `/backups`, enabled. Edit them in
**Admin → Settings → Backups** or through `PUT /api/v1/settings`. `every` is
at least one hour and `keep` is 1–1000.

`backup.after` is a process setting in the configuration file, not the
database. It runs as:

```sh
/bin/sh -c "<command>" kb-backup-hook <backup-path>
```

so the path is `$1`. Its working directory is the backup directory. It gets
the server's environment without `KNOWLEDGEBASE_*` variables, so the bootstrap token
never reaches it. A failure is logged and shown but does not delete the
backup. Use it for an off-host copy:

```yaml
backup:
  after: 'restic backup --tag knowledgebase "$1"'
```

Pass secrets through files or non-`KNOWLEDGEBASE_` environment variables; the command is
visible in the admin UI.

## Manual backup

Beside a running server:

```sh
knowledgebase-server backup now --dir /backups
knowledgebase-server backup list --dir /backups
knowledgebase-server backup verify --dir /backups
```

`backup now` uses a read-only connection, so it is safe while the server
serves. It prunes to the configured retention and runs the hook, but records
no status in the database. The output is the path and hash.

In the container:

```sh
docker compose exec knowledgebase knowledgebase-server backup now --dir /backups
docker compose exec knowledgebase knowledgebase-server backup verify --dir /backups
```

The admin UI can take, download and verify backups. Downloads are admin-only,
audited and carry `X-KNOWLEDGEBASE-SHA256`; only a regular backup file in the backup
directory is served.

## Restore

Live restore is not supported in v1. The server must be stopped.

1. **Stop the server.**

   ```sh
   docker compose stop knowledgebase
   ```

2. **Choose a backup and verify it.**

   ```sh
   knowledgebase-server backup verify kb-20261130T120000Z.sqlite
   ```

3. **Restore into the data directory.** The command takes the data directory
   lock, verifies the backup, moves the current `knowledgebase.sqlite`, `-wal` and `-shm`
   aside as `knowledgebase.sqlite.before-restore-<stamp>`, copies the backup into place,
   checks it and audits the restore. Run it as the server's user so ownership
   is right.

   ```sh
   docker compose run --rm --user 10001:10001 knowledgebase \
     restore --from /backups/kb-20261130T120000Z.sqlite --data /data
   ```

   The backup path must be visible inside the container; `/backups` is the
   backup volume. The old database stays beside the new one until you delete
   it.

4. **Start the server and watch readiness.**

   ```sh
   docker compose up -d
   curl -fsS http://127.0.0.1:8080/readyz
   ```

5. **Verify the live database.**

   ```sh
   docker compose exec knowledgebase knowledgebase-server verify
   ```

6. **Smoke read and sync a client.**

   ```sh
   knowledgebase server info
   knowledgebase sync
   knowledgebase entry get --limit 1
   ```

If the restore fails before the copy, the current database is untouched. If
it fails after moving the old database aside, the old files are still there
under the `.before-restore-` suffix; stop the server, move them back, and
start again.

## Restore drill

Run this before relying on backups:

```sh
docker compose exec knowledgebase knowledgebase-server backup now --dir /backups
docker compose exec knowledgebase sh -c \
  'rm -rf /tmp/restore-drill && knowledgebase-server restore --from /backups/<name>.sqlite --data /tmp/restore-drill'
docker compose exec knowledgebase knowledgebase-server verify --data /tmp/restore-drill
```

`verify` prints the schema, integrity, entry, type, key and change counts and
the cursor. Compare them with the live server. The temporary directory is on
the container's tmpfs and disappears on restart.

## Export and import

Export for review or moving content:

```sh
knowledgebase-server export --out knowledgebase-export.jsonl
knowledgebase-server export | jq -c 'select(.kind=="kb-entry")' | wc -l
```

Import into a stopped server or an empty data directory:

```sh
knowledgebase-server import --dry-run knowledgebase-export.jsonl
knowledgebase-server import --data /srv/knowledgebase-new knowledgebase-export.jsonl
knowledgebase-server init --data /srv/knowledgebase-new
```

The import validates the whole stream first, then writes types, keys and
entries in one transaction. Existing IDs or slugs are conflicts; a conflict
or invalid record refuses the whole import. Entries keep their IDs, slugs and
timestamps. Policy checks do not run during import. The API and admin UI offer
the same operation with an upload limit of `limits.request_body`.

An export is not a backup: it omits history, changes, check runs, audit,
settings, accounts, sessions and tokens. Restoring an export gives you
content, not the server's past.

## Disaster recovery

1. Stop the server; preserve logs and the damaged database for diagnosis.
2. Find the newest backup that passes `integrity_check`.
3. Restore it with the same `knowledgebase-server` version.
4. Start, watch `/readyz`, run `verify`.
5. Check counts, one entry, one type, the changelog tail and one client sync.
6. Reconcile account grants and token/session revocations made after the
   snapshot: a restore can bring old access back. Rotate every token if the
   host or token store was compromised. Configure the GitHub OAuth secret
   separately; it is not in the backup.
7. Write an admin note in the audit log with the restore point.

If the data directory is lost entirely, create a new one, restore the newest
backup, and re-point clients. A client cache that belongs to the same URL
resumes from its cursor; `knowledgebase sync --full` rebuilds it if the server's cursor is
behind the cache.
