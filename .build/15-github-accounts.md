# 15 — GitHub accounts and access

Status: in-progress
Depends on: 13
Owner: agent

## Goal

Let several people use one knowledge base through GitHub sign-in, with
explicit admin approval before a new account gains access. Keep existing
token-based deployments and automation working.

## Work

- [ ] Resolve [ADR 0014](../docs/adr/0014-github-accounts.md) and implement
      [the planned identity design](../.design/19-collaboration-and-assistance.md#github-accounts-and-access):
      GitHub OAuth App authorization code, PKCE S256, single-use
      session-bound state, exact callback and stable GitHub user ID.
- [ ] Add migrated account, identity, approval and session data. A new
      verified identity has a restricted pending session/page only; only an
      existing admin may approve it. Add deny, disable and role changes,
      audit events, bounds on pending accounts and a last-admin safeguard.
- [ ] Implement viewer, contributor, reviewer and admin account roles, plus
      an explicit per-account force grant. Expand the UI and the shared
      service authorization matrix, not just navigation visibility.
- [ ] Add account-bound personal tokens constrained by current account
      scopes. Preserve existing tokens as independent service principals and
      retain their old permissions, login and historical authorship. Record
      principal and credential identity without storing credential secrets.
- [ ] Recheck account status and effective permissions for every request;
      account disable, role reduction and token revocation invalidate
      affected sessions/tokens. Make own-change checks principal-aware.
- [ ] Add optional four-eyes enforcement, off by default, for approval, force and
      apply-when-ready, including multiple personal tokens of one account;
      document how service principals and the existing admin-import
      exception behave. Keep structural validation unconditional.
- [ ] Add account, approval, personal-token and session pages, and preserve
      bootstrap token login as a recovery path. Document GitHub App
      registration, exact callback, HTTPS, secret configuration, provider
      outage, recovery, upgrades and backup/restore.
- [ ] Update the glossary, baseline domain/auth/UI/API/operations/security
      design, schemas and API reference as contracts change. Credentials and
      OAuth codes must never appear in logs, diagnostics, fixtures or output.

## Acceptance

- [ ] Fake GitHub tests cover state mismatch/replay, PKCE, callback abuse,
      expiry, provider errors, numeric-ID stability across login renames and
      denial. CI does not need GitHub credentials.
- [ ] A pending or denied user cannot read entries, propose changes or
      access privileged pages/APIs. Admin approval grants only the selected
      role; role changes, disable and revoke take effect on the next request.
- [ ] The complete permission matrix is tested for both account sessions and
      personal/service tokens. Four-eyes cannot be bypassed by changing a
      personal token, using apply-when-ready or forcing one's own change.
- [ ] Existing databases and automation upgrade without inventing account
      ownership or altering historical authors. Pre-migration backup and a
      restore drill preserve accounts, role grants and service-token access.
- [ ] Tests cover lost GitHub connectivity and a working bootstrap recovery
      login; no OAuth token, callback code or user content appears in logs.
- [ ] `go test ./internal/store/... ./internal/server/... ./internal/cli/...`
      and `scripts/check.sh` pass; full and slim container CI are green.

## References

- `.design/09-api.md`, `.design/12-admin-ui.md`, `.design/14-security.md`
- `.design/19-collaboration-and-assistance.md`
- `docs/adr/0014-github-accounts.md`
