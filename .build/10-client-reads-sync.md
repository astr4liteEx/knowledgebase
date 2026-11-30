# 10 — Client reads, sync and cache

Status: in-progress
Depends on: 05, 09
Owner: agent

## Goal

The read side of the client: `server login/info/logout`, `entry get`,
`type get`, `key get`, `log`, `status`, `sync`, `cache verify/clear`, the
SQLite cache, read-through, offline mode and search/filters.

## Work

- [ ] `internal/cache`:
  - SQLite at `$XDG_DATA_HOME/kb/cache.sqlite`, `0600`, migrations;
  - tables/indexes from `.design/11-client-cache-and-sync.md`;
  - FTS5 if available, `LIKE` fallback;
  - server URL binding; schema mismatch/rebuild;
  - read-through upserts and pending tables (pending commands in step 11).
- [ ] Sync:
  - `kb sync [--full] [--quiet]`, cursor batching, `more`, tombstones;
  - transaction per batch; resumable; `kb-sync` record;
  - full sync preserves pending changes; foreign URL refusal.
- [ ] `kb server login/info/logout`:
  - login prompts without echo or reads a token file; validates `/info`;
    writes config + `0600` token; logout confirms.
- [ ] Commands:
  - `entry get` (IDs/slugs, filters, query, pagination, emit, detail/table);
  - `entry history`;
  - `type get`, `key get`;
  - `log` (since/until/entry/type/limit);
  - `status` (server + cache + pending + last sync);
  - `cache verify`, `cache clear [--yes]`.
- [ ] Read-through caching on every online read, with warnings on failure.
- [ ] Offline:
  - `--offline` for entry/type/key; clear hints when not synced;
  - no silent fallback when online and unreachable (exit 3 + hint);
  - `log`/writes refused offline as designed.
- [ ] Completion candidates from the cache: types, tags, entry slugs/IDs
      and formats, with a short timeout.
- [ ] Tests:
  - real `httptest` server + temp cache;
  - sync delta/full/tombstone/interrupted/resume;
  - read-through then offline read equals online;
  - FTS and filters; pagination; unknown entry/slug;
  - cache corruption/rebuild; URL change; token file modes;
  - login/logout; 401/403 messages.

## Acceptance

- [ ] `kb server login`, `entry get`, `type get`, `key get`, `log`, `status`,
      `sync` work against a running `kb-server`.
- [ ] `kb sync` then `kb entry get --offline` returns the same records as an
      online read for the same state.
- [ ] A second sync with no server changes is a no-op; a change/tombstone
      syncs exactly once.
- [ ] Server down without `--offline`: exit 3 with a hint; with `--offline`:
      cache data and a clear age warning.
- [ ] A cache from another server URL is refused until cleared.
- [ ] `cache clear` refuses with pending changes unless `--yes`.
- [ ] No token in the cache or logs.
- [ ] `scripts/check.sh` green; CLI goldens stable.

## Notes

- The cache is derived; never make it authoritative for a write.
- Read-through may cache entries newer than the sync cursor; sync merges by
  sequence and revision.
- Use the shared domain records and table renderer; do not duplicate shapes.

## References

- `.design/11-client-cache-and-sync.md`
- `.design/09-api.md`
- `.design/10-cli.md`
- `docs/adr/0008-client-cache.md`
