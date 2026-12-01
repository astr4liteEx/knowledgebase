# 0014 — GitHub identities with admin-approved accounts

Status: accepted; implementation in progress.

## Context

The current server authenticates named tokens, not people. The owner wants
several people to use the web UI, to sign in with GitHub, and to have an
admin approve new users. Existing clients and deployments depend on tokens.

## Decision

Use the GitHub.com OAuth App authorization-code flow with PKCE S256 and
session-bound, single-use state. Resolve the verified GitHub user to its
stable numeric ID; create a pending account on first sign-in and give it no
knowledge-base access until an admin approves it. Do not equate OAuth
authorisation, an email address or organisation membership with approval.
Expand the UI and service permission matrix to viewer, contributor, reviewer
and admin accounts, with `force` as a separate explicit account grant.

Keep existing tokens, scopes and sessions working. Existing tokens remain
independent service principals; do not assign them to people or rewrite old
history. Add personal tokens bounded by their owner's current grants and
store sufficient principal/credential identity for audit without secrets.
Keep the bootstrap admin token login as a recovery path. Provide an optional
four-eyes policy for review and force. Details and tests are in
[design 19](../../.design/19-collaboration-and-assistance.md) and
[step 15](../../.build/15-github-accounts.md).

## Alternatives and consequences

- Local passwords require a separate credential, reset and MFA system. The
  owner prefers GitHub, so they are not the first implementation.
- Generic OIDC or trusted reverse-proxy headers add deployment and trust
  configuration not needed for the chosen provider. GitHub OAuth is not OIDC.
- GitHub must be reachable for a new GitHub login. Existing sessions and the
  independent bootstrap token provide limited recovery. A compromised GitHub
  account can act with the corresponding kb account's grants until disabled;
  role changes and revocation must take effect on sessions, tokens and streams.
- This changes the original token-only identity decision and web permission
  matrix. Migrations, backup/restore, the threat model, operator docs and
  historical authorship all need explicit tests before step 15 is complete.
