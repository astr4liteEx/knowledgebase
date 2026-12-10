# 16 — Live updates and sync watch

Status: done
Depends on: 15
Owner: agent

## Goal

Make open pages, especially filtered entry search results, reflect changes
made elsewhere without requiring a manual reload.

## Work

- [x] Resolve [ADR 0015](../docs/adr/0015-live-invalidations.md). Add bounded,
      authenticated SSE streams using post-commit invalidation hints; never
      treat stream messages as entry records or a durable sync log.
- [x] Register a subscription before the initial refresh; refresh again on
      reconnect. Coalesce bursts and recover from buffer overflow, server
      restart, missed hints and slow readers with a full invalidation or
      reconnect. Include heartbeats, limits, backoff and proxy guidance.
- [x] Connect the entries list, retaining its current query and filters;
      refresh when safe, or offer a visible refresh if doing so would disrupt
      reading or unsaved work. Update permitted dashboard/review, entry,
      check and backup status views. Warn on a stale editor without replacing
      its form; server-side base-revision checks remain authoritative.
- [x] Preserve manual refresh and polling fallback for JavaScript-off and
      disconnected clients. Avoid duplicate handlers and excess requests
      across htmx swaps and browser tabs.
- [x] Add `knowledgebase sync --watch`: normal sync at startup, after relevant hints
      and after reconnect, using the existing cursor for correctness.
      Document JSON Lines/quiet, interrupt, EPIPE, retry and offline behaviour.
- [x] Re-evaluate permissions on open streams and terminate or restrict
      them after token revocation, account disable or role changes. Keep
      cookies on same-origin UI paths and bearer credentials in headers.
- [x] Update API, CLI, UI, operations and security design, help, `--describe`,
      completion and operator proxy examples.

## Acceptance

- [x] Two-browser tests demonstrate that an applied add, edit and removal
      update an existing filtered search and dashboard; no other person's
      unpublished proposal or unauthorized data is exposed.
- [x] A rolled-back transaction sends no committed-change hint. A change in
      the subscribe/read race, a dropped event, overflow, disconnect and
      restart converge to current state. Dirty editor text survives and a
      stale submission still fails.
- [x] A stream cannot retain access after account disable, token revoke or
      scope reduction. Connection limits, backpressure, cancellation and
      timeouts are covered under `-race`.
- [x] Watched sync catches up after a missed event, interruption and restart;
      output is valid `kb-sync` JSON Lines, `--quiet` is quiet, and `--offline`
      is refused. Concurrent watchers sharing a cache either operate safely
      or refuse with a clear lock error; neither can corrupt its cursor.
- [x] Measure local delivery and UI convergence with 100 concurrent
      connections and 20,000 fixture entries: target p95 under 2 s for a
      delivered invalidation and 3 s for a visible refresh. Record the
      hardware, workload and results; any miss blocks acceptance until
      fixed or explicitly accepted in the release gate.
- [x] `go test -race ./internal/server/... ./internal/client/... ./internal/cli/...`
      and `scripts/check.sh` pass; full and slim container CI are green.

## Notes

- The stream is `GET /admin/live` (session cookie) and `GET /api/v1/live`
  (bearer token). The store reports each committed write to the server after
  `COMMIT`; a local `internal/live` hub fans coalesced invalidations out,
  replays from a 1,024-entry ring, and sends a reset when a position is
  unknown.
- `web/static/live.js` refreshes marked views only when they changed and
  nobody is using them, and offers a refresh otherwise; one tab per browser
  holds the stream. `knowledgebase sync --watch` follows the same stream by cursor.
- An htmx fragment now skips the exact match count, which cost a scan of
  every match on each live refresh; the full page still counts. A full-text
  list joins the FTS index so the match drives the query instead of being
  probed per candidate row.
- `internal/server/testdata/live/browser.mjs` drives two real Chromium
  windows over CDP with Node's built-in WebSocket: a filtered search and a
  dashboard must follow an applied add, edit and removal without reloading,
  keeping the query and filters; an editor must keep its draft and show the
  stale warning. The test skips only where no browser is installed.
- CI run 46654659838 on `9b8736a` passed the check, full container and slim
  container jobs; `scripts/check.sh` passed on a copy identical to that tree.
- Measurement, `KNOWLEDGEBASE_LIVE_PERF=1 KNOWLEDGEBASE_LIVE_PERF_VIEW='q=needle00001&type=note'
  go test -run TestLivePerformance ./internal/server`, with the production
  stream timings: an Intel Xeon E5-2690 v4 with 2 CPUs and Go 1.27.4; 20,000
  published notes; 100 concurrent admin UI streams of a filtered search with
  its page, each rereading the fragment on every invalidation; 30 applied
  adds, edits and removals 300 ms apart. Every one of the 3,000
  (stream, change) pairs converged: delivered invalidation p50 222 ms, p95
  270 ms, max 371 ms; visible refresh p50 262 ms, p95 321 ms, max 386 ms.
  The same fragment benchmarked alone at 20,000 entries: 1.3 ms unfiltered,
  0.8 ms for a query matching one entry and 57 ms for one matching every
  entry (the worst case for a full-text search; the two-browser and
  measurement views are the former two).
- Tests cover rebound behaviour a browser would otherwise hide:
  `TestLiveStreamFiltersChangesByViewer` (another author's proposal is never
  named), `TestLiveStreamResumesOrResets`, `TestLiveStreamLimits`,
  `TestLiveStreamOutlivesServerTimeouts`, `TestLiveStreamEndsOnShutdown`,
  `TestLiveStreamRechecksBeforeDelivering`, `TestRolledBackWriteReportsNothing`,
  `TestSyncWatchCatchesUpAfterAnOutage`, `TestSyncWatchersShareACache`,
  `TestConcurrentOpensMigrateOnce` and `TestApplyBatchCursorOnlyMovesForward`.

## References

- `.design/11-client-cache-and-sync.md`, `.design/12-admin-ui.md`
- `.design/19-collaboration-and-assistance.md`
- `docs/adr/0015-live-invalidations.md`
