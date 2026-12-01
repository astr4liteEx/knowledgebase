# 0015 — Live invalidations, authoritative reads

Status: proposed; not implemented.

## Context

The owner wants pages, including entry search results, to reflect changes made
elsewhere. The current UI polls some operations and requires refresh for
others. The sync cursor already defines authoritative client state.

## Proposed decision

Use bounded, authenticated Server-Sent Events as coalescible invalidation
hints. Send no entry content or secrets and emit transaction-related hints
only after commit. The client fetches the current authorised state; a
watched CLI sync uses the existing sync cursor. Subscribe then refresh on
each connection, reconnect with backoff, and fall back to periodic/manual
refresh when the stream is unavailable. Preserve unsaved edits and optimistic
concurrency. Recheck access on revocation and while streams are open.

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
