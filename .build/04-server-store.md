# 04 — Server store

Status: done
Depends on: 02
Owner: agent

## Goal

The SQLite store: schema and migrations, entry/type/key CRUD, indexes, FTS,
revisions and history, change application primitive, sync cursor, tombstones,
tokens, sessions, audit and settings. No HTTP and no check runner.

## Work

- [x] `internal/store` open/config:
  - `modernc.org/sqlite` pinned; WAL, foreign keys, busy timeout,
    `synchronous=NORMAL`, read pool;
  - `PRAGMA user_version`/migrations embedded from `internal/store/migrations`;
  - a single writer connection owned by the store.
- [x] Tables:
  - `types`, `key_defs`, `entries`, `entry_versions`, `entry_tags`,
    `entry_keys`, `entry_links`, `entries_fts`;
  - `changes`, `change_ops`, `check_runs`, `checks`, `check_sets`,
    `tokens`, `sessions`, `audit`, `settings`, `meta` (cursor).
  - `STRICT` tables where types allow; UTC RFC 3339 text timestamps.
- [x] Entry operations:
  - get by ID/slug, list with type/tag/key/query/status filters and
    pagination; `lookup` by key values; tag counts;
  - insert/update/delete primitives used only by the apply transaction;
  - index/FTS maintenance in the same transaction;
  - version rows and history reads.
- [x] Apply primitive:
  - one `BEGIN IMMEDIATE` transaction for a change's ops, base-rev checks,
    sequence allocation, entry writes, tombstones, audit/changelog row;
  - a failure leaves no partial state (test with an injected error);
  - the full change service and checks are step 06.
- [x] Type/key operations:
  - create/update with base rev; delete only when unused;
  - list/get; type revision rows/audit;
  - validation is passed in from `domain` (store does not reimplement it).
- [x] Sync:
  - delta by `updated_seq`, tombstones, batching, `more`;
  - full snapshot; cursor semantics.
- [x] Tokens/sessions:
  - hash storage, prefix lookup, scopes, disable/revoke, last-used,
    session expiry and CSRF secret; no plaintext tokens.
- [x] Audit and settings read/write.
- [x] FTS5 check: build the virtual table; if the driver lacks FTS5, fall
      back to indexed `LIKE` and record the capability in `meta`.
- [x] Tests: migrations from empty, CRUD, filters, lookup, sync delta/full,
      history, tombstones, apply atomicity, token hashing, concurrent
      readers + one writer.
- [x] Benchmark 20,000 entries: insert, full/incremental sync, list, lookup.

## Acceptance

- [x] A temp database migrates from empty in one call and is usable.
- [x] A store test applies a change with add/set/remove and reads the
      resulting entries, history, indexes and tombstones.
- [x] A failed apply leaves the previous state and cursor intact.
- [x] Sync returns exactly the rows after a cursor, including a tombstone,
      and `more` is correct.
- [x] FTS query works or the documented fallback is active and reported.
- [x] No plaintext token is stored or logged.
- [x] Benchmarks meet the guardrails in `.design/15-testing-and-release.md`.
- [x] `go test -race ./internal/store ./...` and `scripts/check.sh` pass.

## Notes

- Keep SQL in the store package; handlers and the CLI never open the DB.
- The store uses the domain's validated records; it rechecks base revisions
  and uniqueness at commit because it is the last line of defence.
- Do not add a second writer connection. Reads may use a pool.

### Implementation notes

- The writer is one `*sql.DB` with one connection and a mutex; writes use a
  manual `BEGIN IMMEDIATE` on a `*sql.Conn`. Reads use a separate four-connection
  pool, so WAL readers keep working during a commit.
- `entry_versions` is keyed by `(entry_id, sequence)`, not by revision. A
  tombstone's canonical bytes can equal its last published revision when the
  timestamps are fixed, and the history still needs both applied revisions.
- A tombstone keeps the title, type, slug and content for history, but clears
  tags, keys and links and removes the tag/key/link/FTS rows. Removing a
  referenced entry is refused after all ops have been applied, so cleanup in
  the same change works.
- Entry links are inserted after every entry in a change has been written, so
  an add may link to another add later in the same change.
- Type and key deletes are hard deletes when unused. The v1 sync shape has no
  type/key tombstones; a client that missed a delete refreshes with a full
  sync. Tombstone entries do not block deleting their type.
- `PutType`/`PutKey` increment the sync cursor and write an audit record;
  the type audit detail holds the before and after definitions. A type edit
  revalidates every published entry of that type, and a key edit revalidates
  entries carrying the key, before the transaction commits. The database file
  is created mode 0600.
- FTS5 is available in `modernc.org/sqlite` in this build. `Open` still has the
  fallback: if the virtual table cannot be created it records `fts=like` in
  `meta`, and `ListEntries` searches title, summary and `search_body` with
  `LIKE`. A test forces the fallback path.
- Tokens store only a SHA-256 hash and an 8-character prefix; sessions store
  hashes of the session and CSRF values. The raw values are returned once.
  Last-used/last-seen writes are throttled to once a minute.
- `Apply` has an unexported test hook before each op to inject a mid-change
  failure; the test proves the entry writes, change row and cursor all roll
  back.
- Entry decoding in `internal/domain` uses `encoding/json/v2` with an embedded
  extras map; content is still decoded with `UseNumber`. The one-pass decode
  keeps lookup of 10,000 entries inside the performance guardrail.
- Benchmark on the development host (20,000 entries, full sync in 5,000-row
  batches): full sync 318 ms, list 27 ms, lookup of 10,000 values 164 ms, apply
  of 500 adds 314 ms. These are inside the design guardrails; record new
  numbers when the store or SQLite version changes.

## References

- `.design/03-domain-model.md`
- `.design/07-review-pipeline.md` (apply and history)
- `.design/09-api.md` (sync shape)
- `.design/11-client-cache-and-sync.md` (cursor semantics)
- `docs/adr/0006-sqlite.md`
