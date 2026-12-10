# 11 — Client cache and sync

The client always has a local SQLite cache. It serves three needs:

1. fast repeat reads and offline reads;
2. a local copy of type definitions so renderers and emits work without the
   server;
3. storage for the client's own pending changes and their overlay.

The cache is derived data. The server is the source of truth.

## Location and lifecycle

- Default: `$XDG_DATA_HOME/knowledgebase/cache.sqlite` (`~/.local/share/knowledgebase/cache.sqlite`).
- `cache.path` overrides it; `KNOWLEDGEBASE_CACHE` overrides config.
- File mode `0600` from creation (the empty file is made before SQLite opens
  it); the directory `0700` where possible. An existing cache readable by
  others is tightened to `0600`.
- Created by the first write: `knowledgebase sync` or an online read. `knowledgebase status`,
  `knowledgebase cache verify` and completion open it read-only and never create,
  migrate or write it; an offline read with no cache exits 3 with a hint to
  sync.
- Migrations run on open and keep pending changes. A cache with a newer
  schema than the build is refused (upgrade knowledgebase, or point `cache.path`
  elsewhere); knowledgebase never guesses. A file SQLite cannot read, or whose check
  fails, is corrupt: `knowledgebase sync --full` moves it, with its WAL, to
  `<path>.corrupt-<time>` and builds a new one, so its pending changes can
  still be recovered by hand.
- Bound to one server URL: the first write records it. A different
  `server.url` requires `knowledgebase cache clear` (or a separate `cache.path`); until
  then sync and offline reads are refused (exit 3), and online reads still
  answer from the server but are not written through, with a warning. The
  client never mixes two servers' data.

## Schema

```sql
meta(key TEXT PRIMARY KEY, value TEXT);          -- server_url, cursor, last_sync, search
types(name TEXT PRIMARY KEY, rev TEXT, updated_seq INTEGER, updated_at TEXT, data TEXT);
keys(name TEXT PRIMARY KEY, rev TEXT, updated_seq INTEGER, data TEXT);
definition_tombstones(kind TEXT, name TEXT, seq INTEGER, PRIMARY KEY(kind, name));
entries(id TEXT PRIMARY KEY, type TEXT, slug TEXT, status TEXT, rev TEXT,
        updated_seq INTEGER, deleted_seq INTEGER, title TEXT, summary TEXT,
        search_body TEXT, updated_at TEXT, data TEXT);
entry_tags(tag TEXT, entry_id TEXT, PRIMARY KEY(tag, entry_id));
entry_keys(key_name TEXT, value TEXT, entry_id TEXT, PRIMARY KEY(key_name, value, entry_id));
entry_links(from_id TEXT, relation TEXT, to_id TEXT, PRIMARY KEY(from_id, relation, to_id));
revisions(entry_id TEXT, sequence INTEGER, rev TEXT, data TEXT,
          PRIMARY KEY(entry_id, sequence, rev));        -- kept from online history reads
entries_fts(entry_id UNINDEXED, title, summary, body, tags, keys); -- FTS5 if available
pending_changes(id TEXT PRIMARY KEY, status TEXT, updated_at TEXT, data TEXT);
pending_ops(change_id TEXT, ordinal INTEGER, op TEXT, entry_id TEXT, data TEXT,
            PRIMARY KEY(change_id, ordinal));
```

`data` is the canonical JSON record. The cache's schema version is SQLite's
`user_version`. Indexes cover `entries(type, slug)`, `entries(slug)`,
`entry_keys(key_name, value)`, `entry_tags(tag)` and the link targets. Each
search row shares its entry row's `rowid`, so replacing it is a keyed write,
not a scan of the index. `updated_seq` is the server's sync sequence for the
row, or 0 for a row an online read wrote that no sync has seen. A deleted
entry stays as a tombstone (`status` deleted, `deleted_seq` set, no tag, key,
link or search rows), so a read that began before the deletion cannot bring
it back.

