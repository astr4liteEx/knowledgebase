# 04 — Server store

Status: in-progress
Depends on: 02
Owner: agent

## Goal

The SQLite store: schema and migrations, entry/type/key CRUD, indexes, FTS,
revisions and history, change application primitive, sync cursor, tombstones,
tokens, sessions, audit and settings. No HTTP and no check runner.

## Work

- [ ] `internal/store` open/config:
  - `modernc.org/sqlite` pinned; WAL, foreign keys, busy timeout,
    `synchronous=NORMAL`, read pool;
  - `PRAGMA user_version`/migrations embedded from `internal/store/migrations`;
  - a single writer connection owned by the store.
- [ ] Tables:
  - `types`, `key_defs`, `entries`, `entry_versions`, `entry_tags`,
    `entry_keys`, `entry_links`, `entries_fts`;
  - `changes`, `change_ops`, `check_runs`, `checks`, `check_sets`,
    `tokens`, `sessions`, `audit`, `settings`, `meta` (cursor).
  - `STRICT` tables where types allow; UTC RFC 3339 text timestamps.
- [ ] Entry operations:
  - get by ID/slug, list with type/tag/key/query/status filters and
    pagination; `lookup` by key values; tag counts;
  - insert/update/delete primitives used only by the apply transaction;
  - index/FTS maintenance in the same transaction;
  - version rows and history reads.
- [ ] Apply primitive:
  - one `BEGIN IMMEDIATE` transaction for a change's ops, base-rev checks,
    sequence allocation, entry writes, tombstones, audit/changelog row;
  - a failure leaves no partial state (test with an injected error);
  - the full change service and checks are step 06.
- [ ] Type/key operations:
  - create/update with base rev; delete only when unused;
  - list/get; type revision rows/audit;
  - validation is passed in from `domain` (store does not reimplement it).
- [ ] Sync:
  - delta by `updated_seq`, tombstones, batching, `more`;
  - full snapshot; cursor semantics.
- [ ] Tokens/sessions:
  - hash storage, prefix lookup, scopes, disable/revoke, last-used,
    session expiry and CSRF secret; no plaintext tokens.
- [ ] Audit and settings read/write.
- [ ] FTS5 check: build the virtual table; if the driver lacks FTS5, fall
      back to indexed `LIKE` and record the capability in `meta`.
- [ ] Tests: migrations from empty, CRUD, filters, lookup, sync delta/full,
      history, tombstones, apply atomicity, token hashing, concurrent
      readers + one writer.
- [ ] Benchmark 20,000 entries: insert, full/incremental sync, list, lookup.

## Acceptance

- [ ] A temp database migrates from empty in one call and is usable.
- [ ] A store test applies a change with add/set/remove and reads the
      resulting entries, history, indexes and tombstones.
- [ ] A failed apply leaves the previous state and cursor intact.
- [ ] Sync returns exactly the rows after a cursor, including a tombstone,
      and `more` is correct.
- [ ] FTS query works or the documented fallback is active and reported.
- [ ] No plaintext token is stored or logged.
- [ ] Benchmarks meet the guardrails in `.design/15-testing-and-release.md`.
- [ ] `go test -race ./internal/store ./...` and `scripts/check.sh` pass.

## Notes

- Keep SQL in the store package; handlers and the CLI never open the DB.
- The store uses the domain's validated records; it rechecks base revisions
  and uniqueness at commit because it is the last line of defence.
- Do not add a second writer connection. Reads may use a pool.

## References

- `.design/03-domain-model.md`
- `.design/07-review-pipeline.md` (apply and history)
- `.design/09-api.md` (sync shape)
- `.design/11-client-cache-and-sync.md` (cursor semantics)
- `docs/adr/0006-sqlite.md`
