# 0008 — The client cache is always on and explicitly synced

Status: accepted (2026-11-28)

## Context

Clients should read quickly and work offline, and a client's pending changes
must remain visible locally while review is in progress. The brief was unsure
whether the cache should be opt-in.

## Decision

The client always has a local SQLite cache under
`$XDG_DATA_HOME/knowledgebase/cache.sqlite`. Reads are online by default and written
through to the cache; `knowledgebase sync` pulls deltas by cursor and `knowledgebase sync --full`
rebuilds. `--offline` reads only the cache. Pending changes and their overlay
always live locally. The cache is bound to the server URL and reset if the
URL changes.

Amended 2026-11-30 (build step 10): the reset is the user's, not automatic.
A cache bound to another URL is refused by sync and offline reads until
`knowledgebase cache clear`, which asks before it deletes pending changes, so they are
never lost by changing a setting. Online reads still answer, without writing
through.

## Alternatives

- **Opt-in cache.** No local data unless enabled, but `--offline` and pending
  overlays need a separate store anyway, and the feature becomes hard to
  reason about.
- **Offline-first reads with background sync.** Fast pipelines, but stale
  results are the default and a pipeline author may not notice. The CLI's
  output is data, so freshness should be explicit.
- **No cache; always online.** Simple, but fails the brief's offline and
  pending-local requirements.

## Consequences

- Read-through cache writes are best-effort; a read must not fail because the
  cache is locked or unwritable, except in `--offline` mode.
- `knowledgebase status` reports the cursor, cache age, pending count and server health.
- The cache is not encrypted; it inherits the data directory's permissions.
  Content is not assumed secret, and the server remains the source of truth.
- Sync never includes another author's pending change, check logs, tokens,
  check configuration or audit records.

## Amended 2026-12-01: definition deletions

Deleting a type or key definition allocates a sync sequence and retains a
name-and-sequence tombstone. The server sends the latest tombstone for each
currently deleted name in both full and incremental syncs; recreating the
name removes its tombstone and sends the newer definition. The client keeps
those tombstones to reject stale sync batches and in-flight read-throughs.
This also makes a deletion publish the usual live sync invalidation.

The server migration backfills still-deleted names from the append-only audit
log at new cursor positions. Old clients ignore the new response members and
must be upgraded. When an old cache containing definitions migrates, the new
client requires one explicit `knowledgebase sync --full` before incremental sync, because
an older client may already have advanced past a deletion it ignored. Stop
older knowledgebase processes that share the cache before upgrading it. The reset
preserves pending changes and commits with the first batch; it clears the
requirement in that transaction, so an interrupted sync resumes. A new
client warns when an older server lacks the capability: it cannot guarantee
incremental definition deletions until the server is upgraded.

A full sync is a sequence of individually consistent batches, not one
point-in-time snapshot held open across requests. Its initial `since=0`
batch omits deleted-entry tombstones, but later batches are ordinary deltas
and may include them. Suppressing those later tombstones could miss an entry
deleted after an earlier batch had already cached it. They are applied and
counted normally; after the final cursor, a no-change sync sends none again.
Interrupted full syncs resume from the last committed cursor.
