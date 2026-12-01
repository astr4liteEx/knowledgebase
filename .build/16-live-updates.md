# 16 — Live updates and sync watch

Status: in-progress
Depends on: 15
Owner: agent

## Goal

Make open pages, especially filtered entry search results, reflect changes
made elsewhere without requiring a manual reload.

## Work

- [ ] Resolve [ADR 0015](../docs/adr/0015-live-invalidations.md). Add bounded,
      authenticated SSE streams using post-commit invalidation hints; never
      treat stream messages as entry records or a durable sync log.
- [ ] Register a subscription before the initial refresh; refresh again on
      reconnect. Coalesce bursts and recover from buffer overflow, server
      restart, missed hints and slow readers with a full invalidation or
      reconnect. Include heartbeats, limits, backoff and proxy guidance.
- [ ] Connect the entries list, retaining its current query and filters;
      refresh when safe, or offer a visible refresh if doing so would disrupt
      reading or unsaved work. Update permitted dashboard/review, entry,
      check and backup status views. Warn on a stale editor without replacing
      its form; server-side base-revision checks remain authoritative.
- [ ] Preserve manual refresh and polling fallback for JavaScript-off and
      disconnected clients. Avoid duplicate handlers and excess requests
      across htmx swaps and browser tabs.
- [ ] Add `kb sync --watch`: normal sync at startup, after relevant hints
      and after reconnect, using the existing cursor for correctness.
      Document JSON Lines/quiet, interrupt, EPIPE, retry and offline behaviour.
- [ ] Re-evaluate permissions on open streams and terminate or restrict
      them after token revocation, account disable or role changes. Keep
      cookies on same-origin UI paths and bearer credentials in headers.
- [ ] Update API, CLI, UI, operations and security design, help, `--describe`,
      completion and operator proxy examples.

## Acceptance

- [ ] Two-browser tests demonstrate that an applied add, edit and removal
      update an existing filtered search and dashboard; no other person's
      unpublished proposal or unauthorized data is exposed.
- [ ] A rolled-back transaction sends no committed-change hint. A change in
      the subscribe/read race, a dropped event, overflow, disconnect and
      restart converge to current state. Dirty editor text survives and a
      stale submission still fails.
- [ ] A stream cannot retain access after account disable, token revoke or
      scope reduction. Connection limits, backpressure, cancellation and
      timeouts are covered under `-race`.
- [ ] Watched sync catches up after a missed event, interruption and restart;
      output is valid `kb-sync` JSON Lines, `--quiet` is quiet, and `--offline`
      is refused. Concurrent watchers sharing a cache either operate safely
      or refuse with a clear lock error; neither can corrupt its cursor.
- [ ] Measure local delivery and UI convergence with 100 concurrent
      connections and 20,000 fixture entries: target p95 under 2 s for a
      delivered invalidation and 3 s for a visible refresh. Record the
      hardware, workload and results; any miss blocks acceptance until
      fixed or explicitly accepted in the release gate.
- [ ] `go test -race ./internal/server/... ./internal/client/... ./internal/cli/...`
      and `scripts/check.sh` pass; full and slim container CI are green.

## References

- `.design/11-client-cache-and-sync.md`, `.design/12-admin-ui.md`
- `.design/19-collaboration-and-assistance.md`
- `docs/adr/0015-live-invalidations.md`
