# 0015 — Live invalidations, authoritative reads

Status: accepted; implementation in progress.

## Context

The owner wants pages, including entry search results, to reflect changes made
elsewhere. The current UI polls some operations and requires refresh for
others. The sync cursor already defines authoritative client state.

## Decision

Use bounded, authenticated Server-Sent Events as coalescible invalidation
hints. Send no entry content or secrets and emit transaction-related hints
only after commit. The client fetches the current authorised state; a
watched CLI sync uses the existing sync cursor. Subscribe then refresh on
each connection, reconnect with backoff, and fall back to periodic/manual
refresh when the stream is unavailable. Preserve unsaved edits and optimistic
concurrency. Recheck access on revocation and while streams are open.

As built:

- `GET /admin/live` (session cookie, same origin) and `GET /api/v1/live`
  (bearer token) serve one stream format. Events are `ready`, `reset`,
  `sync` (`{"cursor":n}`), `change` (`{"id":...}`, or `{}` for every
  change), `backup` and `auth` (the credential lost access; the stream
  ends). Comment lines are heartbeats.
- The store reports what each write transaction changed only after its
  `COMMIT`; a rolled-back write reports nothing. A sync invalidation goes to
  principals that may read, a change invalidation to reviewers and the
  change's author, a backup invalidation to admins.
- Each event's `id` is a position in one server process's recent history.
  A reconnect sends it back (`Last-Event-ID`, or `?since=` for a page's
  first connection) and replays what it missed that it may see; a position
  from another process, or older than the last 1,024 invalidations, gets a
  `reset`. A page takes its position before it reads, so a commit racing the
  page is replayed.
- Each stream holds a coalesced, bounded set of pending invalidations
  (many changes collapse to "every change"), writes at most every 250 ms,
  rechecks its credential before every delivery and every 20 s heartbeat,
  and drops a reader that does not take a write within 10 s. Limits: 256
  streams, 16 per principal (429 with `Retry-After`).
- The browser keeps one stream per browser, shared between tabs, and reads a
  view again only when it changed and nobody is using it; otherwise it
  offers a refresh. Polls skip their requests while a stream is open.
  `knowledgebase sync --watch` syncs by its cursor after every reconnect and
  invalidation.

This is not a durable event log, exactly-once delivery, a second database
writer or a guarantee that every intermediate state is shown. See
[design 19](../../.design/19-collaboration-and-assistance.md) and
[step 16](../../.build/16-live-updates.md) for limits and acceptance.

## Alternatives and consequences

- Polling alone is simpler but delays updates and adds repeated requests.
- WebSockets or a durable broker add bidirectional/stateful infrastructure
  that is not needed to tell a client to refetch.
- Long-lived streams require bounded buffers and connection counts,
  heartbeat/proxy timeout configuration and tests for lost events,
  permissions and recovery. This revises the earlier “polling suffices”
  non-goal while retaining polling as a fallback.
- Streams recheck credentials before delivery and on heartbeats, in addition
  to in-process access notices. As amended by ADR 0006, offline token writes
  refuse while the server holds the data directory lock.
