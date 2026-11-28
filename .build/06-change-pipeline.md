# 06 — Change pipeline and checks

Status: todo
Depends on: 03, 04, 05
Owner: -

## Goal

The core review path: propose a change, validate it structurally, run policy
checks in stages, approve/reject/force it, apply it atomically, record history
and audit, and revert it. Includes the check runner and the themis preset
configuration (the UI comes in step 07).

## Suggested order

1. Change service + structural validation + diff + apply + approve/reject/
   withdraw, with no policy checks. This is the vertical slice.
2. Check definitions/sets + worker + builtins + command/HTTP protocol.
3. Force + post-apply checks + revert + restart recovery.

## Work

- [ ] `internal/change`:
  - create change: op validation, base revs, idempotent ID, limits, diff;
  - state machine: pending/checking/ready/blocked/failed/approved/rejected/
    withdrawn/stale/applied;
  - structural validation using `internal/domain` against the resulting
    state, at creation and before commit;
  - deterministic structured diff and unified text diff;
  - approve, reject, withdraw, recheck, force;
  - apply transaction via `internal/store`, with revs, sequence, history,
    changelog, audit;
  - revert: build a change from one or more revisions;
  - remove cleanup: refuse referenced entries, add link removals for
    `--cleanup`;
  - stale handling, no rebase.
- [ ] `internal/check`:
  - check and check-set definitions (builtin/command/http), validation;
  - worker with persisted jobs, concurrency 2, per-check timeout, change
    budget, restart recovery;
  - staged temp directory (`change.json`, `entries/*.json|md|txt`), scrubbed
    env, `env_from`, no shell, process-group kill;
  - problem parsing/mapping (`path` -> entry, optional `x-kb-entry`/
    `x-kb-field`), dedupe, caps;
  - builtin checks: required-tags, required-links, key-collisions,
    title-unique, render;
  - command and HTTP kinds; exit code semantics;
  - global + type sets, stage order, stop_on_error, strict, optional/disabled;
  - force: structural gate, apply, then queue policy checks as
    `queued-after-force` and attach results.
- [ ] API endpoints: `/changes` list/create/get, withdraw, recheck, approve,
      reject, force; check/check-set CRUD and test; audit reads.
- [ ] Seed check definitions and sets:
  - `secrets`, `spell`, `style`, `lint` command presets;
  - `baseline`, `full`, `commands`, `minimal`;
  - themis binary/backends pinned later in step 13; tests use a fake.
- [ ] Tests:
  - state transition matrix including illegal transitions;
  - stale at creation/apply; atomic rollback;
  - every structural rule;
  - required/warning/optional/missing/timeout checks;
  - force matrix (scope, reason, structural refusal, post-apply problems);
  - idempotency and ID reuse;
  - revert of add/set/remove/cleanup;
  - restart recovery;
  - check protocol with a fake script, HTTP checker with `httptest`;
  - golden change records and diffs.

## Acceptance

- [ ] A client-style POST creates a change; checks run; it becomes `ready`
      or `blocked`; approval applies it and publishes entries.
- [ ] A stale base rev returns 409 and writes nothing.
- [ ] A structural failure is refused even with force; force with a policy
      failure applies and later attaches the problems, flagged and audited.
- [ ] Rejection requires a reason and writes nothing.
- [ ] A referenced entry cannot be removed without cleanup; cleanup removes
      the links in the same change.
- [ ] A revert produces a new change and restores the snapshot.
- [ ] The worker restarts mid-run without duplicate applies or lost forced
      results.
- [ ] Check logs are truncated at 4 MiB and never contain server tokens.
- [ ] `scripts/check.sh` green; API/change goldens stable.

## Notes

- Force never skips structure (ADR 0007). Implement structural validation as
  a separate function usable without the check runner.
- Checks run against the resulting state, not just the new entries; a removal
  that breaks a link is caught by structure, not a policy check.
- The themis preset in this step configures commands; the actual binary and
  backends arrive with the image in step 13. A fake checker covers tests.

## References

- `.design/07-review-pipeline.md`
- `.design/08-checks.md`
- `.design/03-domain-model.md`
- `docs/adr/0003-entry-writes-are-changes.md`
- `docs/adr/0004-checks-are-staged-and-external.md`
- `docs/adr/0007-force-never-bypasses-structure.md`
