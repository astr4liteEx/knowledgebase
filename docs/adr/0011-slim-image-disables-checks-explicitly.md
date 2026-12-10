# 0011 — The slim image disables policy checks explicitly

Status: accepted (2026-11-30)

## Context

The full image bundles the pinned prosecheck and its backends, so policy checks
run out of the box. The slim image is for deployments that manage checker
binaries themselves. Without prosecheck, every change would fail its required
checks with `checker exited 3`, even though the operator deliberately chose an
image without them. That is indistinguishable from a broken deployment.

## Decision

The deployment has a `checks.disabled` process setting, set by
`KNOWLEDGEBASE_CHECKS_DISABLED=1`. The slim image's entrypoint sets it when
`/usr/local/bin/prosecheck` is absent. Structural validation still runs. Each
change records one `checks` run with status `skipped` and a message saying
policy checks are disabled, then goes ready; a forced change records
`skipped-after-force`. The server logs a warning, the admin UI shows a banner,
settings report the value, and `/api/v1/info` adds the `checks-disabled`
capability. Mounting a prosecheck binary or setting `KNOWLEDGEBASE_CHECKS_DISABLED=0` turns
policy checks back on; a missing checker with checks enabled is still a failed
run.

## Alternatives

- **Let missing binaries fail.** Honest, but a slim deployment can never
  approve a change, and the failure looks like a bug rather than a choice.
- **Skip checks silently when a binary is missing.** Hides real breakage in a
  full deployment and makes the review record lie.
- **Ship the full image only.** Rejects deployments that already pin and
  manage their own checkers.

## Consequences

- A deployment can state that content was not policy-checked, and the API and
  UI say so.
- A slim deployment's changes have a skipped run, not a passed one; reviewers
  see the difference.
- Turning checks off in a full deployment is possible on purpose. That is the
  same trust boundary as an admin disabling a check.
