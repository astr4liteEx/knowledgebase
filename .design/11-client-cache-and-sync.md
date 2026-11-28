# 11 — Client cache and sync

The client always has a local SQLite cache. It serves three needs:

1. fast repeat reads and offline reads;
2. a local copy of type definitions so renderers and emits work without the
   server;
3. storage for the client's own pending changes and their overlay.

The cache is derived data. The server is the source of truth.

## Location and lifecycle

- Default: `$XDG_DATA_HOME/kb/cache.sqlite` (`~/.local/share/kb/cache.sqlite`).
- `cache.path` overrides it; `KB_CACHE` overrides config.
- File mode `0600`; the directory `0700` where possible.
- Created on first use; migrations run on open; a schema mismatch triggers a
  rebuild prompt or `kb sync --full`.
- Bound to one server URL. A different `server.url` requires
  `kb cache clear` (or a separate `cache.path`); the client never mixes two
  servers' data.

## Schema

```sql
meta(key TEXT PRIMARY KEY, value TEXT);          -- server_url, cursor, schema, last_sync
types(name TEXT PRIMARY KEY, rev TEXT, updated_seq INTEGER, data TEXT);
keys(name TEXT PRIMARY KEY, rev TEXT, updated_seq INTEGER, data TEXT);
entries(id TEXT PRIMARY KEY, type TEXT, slug TEXT, status TEXT, rev TEXT,
        updated_seq INTEGER, deleted_seq INTEGER, data TEXT);
entry_tags(tag TEXT, entry_id TEXT, PRIMARY KEY(tag, entry_id));
entry_keys(key_name TEXT, value TEXT, entry_id TEXT, PRIMARY KEY(key_name, value, entry_id));
entry_links(from_id TEXT, relation TEXT, to_id TEXT, PRIMARY KEY(from_id, relation, to_id));
entries_fts(entry_id UNINDEXED, title, summary, body, tags, keys); -- FTS5 if available
pending_changes(id TEXT PRIMARY KEY, status TEXT, updated_at TEXT, data TEXT);
pending_ops(change_id TEXT, ordinal INTEGER, op TEXT, entry_id TEXT, data TEXT,
            PRIMARY KEY(change_id, ordinal));
```

`data` is the canonical JSON record. Indexes cover `entries(type, slug)`,
`entry_keys(key_name, value)`, `entry_tags(tag)` and `entries(slug)`.
If FTS5 is unavailable, `--query` falls back to `LIKE` over title, summary and
the search body.

## Sync

`kb sync` pulls types, key definitions and published entries changed after the
cursor, plus tombstones:

1. Read `cursor` from `meta` (0 if absent) and call `/api/v1/sync?since=...`.
2. In one transaction, upsert types and keys, upsert or delete entries,
   rebuild their tag/key/link/FTS rows, and store the new cursor.
3. Repeat while `more` is true, with a batch limit and a progress line on a
   TTY. A failure leaves the last committed cursor; the next run resumes.
4. Print a `kb-sync` record with counts and the final cursor (unless
   `--quiet`).

`--full` clears synced tables (not pending changes), sets the cursor to 0 and
refetches. It is the recovery path for a corrupt or foreign cache.

The client never syncs check configuration, settings, tokens, audit records or
another author's pending changes.

## Read-through

Online reads write through to the cache best-effort:

- `entry get`, `lookup`, `types`, `keys`, `log` results update the relevant
  rows and their indexes.
- A cache write failure is a warning on stderr, not a failed command, unless
  the command is `--offline`.
- Read-through does not advance the sync cursor; only `sync` does. The cache
  may contain entries newer than the cursor; that is fine. `sync` merges by
  `updated_seq`/rev.

## Pending overlay

A submitted change is stored in `pending_changes` and `pending_ops` with its
server status. The overlay applies the client's own open changes to reads:

- `add`: the entry is visible with `status: pending` and `pending_change`.
- `set`: the pending content replaces the published content for display; the
  published revision is kept in `data.published` for diagnostics.