The text the cache indexes and the FTS5 query a search becomes are knowledgebase-server's
own (`internal/search`), and a list orders as the server's does, so an
offline `--query` or `--sort` finds and orders what the same read finds
online. If FTS5 is unavailable, `--query` falls back to `LIKE` over title,
summary and the search body; `knowledgebase status` warns when the server or the cache
searches that way.

## Sync

`knowledgebase sync` pulls types, key definitions and published entries changed after the
cursor, plus entry and definition tombstones (ADR 0008):

1. Check the binding, then call `/api/v1/info`: an API or record schema the
   client does not know is refused, and a cache cursor ahead of the server's
   (a server restored or replaced) is refused with a hint to `knowledgebase sync
   --full`.
2. Read `cursor` from `meta` (0 if absent) and call
   `/api/v1/sync?since=...&limit=2000`.
3. In one transaction, upsert types and keys, apply definition tombstones,
   upsert or delete entries, rebuild their tag/key/link/FTS rows, and store
   the new cursor. A record of a kind or schema version the client does not
   know fails the batch.
4. Repeat while `more` is true, with a progress line on a TTY's stderr once a
   sync takes more than one batch. A failure leaves the last committed
   cursor; the next run resumes.
5. Record the time as `last_sync` and print a `kb-sync` record with counts
   and the final cursor (unless `--quiet`).

The server reads each batch in one read transaction, so a change committing
meanwhile is wholly in the batch or wholly after its cursor. A full sync is
not one point-in-time snapshot: its initial `since=0` batch omits entry
tombstones, but continuation batches are deltas and may include them,
including deletions committed between pages. Definition tombstones are also
included in a full sync, so read-through definitions deleted before the
first sync are removed. The last batch ends at the server's cursor; a
no-change follow-up sync sends no rows again. Intermediate versions may be
superseded by newer ones before they are fetched (ADR 0008).

`knowledgebase sync --watch` repeats this sync: once at start, then after every
reconnect of the server's live stream and whenever the stream sends a
`sync` invalidation, gathering a burst into one run. The stream only says
when to sync; the stored cursor says what. A missed, coalesced or
duplicated invalidation therefore costs at most a delay or a no-op sync,
never a gap.

Several knowledgebase processes may sync one cache at once, such as two watchers.
SQLite serialises their batches; rows are kept by sequence (below); and a
batch moves the cursor only forward and only when the batch began at or
below it, so the cursor never claims a row the cache lacks. Two knowledgebase opening
a new cache together migrate it once.

`--full` clears synced tables (not pending changes) and refetches from cursor
0; the clearing commits with the first batch, so an interrupted `--full`
leaves the old cache as it was until that commit, then can resume by cursor.
A cache migrated from the old schema while holding definitions requires one
explicit `knowledgebase sync --full`: an older client may have advanced past deletion
notifications it did not understand. Stop older knowledgebase processes sharing the
cache before upgrading it. The requirement clears with the first full batch,
in the same transaction. `--full` is also the recovery path for
a corrupt cache or one out of step with its server. A cache bound to another
server needs `knowledgebase cache clear` first. A server without the
`sync-definition-tombstones` capability cannot keep definition deletions
current incrementally; the client warns until it is upgraded.

The client never syncs check configuration, settings, tokens, audit records or
another author's pending changes. Tags carry no metadata of their own in v1:
they are strings derived from the synced entries (descriptions and aliases
are v1.1).

## Read-through

Online reads write through to the cache best-effort:

- `entry get` (and the entries a rendered entry links to), `entry history`,
  `type get`, `key get` and, from step 12, `lookup` results update the
  relevant rows and their indexes. `log` has nothing the cache keeps.
- A cache write failure is a warning on stderr, not a failed command; the
  command warns once and stops writing through. A locked cache is waited for
  at most a second.
