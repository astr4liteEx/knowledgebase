# 06 — Change pipeline and checks

Status: done
Depends on: 03, 04, 05
Owner: agent

## Goal

The core review path: propose a change, validate it structurally, run policy
checks in stages, approve/reject/force it, apply it atomically, record history
and audit, and revert it. Includes the check runner and the prosecheck preset
configuration (the UI comes in step 07).

## Suggested order

1. Change service + structural validation + diff + apply + approve/reject/
   withdraw, with no policy checks. This is the vertical slice.
2. Check definitions/sets + worker + builtins + command/HTTP protocol.
3. Force + post-apply checks + revert + restart recovery.

## Work

- [x] `internal/change`:
  - create change: op validation, base revs, idempotent ID, limits, diff;
  - state machine: pending/checking/ready/blocked/failed/approved/rejected/
    withdrawn/stale/applied;
  - structural validation using `internal/domain` against the resulting
    state, at creation, before the checks and before the commit;
  - deterministic structured diff and unified text diff;
  - approve, reject, withdraw, recheck, force;
  - apply transaction via `internal/store`, with revs, sequence, history,
    changelog, audit;
  - revert: build a change from one or more revisions;
  - remove cleanup: refuse referenced entries, add link removals for
    `--cleanup`;
  - stale handling, no rebase.
- [x] `internal/check`:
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
- [x] API endpoints: `/changes` list/create/get, withdraw, recheck, approve,
      reject, force; check/check-set CRUD and test; audit reads.
- [x] Seed check definitions and sets:
  - `secrets`, `spell`, `style`, `lint` command presets;
  - `baseline`, `full`, `commands`, `minimal`;
  - prosecheck binary/backends pinned later in step 13; tests use a fake.
- [x] Tests:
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

- [x] A client-style POST creates a change; checks run; it becomes `ready`
      or `blocked`; approval applies it and publishes entries.
- [x] A stale base rev returns 409 and writes nothing.
- [x] A structural failure is refused even with force; force with a policy
      failure applies and later attaches the problems, flagged and audited.
- [x] Rejection requires a reason and writes nothing.
- [x] A referenced entry cannot be removed without cleanup; cleanup removes
      the links in the same change.
- [x] A revert produces a new change and restores the snapshot.
- [x] The worker restarts mid-run without duplicate applies or lost forced
      results.
- [x] Check logs are truncated at 4 MiB and never contain server tokens.
- [x] `scripts/check.sh` green; API/change goldens stable.

## Notes

- Force never skips structure (ADR 0007). Implement structural validation as
  a separate function usable without the check runner.
- Checks run against the resulting state, not just the new entries; a removal
  that breaks a link is caught by structure, not a policy check.
- The prosecheck preset in this step configures commands; the actual binary and
  backends arrive with the image in step 13. A fake checker covers tests.

### Implementation notes

- `internal/check` owns definitions, sets, staged input, builtins, command and
  HTTP execution, problem mapping and the runner. `internal/change` owns the
  state machine, before snapshots, diffs, approval, rejection, force, revert
  and the worker.
- The `changes` table is the durable queue: pending/checking rows are recovered
  on start. `check_runs` is rewritten with every `SaveChange`, so a restart
  never loses or duplicates a run. Force writes `queued-after-force` runs
  before applying and the worker attaches the results; forced applied changes
  with unfinished runs are re-queued on start.
- Command checks get a temp directory with `change.json`, `entries/<id>.json`,
  `.md` and `.txt`. The environment is scrubbed to PATH, HOME/TMPDIR inside the
  temp directory, C/UTF-8 locale, NO_COLOR, TERM=dumb, KNOWLEDGEBASE_CHECK=1 and explicit
  `env`/`env_from` entries. No shell is used; the process group is killed on
  timeout. Output is capped at 4 MiB per stream and problems at 10,000.
- Seed files are `seed/checks.yaml`; `internal/seedstore.Ensure` seeds missing
  keys, types, checks and sets on `init` and `serve`. The prosecheck command
  definitions are configuration only until step 13 supplies the binary.
- API changes accept the design's compact op body (`op`, `entry_id`,
  `base_rev`, `entry`); the service loads before snapshots and base revisions.
  Check and check-set CRUD and a single-check test endpoint are included.
- Structural force refusal is tested with a stale revision; a policy failure
  force test proves the change applies, `failed-after-force` runs attach and
  the audit contains `change.force`.
- Cleanup is composed by callers as a `set` (links removed) followed by the
  `remove` op in one change; the service and store tests cover the atomic
  cleanup. The CLI will build that shape in step 11.
- Goldens live in `internal/change/testdata/golden` (diff) and
  `internal/server/testdata/golden` (change detail and read shapes).

## References

- `.design/07-review-pipeline.md`
- `.design/08-checks.md`
- `.design/03-domain-model.md`
- `docs/adr/0003-entry-writes-are-changes.md`
- `docs/adr/0004-checks-are-staged-and-external.md`
- `docs/adr/0007-force-never-bypasses-structure.md`
