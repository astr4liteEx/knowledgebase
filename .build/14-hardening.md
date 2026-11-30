# 14 — Hardening and v0.1

Status: todo
Depends on: all previous
Owner: -

## Goal

Prove the design under load, failure and review; fix what the proof finds;
tag v0.1.0 with documentation that matches behaviour.

## Work

- [ ] Threat review against `.design/14-security.md`:
  - token/session/CSRF/XSS/checker/template/force paths;
  - attempt each threat-table row; record the result;
  - confirm no secret/token in logs, errors, goldens or the repository.
- [ ] Load and soak:
  - 20,000 entries; full/incremental sync; lookup 10k; 500-op change;
  - two clients proposing concurrently; stale handling;
  - 24h soak with checks/backups; no leak/growth beyond expectation.
- [ ] Failure drills:
  - kill the server during checks and during apply;
  - corrupt the cache; rebuild;
  - full disk (backup/check temp);
  - missing themis backend; recheck after install;
  - revoke a token mid-session; 401 and session invalidation.
- [ ] Backup/restore drill:
  - restore the latest backup into a fresh data dir;
  - compare counts, types, keys, sample entries, changelog tail;
  - start a second instance on another port and run a client flow.
- [ ] CLI conformance:
  - run the `.design/10-cli.md` checklist on every command and `kb-stats`;
  - terminal table/detail, pipe, EPIPE, malformed input, `--describe`,
    completion, exit codes.
- [ ] Admin UI review (the Glance look of ADR 0013, issue 11):
  - keyboard-only pass, dark/light toggle, responsive review page, CSP, XSS
    fixtures;
  - permission matrix for client/reviewer/admin;
  - force dialog wording and post-apply problems.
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
- [ ] Restore drill passes and is written up.
- [ ] `scripts/check.sh` and the container job are green on the tagged commit.
- [ ] A clean-host quick start works exactly as the README says.
- [ ] The repository contains no client data, secrets or real scans.
- [ ] `v0.1.0` archives, checksums and images exist; the tag's notes match.

## Notes

- This step is allowed to change code, tests, docs and the design. It is not
  a bug-fix-only step; if the design was wrong, fix the design and its ADR.
- Do not expand scope into the v1.1 roadmap. File those ideas and move on.
- The release notes must say that force can publish secrets and that checkers
  run with server privileges.

## References

- `.design/14-security.md`
- `.design/15-testing-and-release.md`
- `.design/13-operations.md`
- `.design/17-non-goals-and-roadmap.md`
