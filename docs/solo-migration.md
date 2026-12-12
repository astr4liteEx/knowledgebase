# Moving to the solo core

The solo core removes the default product's server surface: accounts, sessions,
tokens, OAuth, roles, the HTTP API, the admin UI, live/SSE updates, the
healthcheck and the `knowledgebase server` command tree. `knowledgebase` is one
local binary and one SQLite database at `<data.dir>/knowledgebase.sqlite`.
There is no server to log in to, no cache to sync and no separate
`knowledgebase-server` build in the default product.

## One-way migration

The change is one-way. A database created by an older server is still a valid
local database:

1. Stop every old `knowledgebase-server` and client process that uses the
   directory. A local write takes `<data.dir>/knowledgebase.lock`; a server
   would hold the same lock.
2. Point the solo binary at the same directory with `--data <dir>` or
   `data.dir` in the settings file.
3. Run `knowledgebase status`, then read with `entry get`, `type get`,
   `key get` or `log`. The old entries, types, keys, revisions, changes and
   audit rows stay in place. No stored entry is deleted.
4. Author with `type set`, `key set`, `entry add`, `entry set`, `entry unset`
   and `entry remove`. Entry writes stage a local change; `change validate`,
   `change check` and `change diff` inspect it, `change apply` publishes it and
   `change undo` restores the prior entry or definition from the oplog.

Old auth, account, session, token, OAuth, role and cache tables are **left
dormant** in an existing database. They are not read by the solo commands and
they are not dropped, so old audit evidence remains available (K3). Do not use
the old HTTP API or admin UI against the database: they are gone. A later
cleanup decision may remove those tables; until then, treat them as read-only
history.

## Lifecycle and network removal

Lifecycle is inventory-facing, not knowledge-base content. The solo binary has
no `lifecycle` command, no lifecycle provider or alias, no lifecycle cache or
dataset, no `kb-lifecycle*` record kind or schema, and no lifecycle seed data or
configuration. `knowledgebase` makes no network request; policy checks are
builtin or a local command, and the old HTTP check kind is gone. A command
checker may itself use the network, but that is the operator's program, not a
knowledgebase dependency.

Lifecycle facts belong to the source platform. Assetcheck asks it through
`sources query` (`assetcheck check --sources sources`); it does not call
knowledgebase for lifecycle data.

Migration 0010 removes the three lifecycle cache/reference tables
(`lifecycle_answers`, `lifecycle_dataset` and `lifecycle_aliases`). They held
no revisions and no entries, so losing them only means asking the source
platform again. The migration does not touch entries, types, keys, changes,
revisions, the changelog or audit rows. Old auth/admin tables stay dormant.
Migration 0009 adds the `oplog` table used by `change undo`. Optional-field
used state is the `x-kb-used` entry extension, so it needed no schema
migration; old entries without the marker still read. A local write applies
these migrations under the one-writer lock; a read refuses a behind-schema
database instead of changing it. See [backup-restore.md](backup-restore.md)
for backup, restore and the lock.

## Old client cache and pending drafts

The client cache (`cache.sqlite`) and its pending overlay are no longer read,
created or migrated by the solo binary. A pending draft that only existed in
that cache is not visible to the local database. If it matters, export it
first; nothing is imported automatically.

The old cache schema has two relevant tables: `pending_changes` with
`id`, `status`, `updated_at` and `data`, and `pending_ops` with the ops beside
it. `data` is the canonical `kb-change` JSON the old client stored. The
read-only rescue reads every `pending_changes` row and prints it as a
`kb-change` record:

```sh
knowledgebase change rescue --from "$HOME/.local/share/knowledgebase/cache.sqlite" \
  > pending-drafts.jsonl
```

The rescue does not open the local database, does not import or apply
anything, and does not migrate or delete the cache. Stop the old client first
so its WAL is checkpointed. A row that is not a usable `kb-change` record is a
problem; the healthy rows still come out. A database made only by the old
client cache is not a knowledge base: point `data.dir` at the old server data
directory instead.

## Intentionally left on disk

The one-way migration leaves these in place and does not delete them:

- The old server database's auth, account, session, token, OAuth, role and
  cache tables. They stay dormant, unread and undropped.
- Old client cache files (`cache.sqlite` and any `-wal`/`-shm` beside it). The
  solo binary ignores them; `change rescue` opens one only when named, and
  only read-only.
- Stored entries, types, keys, revisions, changes, changelog and audit rows.

Migration 0010 is the exception for lifecycle: it drops only the three
lifecycle cache/reference tables. A later cleanup decision may remove the
remaining dormant tables or cache files; no other change deletes them.

## Old review statuses

Old change records stay readable. A stored `approved` change reads as `applied`;
`rejected` and `withdrawn` stay history. An old queue state that was never
applied (`pending`, `checking`, `ready`, `blocked` or `unknown`) reads as
`withdrawn` history. The stored JSON and status column are not rewritten, and
no old approval state becomes an active staged change.

## Command map

| Old surface | Solo core |
| --- | --- |
| `server`, `server login`, `server logout`, `server info`, `server token` | removed; there is no server, token or account |
| `sync`, `cache clear`, `cache verify`, `--offline` | removed; reads and writes use the local database directly |
| pending drafts in `cache.sqlite` | `change rescue --from <cache.sqlite>` reads them, read-only; nothing is imported |
| server `backup`/`restore` and the admin backup page | `backup`, `restore` and `verify` are local commands over the same SQLite file; see [backup-restore.md](backup-restore.md) |
| server `export`/`import` and the admin import page | `export` and `import` read and write the same JSON Lines records locally |
| `lifecycle get` | removed; the source platform owns lifecycle facts and assetcheck asks `sources query` |
| admin UI at `/admin/` | removed; `type set`, `key set`, `entry set` and `entry add` author the same records |
| `change approve`/`reject`/`withdraw`/`force` | removed; `change validate`, `change check`, `change diff`, `change apply` and `change undo` are the local workflow |
| HTTP API, healthcheck, live/SSE | removed |

## Packaging

The solo product ships as one Linux archive containing the `knowledgebase`
binary, its optional `knowledgebase-stats` extension, `schema/`, `seed/`, the
report-tui chain and `install.sh`. There is no server binary, Dockerfile,
compose file or container image. The installer creates `<prefix>/bin` and, from
an archive, `<prefix>/share/knowledgebase`; the data directory is
`$XDG_DATA_HOME/knowledgebase` unless `--data` or `data.dir` says otherwise.