- Read-through does not advance the sync cursor; only `sync` does. The cache
  may contain entries newer than the cursor; that is fine.
- History is kept from online `knowledgebase entry history` reads only; `knowledgebase sync` does
  not fetch it.

When a sync or a read writes what the cache already holds, the newer copy
stays:

- the same rev is the same content: keep it, and learn its sequence;
- when both sequences are known, the higher wins;
- otherwise the later `updated_at` wins, and on a tie a synced copy beats a
  read; key definitions carry no time, so a read never replaces a synced one
  that differs;
- a read never brings back an entry, type or key the cache holds a tombstone
  for; only a sync of a later sequence does (a revert or recreation).

A read cannot tell its own age, so these rules keep any mistake in the
direction the next sync repairs: the change a read missed has a sequence
above the cursor and arrives then.

## Pending overlay

A submitted change is stored in `pending_changes` and `pending_ops` with its
server status. The overlay applies the client's own **open** changes (pending,
checking, ready, blocked, failed and approved) to reads. The ops are applied
in the order the changes were last updated, so a later change's op wins for
the same entry:

- `add`: the entry is visible with `status: pending` and `pending_change`.
- `set`: the pending content replaces the published content for display; the
  published revision is kept as the entry's `rev` (the op's `before` snapshot
  holds the published record).
- `remove`: the entry is hidden (or shown struck through in the UI) while
  pending; `entry get --status pending` shows it, marked.

Rules:

- Only the requesting token's changes are local. The server never sends
  another author's pending entries.
- `entry get` includes pending entries by default and marks them; one
  warning names each entry and its change. `--published-only` excludes them
  and silences the warning; `--status pending` shows only them.
- `knowledgebase match` includes them by default with the same marker and the same
  warning. In online mode the server lookup returns only published entries,
  so the client merges its local pending overlay into the lookup result
  before emitting.
- A pending overlay never changes a base revision; it is a view, not a commit.
  An edit of a pending view sends the published entry as `before` and the
  published `rev` as the base. A pending add is not editable in v1: withdraw
  its change and add it again.
- `knowledgebase change get` and `knowledgebase sync` refresh the local statuses from the server:
  `applied` deletes the row (a sync that sees it does so before its entry
  batches, so the published entry arrives in that run),
  and `rejected`, `withdrawn` and `stale` keep their record and reason but
  stop overlaying. A local open change the server no longer has is marked
  `unknown`, its draft kept, with a warning.
- `knowledgebase status` counts open changes; `knowledgebase cache clear` counts every local change
  row, finished ones included, before it deletes any.
- If a sync brings a published entry that the pending change was based on,
  the pending overlay remains but `knowledgebase change get` will show the stale/blocked
  result after the server revalidates. The client does not auto-rebase.

`knowledgebase cache clear` refuses while any local change record exists (open or
finished) unless `--yes`; even then, it reports how many it is deleting.
Pending changes are not silently lost.

## Offline

`--offline` (or config `offline: true` in future) uses only the cache:

| Command | Offline behaviour |
| --- | --- |
| `entry get`, `entry pick`, `match`, `render`, `type get`, `key get` | Read the cache; a missing entry, type or key is a `not-synced` problem with a hint to run `knowledgebase sync`; a tombstoned entry is an `exists` problem. |
| `entry history` | Reads the revisions online history reads kept; none kept is a `not-synced` problem. |
| `log` | Unsupported in v1; prints a hint and exits 3. |
| `status` | Shows cache state and marks the server not asked. |
| `sync`, `server login`, `server info` | Refused (they need the network); exit 3. |
| `entry add/set/unset/remove`, `change ...` | Refused: checks and approval need the server. Drafts can be prepared with `--dry-run` only. |
| `cache verify/clear`, `server logout` | Work offline. |

