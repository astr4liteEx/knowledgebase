# 0003 — Every entry write is a change

Status: accepted (2026-11-28)

## Context

Clients propose additions and edits; an admin reviews them. The server must
keep a log, allow reverts and avoid publishing a half-applied batch. The
admin UI also edits entries. Two write paths would drift in validation,
checks and history.

## Decision

Every entry mutation, from the client or the admin UI, is an atomic
**change**: a batch of `add`, `set` and `remove` ops with a message, base
revisions and a diff. A change moves through validation, optional policy
checks, approval and application. Applying it writes all entry revisions,
index updates and audit records in one SQLite transaction.

Types, key definitions, check configuration, settings, tokens and backups are
admin-only configuration writes. They are audited and versioned where it
matters, but they are not entry changes: they are not client proposals and do
not go through the review queue.

## Alternatives

- **Direct writes plus a separate audit table.** Simpler, but easy to bypass,
  and revert needs a second mechanism.
- **Git commits as the change record.** Good diffs, but requires a working
  tree, conflict handling and another source of truth; the database still
  needs current-state queries.
- **One op per change.** Loses atomicity for a batch that adds an entry and
  links another to it.

## Consequences

- A change is the unit of review, checks, history, revert and idempotency.
- Clients may generate an ID for a new entry and link to it in the same
  change.
- Base revisions are checked at creation and again at apply; a concurrent
  write makes the change stale instead of overwriting it.
- The admin UI is honest: saving an entry creates a change, even when the
  change is auto-approved.
- Direct database edits are forbidden, including in tests except where the
  test is explicitly about the store.