- `remove`: the entry is hidden (or shown struck through in the UI) while
  pending; `entry get --status pending` shows it.

Rules:

- Only the requesting token's changes are local. The server never sends
  another author's pending entries.
- `entry get` includes pending entries by default and marks them; `--published-only`
  excludes them.
- `kb match` includes them by default with the same marker; a warning names
  the pending entries so a pipeline author knows. In online mode the server
  lookup returns only published entries, so the client merges its local
  pending overlay into the lookup result before emitting.
- A pending overlay never changes a base revision; it is a view, not a commit.
- When a change becomes `applied`, the next sync writes the published entry
  and removes the overlay for that change.
- When it becomes `rejected`, `withdrawn` or `stale`, the overlay is removed;
  `kb change get` keeps the record and the reason.
- If a sync brings a published entry that the pending change was based on,
  the pending overlay remains but `kb change get` will show the stale/blocked
  result after the server revalidates. The client does not auto-rebase.

`kb cache clear` refuses while pending changes exist unless `--yes`; even
then, it reports how many it is deleting. Pending changes are not silently
lost.

## Offline

`--offline` (or config `offline: true` in future) uses only the cache:

| Command | Offline behaviour |
| --- | --- |
| `entry get`, `match`, `render`, `type get`, `key get` | Read the cache; missing type/key is a `not-synced` problem with a hint to run `kb sync`. |
| `log` | Unsupported in v1; prints a hint and exits 3. |
| `status` | Shows cache state and marks the server unreachable. |
| `sync` | Refused (it needs the network). |
| `entry add/set/unset/remove`, `change ...` | Refused: checks and approval need the server. Drafts can be prepared with `--dry-run` only. |
| `cache verify/clear` | Works offline. |

If the server is unreachable without `--offline`, the client exits 3 with a
one-line reason and a hint to use `--offline` or check the server. It does not
silently fall back; stale data must be a deliberate choice.

## Conflict handling

- Reads use `rev` from the server/cache; an edit sends it as the base.
- A 409/`rev` from the server marks the affected change `stale` and keeps the
  overlay, flagged, so the author can inspect the diff and resubmit. `kb
  change get` shows the server's message. In v1 there is no rebase command;
  the author edits again.
- Two pending changes touching the same entry are allowed locally; the server
  rejects the second by revision when it arrives. The client shows both and
  marks the later one stale after the response.
- Idempotent change IDs make a retry after a timeout safe.

## Cache integrity and privacy

- `kb cache verify` runs `PRAGMA integrity_check`, reports counts and the
  cursor. A corrupt cache is rebuilt with `sync --full`.
- The cache is not encrypted. It holds entries and pending text, which may be
  client-sensitive. The file is `0600` and lives in the user's data directory;
  do not sync a machine you do not trust.
- Tokens are never stored in the cache; they live in the config/token file.
- `cache clear` removes content, type definitions, cursor and (with `--yes`)
  pending changes; it leaves the schema.

## Performance

- Incremental sync in batches of 2,000; a full sync of 20,000 entries should
  finish in a few seconds on a local SSD.
- Lookup by key is indexed; `kb match` with 10,000 values is one or a few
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
| Cache schema older | Migrate or ask for `sync --full`; never guess. |
| Server schema newer | Refuse to sync; upgrade the client. |
| Sync interrupted | Cursor stays at the last committed batch; rerun resumes. |
| Server URL changed | Refuse until `cache clear` or a new `cache.path`. |
| Pending change missing on server | Mark it `unknown`; keep the local diff for the author, with a note. |

## API interaction

```text
kb entry get  ──► GET /entries or cache ──► write-through ──► records
kb match      ──► POST /lookup or cache ──► emit ──► records
kb sync       ──► GET /sync?since=cursor ──► transaction ──► cursor
kb entry set  ──► GET entry ──► local edit ──► POST /changes ──► pending
kb change get ──► GET /changes/{id} ──► update pending status
```
