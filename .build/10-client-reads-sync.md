# 10 — Client reads, sync and cache

Status: done
Depends on: 05, 09
Owner: agent

## Goal

The read side of the client: `server login/info/logout`, `entry get`,
`type get`, `key get`, `log`, `status`, `sync`, `cache verify/clear`, the
SQLite cache, read-through, offline mode and search/filters.

## Work

- [x] `internal/cache`:
  - SQLite at `$XDG_DATA_HOME/knowledgebase/cache.sqlite`, `0600`, migrations;
  - tables/indexes from `.design/11-client-cache-and-sync.md`;
  - FTS5 if available, `LIKE` fallback;
  - server URL binding; schema mismatch/rebuild;
  - read-through upserts and pending tables (pending commands in step 11).
- [x] Sync:
  - `knowledgebase sync [--full] [--quiet]`, cursor batching, `more`, tombstones;
  - transaction per batch; resumable; `kb-sync` record;
  - full sync preserves pending changes; foreign URL refusal.
- [x] `knowledgebase server login/info/logout`:
  - login prompts without echo or reads a token file; validates `/info`;
    writes config + `0600` token; logout confirms.
- [x] Commands:
  - `entry get` (IDs/slugs, filters, query, pagination, emit, detail/table);
  - `entry history`;
  - `type get`, `key get`;
  - `log` (since/until/entry/type/limit);
  - `status` (server + cache + pending + last sync);
  - `cache verify`, `cache clear [--yes]`.
- [x] Read-through caching on every online read, with warnings on failure.
- [x] Offline:
  - `--offline` for entry/type/key; clear hints when not synced;
  - no silent fallback when online and unreachable (exit 3 + hint);
  - `log`/writes refused offline as designed.
- [x] Completion candidates from the cache: types, tags, entry slugs/IDs
      and formats, with a short timeout.
- [x] Tests:
  - real `httptest` server + temp cache;
  - sync delta/full/tombstone/interrupted/resume;
  - read-through then offline read equals online;
  - FTS and filters; pagination; unknown entry/slug;
  - cache corruption/rebuild; URL change; token file modes;
  - login/logout; 401/403 messages.

## Acceptance

- [x] `knowledgebase server login`, `entry get`, `type get`, `key get`, `log`, `status`,
      `sync` work against a running `knowledgebase-server`.
- [x] `knowledgebase sync` then `knowledgebase entry get --offline` returns the same records as an
      online read for the same state.
- [x] A second sync with no server changes is a no-op; a change/tombstone
      syncs exactly once.
- [x] Server down without `--offline`: exit 3 with a hint; with `--offline`:
      cache data and a clear age warning.
- [x] A cache from another server URL is refused until cleared.
- [x] `cache clear` refuses with pending changes unless `--yes`.
- [x] No token in the cache or logs.
- [x] `scripts/check.sh` green; CLI goldens stable.

## Notes

- The cache is derived; never make it authoritative for a write.
- Read-through may cache entries newer than the sync cursor; sync merges by
  sequence and revision.
- Use the shared domain records and table renderer; do not duplicate shapes.
- Packages: `internal/cache` (the SQLite cache: migrations, the URL binding,
  sync batches, the read-through merge, offline reads, a `domain.World` for
  offline rendering, completion candidates, verify and clear) and
  `internal/search` (the index text and FTS5 query the store and the cache
  share, so an offline `--query` finds what an online one does; the store
  now uses it). In `internal/cli`, `source.go` decides online or offline,
  writes reads through and builds the world templates render in;
  `entry.go`, `typekey.go`, `log.go`, `status.go`, `sync.go` (with `cache
  verify|clear`) and `login.go` hold the commands. `internal/term` gained
  `ReadPassword`, which turns echo off before the prompt shows and restores
  the terminal on an interrupt too.
