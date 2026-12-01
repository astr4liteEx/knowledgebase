# 15 — GitHub accounts and access

Status: done
Depends on: 13
Owner: agent

## Goal

Let several people use one knowledge base through GitHub sign-in, with
explicit admin approval before a new account gains access. Keep existing
token-based deployments and automation working.

## Work

- [x] Resolve [ADR 0014](../docs/adr/0014-github-accounts.md) and implement
      [the planned identity design](../.design/19-collaboration-and-assistance.md#github-accounts-and-access):
      GitHub OAuth App authorization code, PKCE S256, single-use
      session-bound state, exact callback and stable GitHub user ID.
- [x] Add migrated account, identity, approval and session data. A new
      verified identity has a restricted pending session/page only; only an
      existing admin may approve it. Add deny, disable and role changes,
      audit events, bounds on pending accounts and a last-admin safeguard.
- [x] Implement viewer, contributor, reviewer and admin account roles, plus
      an explicit per-account force grant. Expand the UI and the shared
      service authorization matrix, not just navigation visibility.
- [x] Add account-bound personal tokens constrained by current account
      scopes. Preserve existing tokens as independent service principals and
      retain their old permissions, login and historical authorship. Record
      principal and credential identity without storing credential secrets.
- [x] Recheck account status and effective permissions for every request;
      account disable, role reduction and token revocation invalidate
      affected sessions/tokens. Make own-change checks principal-aware.
- [x] Add optional four-eyes enforcement, off by default, for approval, force and
      apply-when-ready, including multiple personal tokens of one account;
      document how service principals and the existing admin-import
      exception behave. Keep structural validation unconditional.
- [x] Add account, approval, personal-token and session pages, and preserve
      bootstrap token login as a recovery path. Document GitHub App
      registration, exact callback, HTTPS, secret configuration, provider
      outage, recovery, upgrades and backup/restore.
- [x] Update the glossary, baseline domain/auth/UI/API/operations/security
      design, schemas and API reference as contracts change. Credentials and
      OAuth codes must never appear in logs, diagnostics, fixtures or output.

## Acceptance

- [x] Fake GitHub tests cover state mismatch/replay, PKCE, callback abuse,
      expiry, provider errors, numeric-ID stability across login renames and
      denial. CI does not need GitHub credentials.
- [x] A pending or denied user cannot read entries, propose changes or
      access privileged pages/APIs. Admin approval grants only the selected
      role; role changes, disable and revoke take effect on the next request.
- [x] The complete permission matrix is tested for both account sessions and
      personal/service tokens. Four-eyes cannot be bypassed by changing a
      personal token, using apply-when-ready or forcing one's own change.
- [x] Existing databases and automation upgrade without inventing account
      ownership or altering historical authors. Pre-migration backup and a
      restore drill preserve accounts, role grants and service-token access.
- [x] Tests cover lost GitHub connectivity and a working bootstrap recovery
      login; no OAuth token, callback code or user content appears in logs.
- [x] `go test ./internal/store/... ./internal/server/... ./internal/cli/...`
      and `scripts/check.sh` pass; full and slim container CI are green.

## Notes

- The implementation covers GitHub sign-in, approval and roles, personal
  tokens, recovery-token safeguards and principal-aware four-eyes. Deferred
  approvals are cancelled if the review grant or policy no longer permits
  apply.
- Review closed a race between sign-in and an access change: any access
  update during a sign-in, including a disable followed by a re-enable,
  fails that sign-in. Review also added pagination for account,
  personal-token and session management, and attributed backup, export and
  import audit records to the personal token used.
- Local verification has included the full check script, both container smoke
  flows, migration and restore tests, and account/token permission tests.
  The check script was run in an isolated copy to preserve the existing
  `dist/` artifacts.
- CI run 46633243212 on `a476d6b` passed the check, full container and slim
  container jobs.

## References

- `.design/09-api.md`, `.design/12-admin-ui.md`, `.design/14-security.md`
- `.design/19-collaboration-and-assistance.md`
- `docs/adr/0014-github-accounts.md`
