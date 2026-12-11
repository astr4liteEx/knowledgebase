# 0007 — Force never bypasses structure

Status: superseded by ADR 0030 (2026-12-11); original accepted 2026-11-28.

> Historical decision. The solo core has no force flag, token scope or forced
> change. ADR 0030 replaced it with validate, check, apply and undo; structural
> validation still always runs. This record is kept for history.

## Context

The brief allows a force flag to bypass checks. Some checks are policy
(spelling, style, a false-positive secret); others are what makes the data
usable (a field of the right type, a link to an existing entry, a base
revision that has not moved). Bypassing the second kind corrupts the store.

## Decision

`--force` requires a token with the `force` scope (v1: admin only) and a
mandatory reason. It bypasses **policy** checks only. Structural validation
always runs: schema and field constraints, key format, link and relation
integrity, slug and ID uniqueness, and base revisions. A structural failure
refuses the change even with force.

Policy checks still run after a forced change applies, so their problems are
visible and audited; they simply do not block. A forced change is flagged in
the UI and audit log. Secrets are policy: a forced change can publish content
the secrets check flags. The UI says so, shows the problems when they arrive,
and the reason is mandatory.

## Alternatives

- **Force bypasses everything.** Fast, but can publish malformed entries,
  dangling links and duplicate slugs.
- **Secrets are a hard block.** Safer, but a false positive would require an
  allow-list change before any work can continue; the owner chose visibility
  plus accountability instead of a hard block.
- **Two force levels (structure-preserving and total).** More precise, more
  UI and token complexity; nobody asked for the second level.

## Consequences

- Force is a reviewed, audited administrative action, not a client escape
  hatch in v1.
- A forced change can be reverted like any other; the audit records both the
  force and any later problems.
- The admin UI's force dialog must show the policy checks that will not gate
  the change, state that secrets may be published, and require a reason.
- Structural validation code must be usable without the check runner, because
  force takes that path.
