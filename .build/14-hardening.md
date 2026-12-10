# 14 — Hardening and v0.1

Status: in-progress
Depends on: 15, 16, 17, 18
Owner: agent

## Goal

Prove the design under load, failure and review; fix what the proof finds;
tag v0.1.0 with documentation that matches behaviour.

## Work

- [ ] Threat review against `.design/14-security.md`:
  - token/session/CSRF/XSS/checker/template/force paths;
  - GitHub OAuth, pending accounts, roles, personal/service token revocation,
    live event authorisation and AI/MCP trust boundaries;
  - attempt each threat-table row; record the result;
  - confirm no secret/token, OAuth code, or real model prompt or response in
    logs, errors, goldens or the repository.
- [ ] Load and soak:
  - 20,000 entries; full/incremental sync; lookup 10k; 500-op change;
  - two clients proposing concurrently; stale handling;
  - 24h soak with checks/backups; no leak/growth beyond expectation.
  - live event connections, reconnects, slow readers and watched syncs;
    record results and any agreed deviation.
- [ ] Failure drills:
  - kill the server during checks and during apply;
  - corrupt the cache; rebuild;
  - full disk (backup/check temp);
  - missing prosecheck backend; recheck after install;
  - revoke a token mid-session; 401 and session invalidation.
  - revoke/disable an account while its stream is open; test GitHub and model
    provider outages without losing the bootstrap recovery path.
- [x] Backup/restore drill:
  - restore the latest backup into a fresh data dir;
  - compare counts, types, keys, sample entries, changelog tail;
  - start a second instance on another port and run a client flow.
- [ ] CLI conformance:
  - run the `.design/10-cli.md` checklist on every command and `knowledgebase-stats`;
  - terminal table/detail, pipe, EPIPE, malformed input, `--describe`,
    completion, exit codes.
- [ ] Admin UI review (the Glance look of ADR 0013, issue 11):
  - keyboard-only pass, dark/light toggle, responsive review page, CSP, XSS
    fixtures;
  - permission matrix for pending/viewer/contributor/reviewer/admin and
    legacy tokens, including AI drafting and live-update access;
  - force dialog wording and post-apply problems.
- [ ] Exercise the local MCP server with a fake client, and AI drafting with
      a fake provider; check read-only defaults, proposal opt-in and scope
      enforcement.
- [ ] Dependency and release:
  - `govulncheck` clean or documented exceptions;
  - licence/attribution for htmx, JetBrains Mono and vendored schemas;
  - reproducible build check; image digest; archive checksums.
- [ ] Documentation audit:
  - README quick start on a clean host;
  - `.design` vs behaviour; update docs/ADRs for every deviation;
  - `.build` statuses and notes complete.
- [ ] Tag `v0.1.0`; release notes list known limitations and the force/
      secrets policy explicitly.

## Acceptance

- [ ] Every item above is checked, with a note or a linked issue for any
      exception.
- [ ] No known high-severity security issue is open.
- [ ] Load targets from `.design/15-testing-and-release.md` are met or the
      deviation is documented with numbers.
- [x] Restore drill passes and is written up.
- [ ] `scripts/check.sh` and the container job are green on the tagged commit.
- [ ] A clean-host quick start works exactly as the README says.
- [ ] The repository contains no client data, secrets or real scans.
- [ ] `v0.1.0` archives, checksums and images exist; the tag's notes match.

## Notes

- 2026-12-01: `scripts/check.sh` passed before and after the issue 04, 05,
  09, 10 and 13 work, including race tests, both binary vulnerability scans, the
  end-to-end flow and release snapshot. These are not final gate runs.
  One intermediate race-test run failed when build and test directories
  disappeared from shared `/tmp`; the cause was not established. The full
  rerun with an isolated `TMPDIR` passed.
- Full and slim Compose images built and passed `scripts/container-smoke.sh`
  at commits `27edc23`, `ae93e99` and `b46f690`, including proposal,
  approval, sync and backup/restore verification. The slim image reported
  disabled policy checks. These are not the final tagged-commit jobs.
- 2026-12-02 restore drill: `scripts/e2e.sh` backed up a running source,
  verified the snapshot and restored it to a fresh directory. A second
  server ran on a different port while the source stayed up. Both reported
  schema 5, 2 entries, 4 types, 5 keys, 3 changes and cursor 11; all type,
  key and published-entry records and the latest 20 changelog records matched.
  A separate client synced, read offline, proposed and approved a new note on
  the restored server, and confirmed the note was absent on the source.
  The fixture uses invented content and deliberately disables policy checks;
  checks and failure handling remain separate release-gate items.
- Issue 01: step 15 had already repaired request IDs in logs; new regression
  tests compare the logged ID to response headers and API errors and check
  that credentials, query strings and path parameters stay out of logs.
- Issue 03: `/api/v1/info` stays public and does not expose monitoring
  details; ADR 0019 and the operations documents describe the existing
  authenticated alternatives and dashboard limits.
- Issue 04: token creation and revocation now take the data directory lock;
  token listing is read-only. See the issue and ADR 0006 for the decision.
- Issue 05: a fresh server now refuses a missing, unreadable or malformed
  bootstrap token before creating its data directory, lock or database.
- Issue 09: definition deletions now have sync tombstones and live cursor
  invalidations. Migrated caches with definitions require one full sync;
  older servers warn and cannot guarantee incremental deletion tracking.
- Issue 13: the design now documents that full-sync continuation batches may
  include entry tombstones. Tests cover historical and concurrent deletions
  and resumption after interruption; the final cursor prevents repeats.
- Issue 10: stable search IDs remove the FTS write scan; a 500-op apply to a
  20,000-entry store measured 5.762 s before and 0.729 s after (one sample
  each). The issue records the host, command and migration/restore tests.
- Store-level 20k benchmark, single sample on the same host: full sync
  314 ms, 500-entry incremental sync 15.6 ms, lookup of 10k values 169 ms,
  500-op apply 571 ms (after the incremental-sync fixture), FTS query 1.27 ms
  and `VACUUM INTO` 224 ms. These are not end-to-end client, backup-manager,
  memory or soak measurements; the load/soak item remains open.
- This step is allowed to change code, tests, docs and the design. It is not
  a bug-fix-only step; if the design was wrong, fix the design and its ADR.
- Steps 15–18 must be done before this gate; steps 19–24 are explicitly
  post-release and are not blockers. File other ideas rather than silently
  expanding this release.
- The release notes must say that force can publish secrets and that checkers
  run with server privileges.

## References

- `.design/14-security.md`
- `.design/15-testing-and-release.md`
- `.design/13-operations.md`
- `.design/17-non-goals-and-roadmap.md`