An offline read says how old the cache is on one stderr line, as the
prototype shows: `knowledgebase: cache is 2h old; run knowledgebase sync for the latest entries`.
The line is a note, not a warning, so `--strict` pipelines keep working on a
recent cache. A cache that no sync has finished, which holds only what online
reads kept, is a warning instead.

If the server is unreachable without `--offline`, the client exits 3 with a
one-line reason and a hint to use `--offline` or check the server. It does not
silently fall back; stale data must be a deliberate choice.

## Conflict handling

- Reads use `rev` from the server/cache; an edit sends it as the base.
- A 409/`rev` from the server marks the affected change `stale` and keeps the
  overlay, flagged, so the author can inspect the diff and resubmit. `knowledgebase
  change get` shows the server's message. In v1 there is no rebase command;
  the author edits again.
- Two pending changes touching the same entry are allowed locally; the server
  rejects the second by revision when it arrives. The client shows both and
  marks the later one stale after the response.
- Idempotent change IDs make a retry after a timeout safe.

## Cache integrity and privacy

- `knowledgebase cache verify` runs `PRAGMA integrity_check` without changing the cache
  and prints a `kb-cache` record: path, bound server, schema, cursor, last
  sync, search mode and the counts of types, keys, entries, tombstones,
  revisions and pending changes. A damaged cache is a `cache` problem, exit 1;
  `sync --full` rebuilds it.
- The cache is not encrypted. It holds entries and pending text, which may be
  client-sensitive. The file is `0600` and lives in the user's data directory;
  do not sync a machine you do not trust.
- Tokens and proxy cookies are never stored in the cache; they live in
  private credential files or the environment.
- `cache clear` removes content, type definitions, history, the cursor and the
  server binding and (confirmed on a terminal, or with `--yes`) pending
  changes; it leaves the schema, vacuums the freed pages, and prints the
  empty cache's `kb-cache` record.

## Performance

- Incremental sync in batches of 2,000; a full sync of 20,000 entries should
  finish in a few seconds on a local SSD (step 10 measured 2.6 s into an
  empty cache).
- Lookup by key is indexed; `knowledgebase match` with 10,000 values is one or a few
  SQL statements.
- Read-through uses short transactions; a locked cache warns and proceeds.
- No eviction in v1; the data is text and expected to be small. If the cache
  grows beyond a configured size, a future `cache prune` can drop old
  revisions; entries are the source and sync can restore them.

## Failure modes

| Failure | Result |
| --- | --- |
| Cache locked | Online reads warn and continue; offline fails with exit 3. |
| Cache path unwritable | Online works without caching; offline fails with a clear message. |
| Cache schema older | Migrate on open, keeping pending changes. |
| Cache schema newer | Refuse; upgrade knowledgebase or use another `cache.path`. |
| Cache file corrupt | Refuse with a hint; `sync --full` moves it aside and rebuilds. |
| Server schema newer | Refuse to sync; upgrade the client. |
| Sync interrupted | Cursor stays at the last committed batch; rerun resumes. |
| Live stream lost while watching | Reconnect with backoff, then sync from the cursor. |
| Two syncs or watchers on one cache | Both proceed; batches serialise and the cursor only moves forward. |
| Cache cursor ahead of the server | Refuse to sync; the server was restored or replaced: `sync --full`. |
| Server URL changed | Refuse until `cache clear` or a new `cache.path`. |
| Pending change missing on server | Mark it `unknown`; keep the local diff for the author, with a note. |

## API interaction

```text
knowledgebase entry get  ──► GET /entries or cache ──► write-through ──► records
knowledgebase match      ──► POST /lookup or cache ──► emit ──► records
knowledgebase sync       ──► GET /sync?since=cursor ──► transaction ──► cursor
knowledgebase sync --watch ─► GET /live (invalidations) ──► knowledgebase sync on each ──► cursor
knowledgebase entry set  ──► GET entry ──► local edit ──► POST /changes ──► pending
knowledgebase change get ──► GET /changes/{id} ──► update pending status
```