- Acceptance, as run: the cache and CLI tests drive a real `knowledgebase-server`
  behind `httptest` with a temp cache (`internal/cli/reads_test.go`:
  offline equals online for 17 selections, deltas and tombstones once, an
  interrupted multi-batch sync resumed, read-through, a foreign cache, pending
  changes through `cache clear` and `sync --full`, a corrupt cache rebuilt,
  log filters, status, login/logout with token file modes, 401/403 problems,
  completion, and no token in the cache's files). `cmd/knowledgebase/login_linux_test.go`
  types a token at the prompt on a real pseudo-terminal and checks it is not
  shown, the file is `0600` and echo comes back. The binaries built from this
  tree ran the acceptance commands against a running `knowledgebase-server` (login,
  status, sync twice, entry get online and offline byte-identical, type get,
  key get, log, history, cache verify), and with that server stopped: an
  online read exits 3 with the hint, an offline read answers with the age.
- Server changes the client needed, all additive: `GET /api/v1/log` takes
  `since` as a time as well as a sequence, and `until`, `entry` (ID or slug)
  and `type` (store `ChangelogFilter`); `GET /entries/{slug}/history`
  returned an empty list, because it queried revisions by the slug, and now
  resolves the ID. Two sync bugs found by the client's exactly-once test are
  fixed in the store: a batch is read in one transaction (with three
  separate reads, a change committing between them could be half seen and
  its other half never sent), and the last batch ends at the store's cursor
  (a full snapshot leaves tombstones out, so the next delta sent the last
  removal again). `TestSyncEndsAtTheStoreCursor` fails without the fix.
- New record kind `kb-cache` (`knowledgebase cache verify` and `clear`); `kb-server-info`
  gained `server_url`, `auth` and `counts`, which the client fills and
  `/info` never sends. Schemas, the domain golden, `.design/02`, `09`, `10`,
  `11` and the glossary (Cache, Read-through, Tombstone) follow. ADR 0008 is
  amended: a cache bound to another URL is reset by `knowledgebase cache clear`, never
  automatically, so pending changes are not lost to a changed setting.
- Decisions recorded in `.design/10-cli.md` and `11`: naming entries and
  filtering them in one command is a usage error; `--key` values OR within a
  key and AND across keys; tags are normalised before filtering; problems
  about a read name the server URL, or offline the cache file, as their
  path; the offline age line is a note, so `--strict` pipelines survive a
  recent cache, and a never-synced cache is a warning; online reads beside a
  foreign or corrupt cache still answer, warn once and do not write; `knowledgebase
  status` never creates the cache and exits 3 when the server does not
  answer; `login --token-file` records the file rather than copying the
  secret, and `logout` deletes only knowledgebase's own token file and says what still
  holds a token; completion reads the cache read-only within 300 ms. The
  read-through merge (newer copy wins: by sequence, else `updated_at`, a read
  never beating a synced copy on a tie or reviving a tombstone) is in `11`.
- Performance (`BenchmarkCache20k`, development host): a full sync of 20,000
  entries into an empty cache 2.6 s, and 4.5 s for a `--full` over a full
  one; a 1,000-entry type list 9 ms, an FTS query 0.4 ms, a key filter
  0.12 ms. The first version took 107 s: it deleted search rows by the
  `UNINDEXED` `entry_id` column, a scan per write. Search rows now share the
  entry row's `rowid`. The store has the same pattern (issue 10).
- `scripts/check.sh`: the stub-era extra govulncheck scans of `render` and
  `store` are gone (both binaries link them, and `knowledgebase` links the cache), and
  the static `knowledgebase` is checked offline: `--offline status` answers without
  making a cache, and `--offline sync` exits 3.
- Open questions 8 (tag metadata), 9 (FTS5 fallback warning) and 17 (history
  pagination) are answered in the design and their rows deleted; 13 is
  narrowed to step 11's pending warning. Issues filed: 09 (sync never
  carries type or key deletions) and 10 (the store's search-row delete is a
  scan). Issue 07 (the `kb-entry` schema and `status: pending`) is left for
  step 11, which builds the overlay; step 10 creates the pending tables and
  counts them, and never marks an entry pending.

## References

- `.design/11-client-cache-and-sync.md`
- `.design/09-api.md`
- `.design/10-cli.md`
- `docs/adr/0008-client-cache.md`
