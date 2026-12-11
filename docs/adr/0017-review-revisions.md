# 0017 — Request revisions without rewriting changes

Status: historical proposal; not implemented, and superseded by the solo rehaul (2026-12-11).

## Context

The existing review pipeline makes rejection final and has no amendment of a
pending change. A team needs to ask an author for corrections while keeping
the reviewed content, checks, decisions and audit trail intelligible.

## Proposed decision

Add “request changes” as a reviewer action with a required reason. Preserve
the existing change status contract by storing it as a rejection with
distinguishable additive reason/decision metadata. Offer the author a
prefilled new change linked to its predecessor. A new submission has a new
ID, fresh base revision checks, validation and policy runs; it needs its own
review. Never silently change an already-reviewed snapshot or automatically
merge prose. The UI can highlight word changes inside the existing line
diff without removing text alternatives.

This is a proposal for post-release
[step 19](../../.build/19-review-revisions.md), not a claim that the
current pipeline supports amendment.

## Alternatives and consequences

- In-place amendment is more compact but introduces races with check workers,
  stale reviewer decisions and old clients. It is deferred.
- A new wire status would break clients that validate the current status
  enum; additive metadata plus the existing rejected state keeps them able
  to interpret the decision.
- A linked new change may need manual conflict resolution. Cross-linking,
  races and attribution must be tested, including older clients and schemas.
