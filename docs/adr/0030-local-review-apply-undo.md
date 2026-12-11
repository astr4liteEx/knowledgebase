# ADR 0030: local review is validate, check, apply and undo

- **Status:** accepted in step 02.6.
- **Date:** 2026-12-11.

## Context

The review pipeline was built for two people: an author proposes, a reviewer
approves or rejects, an admin can force a blocked change, and the author can
withdraw. The solo core has one local user. The policy half of that workflow is
unnecessary, but the safety half — structural validation, checks, a diff, one
atomic apply, revisions and history — is the reason the store is trustworthy.

## Decision

The default product keeps `stage`, `validate`, `check`, `diff`, `apply` and
`undo` and removes reviewer assignment, approve/reject, withdraw, force,
four-eyes, apply-when-ready and the review queue.

- `entry add/set/unset/remove/revert` stage a `kb-change` with before/after
  snapshots and a base revision. Nothing is published.
- `change validate` rechecks structure against the live database.
- `change check` runs the configured checks synchronously and stores the runs.
- `change diff` prints the structured fields and a text diff.
- `change apply` validates and checks again, then applies every op or none in
  one transaction. A failed required check, stale base revision or store error
  writes no content.
- `change undo` builds an inverse change from the apply's oplog rows and
  applies it; it refuses when an entry no longer matches the state the change
  produced. `type undo` and `key undo` restore a definition from its oplog row.
  Undo is a new change and is itself reversible.

Every apply writes one append-only oplog row per operation with actor, time,
action, target, change ID, before/after revision, before/after JSON and result.
Definition writes record the same shape. Tokens, sessions, prompts and client
data never enter the oplog.

Old change records are not rewritten. A stored `approved` reads as `applied`;
`pending`, `checking` and `ready` read as `staged`; `blocked` reads as `failed`;
`rejected` and `withdrawn` stay history. The old states are not active.

## Consequences

The same person is author and reviewer; checks and the atomic apply are the
safety gate. A later shared-review adapter can add accounts and approval
outside the core without redefining the change, revision or oplog records.
Backups carry the oplog; content-only export does not.
