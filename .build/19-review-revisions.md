# 19 — Review revisions and word diffs

Status: todo
Depends on: 14, 15
Owner: -

## Goal

Let reviewers request a revision without losing the reviewed snapshot,
and make small prose changes easier to inspect.

## Work

- [ ] Resolve [ADR 0017](../docs/adr/0017-review-revisions.md). Add a
      reviewer “request changes” action with a required reason, recorded as
      a rejection with distinguishable additive decision metadata and audit
      event. Existing clients still see `rejected`.
- [ ] Let the author prefill and edit a new, linked change from a requested
      revision. Keep the original change, checks and decision immutable.
      Explicitly handle simultaneous requests, concurrent reviewers, stale
      bases, inaccessible predecessors and retry idempotency.
- [ ] Run fresh structural validation and policy checks for the new change;
      preserve assistance provenance and review restrictions when revising an
      agent-assisted change. Require a new review and retain force semantics
      for changes where force is allowed.
- [ ] Add bounded word-level emphasis within the existing line diff in the
      UI. Keep addition/removal text, keyboard access, escaping, reduced
      motion and an accessible non-colour representation. Preserve the
      structured and terminal diff contracts unless explicitly versioned.
- [ ] Update the review pipeline, CLI/API docs and schemas, UI checklist,
      audit documentation and old-client compatibility tests.

## Acceptance

- [ ] Reviewer request → author edit → new change → fresh checks → new
      decision works, and the original remains unchanged and linked.
- [ ] Old clients recognize the decision as a rejection and can still read
      change records; new clients show the distinct reason. Unauthorized
      requests and stale/conflicting submissions fail without mutation.
- [ ] Concurrent decisions and retries cannot attach the wrong review or
      checks to a new change; agent-assisted revisions cannot gain force or
      apply-when-ready through revision.
- [ ] Word diffs are escaped, accessible and deterministic for Unicode,
      long lines, additions/removals and unchanged text; resource bounds are
      tested. Keyboard and screen-reader review is recorded.
- [ ] `go test ./internal/domain/... ./internal/server/... ./internal/cli/...`
      and `scripts/check.sh` pass; relevant container CI is green.

## References

- `.design/07-review-pipeline.md`, `.design/19-collaboration-and-assistance.md`
- `docs/adr/0017-review-revisions.md`
