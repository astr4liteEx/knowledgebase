# 19 — Collaboration and assistance

Status: **GitHub accounts and live updates implemented (steps 15–16); later
additions planned**. This document captures the owner's request and the
design for implementation. GitHub accounts and live updates are implemented
under ADRs 0014 and 0015; ADRs 0017–0018 remain proposed. The API keeps the
`agent_assisted` review restriction for clients that declare agent help. The
build order and acceptance criteria are in [`.build/`](../.build/README.md).

## Direction and release boundary

- Working assumption: one team shares one knowledge base; per-tenant
  isolation is not in this plan. Confirm this before starting accounts.
- Sign in with GitHub; an admin must approve each new account before it can
  use the knowledge base. GitHub identity is not an admin grant.
- “Real time” means that a page reflects changes made elsewhere without a
  manual reload. It does **not** mean that the owner selected a new
  search-as-you-type interface. The existing entries search already updates
  as one types. Richer search is separate, later work.
- The repository is private and the first release may wait for some of this
  work. Build GitHub accounts and live updates before step 14's v0.1 release
  gate; the other additions follow. No release is implied by writing this
  plan.

For each feature, its build step updates the corresponding original design,
ADRs, API/CLI contracts, schemas, operator guides and tests before declaring
the implementation done. Nothing here permits a second SQLite writer,
direct entry mutations, skipped structural validation, unsafe renderers or
tokens in logs.

## GitHub accounts and access

See [ADR 0014](../docs/adr/0014-github-accounts.md) and
[step 15](../.build/15-github-accounts.md).

- Add GitHub.com OAuth App login using authorization code, a single-use
  session-bound `state`, and PKCE S256. GitHub OAuth is used to establish an
  identity; it is not described as OIDC. Request only the minimum identity
  access. Use the authenticated GitHub API response's stable numeric user ID,
  not email or login name, as the external identity key. Refresh the displayed
  login on subsequent sign-ins.
- A first verified sign-in creates or finds a **pending** account. A pending
  user sees only a pending/denied page and logout: not entries, the API,
  live streams or backup status. An admin approves an account and chooses
  its role;
  denial, disabling and role changes are auditable. Do not infer approval
  from a GitHub organisation, email, username or OAuth authorisation alone.
  Approval does not itself create a session for the applicant. If access
  changes between verified identity registration and session creation, that
  sign-in fails safely and the person must sign in again.
- Use a configured, exact callback URL built from `base_url`, not untrusted
  request or forwarded headers. Require HTTPS except for explicit loopback
  development. Validate callback state, issuer-specific endpoints, redirect,
  expiry and replay. A GitHub OAuth token is transient: use it to fetch the
  identity, then discard it; never store or log it, the code, verifier or
  state. Never put any credential in a URL except the OAuth protocol's
  short-lived callback parameters; do not log callback query strings.
  Configure proxy logs accordingly. Keep the existing strict CSP: GitHub is
  a login redirect and server-side identity call, not a source of remote
  scripts, fonts, styles or profile images.
- Suggested account roles: viewer (`read`), contributor (`read`, `propose`),
  reviewer (those plus `review`), and admin (those plus `admin`). `force` is
  a separate explicit grant, not implied for a new account. Extend the web
  permission matrix so viewers can read and contributors can submit changes;
  admin configuration and force remain restricted. An optional four-eyes
  setting blocks a principal from approving or forcing its own change,
  including through another personal token or apply-when-ready. The existing
  audited admin-import path is a separate exception under ADR 0003; the
  setting and import UI must not imply that imports received independent
  review. The setting defaults off to preserve existing deployments.
- Keep the existing high-entropy knowledgebase tokens and token login. Existing tokens
  remain independent service principals with their existing scopes and
  sessions; do not guess a human owner or rewrite historical authorship.
  Accounts may create personal tokens whose effective scopes are the
  intersection of their requested scopes and their current account grants.
  Downgrade or disable an account and its sessions, personal tokens and open
  streams must immediately stop exercising removed privileges. Admin-managed
  service tokens still support automation. Follow the existing one-time
  provisioning rules; never print credentials to logs or command output.
- A change and audit record identify the acting principal and, when a
  personal token is used, the credential identity without its secret.
  Preserve historical token IDs and author names; migrate additively. Define
  authorization of “own change” against the principal, so a person's personal
  tokens do not accidentally become different authors.
- Keep the bootstrap admin service token as an explicit recovery path when
  GitHub is down or an account is locked out. Disabling or deleting the last
  recovery admin must not strand the server. Existing token-based automation,
  exports and backup/restore must continue to work.

An account is not a password database; local passwords, automatic enrolment,
GitHub organisation membership mapping, email invites, generic OIDC and
Tailscale identity headers are out of scope. GitHub outage means new GitHub
logins fail safely; existing valid sessions follow their normal expiry and
revocation rules.

## Live updates

See [ADR 0015](../docs/adr/0015-live-invalidations.md) and
[step 16](../.build/16-live-updates.md).

The UI uses a same-origin Server-Sent Events (SSE) connection; CLI watchers
use an authenticated API stream. These streams carry **invalidations**, not
entry records, secrets, prompts, audit data or a second sync log. An event is
only a hint to refetch through an existing, authorised endpoint. Enqueue it
only after the corresponding transaction commits; a rollback emits nothing.
Backup or check progress that is not transactional must still be refetched
from its authoritative status endpoint.

Built as designed: `GET /admin/live` (session cookie) and `GET
/api/v1/live` (bearer token) send `ready`, `reset`, `sync`, `change`,
`backup` and `auth` events; the store reports a commit to the server only
after `COMMIT`; each stream coalesces and bounds its pending invalidations,
rechecks its credential before every delivery and every heartbeat, and
replays recent invalidations from `Last-Event-ID` or resets. The admin UI
refreshes a view only when it changed and nobody is using it, and
`knowledgebase sync --watch` syncs by its cursor on each invalidation and after every
reconnect. See [09 — API](09-api.md#live-updates).

- An open entries list, including its active query and filters, refreshes
  after a published entry changes elsewhere. Coalesce bursts, preserve query,
  pagination, focus and scroll where possible, and do not replace an
  in-progress edit. When safe refresh is not possible, show a clear
  “results changed; refresh” action. Do not claim an exact change count from
  coalesced hints.
- Refresh dashboard and review summaries, check and backup status, and entry
  detail as permissions allow. An editor is warned if its base revision moved;
  it keeps unsaved input and the existing stale-write check remains decisive.
- Each connection starts with an explicit refresh/invalidation after its
  subscription is registered, including on reconnect. No durable replay or
  exactly-once delivery is promised. A slow consumer, buffer overflow or
  server restart causes a reconnect/resync, not silent divergence. A bounded
  periodic fallback and a visible refresh action cover long outages; the UI
  still works without JavaScript and polling remains a fallback.
- Check authorization when connecting and throughout the connection, including
  on revocation and role changes. Limit concurrent connections, buffers,
  event rate and retries; send heartbeats and configure server/proxy timeouts
  for streams. Session cookies are used only on the UI path; API bearer
  credentials are headers, never query parameters.
- `knowledgebase sync --watch` performs a normal incremental sync at startup, on
  relevant invalidations and after every reconnect. Its stored sync cursor,
  not stream delivery, is the source of truth. It emits `kb-sync` JSON Lines
  when piped, supports `--quiet`, handles interruption and broken pipes, and
  refuses `--offline`. Keep retry, failure and compatibility behaviour
  explicit in help and tests; do not busy-loop on errors.

## Post-release additions

- **Review revisions and word-level diffs** (step 19): a reviewer may request
  changes, with a reason. Preserve old-client compatibility by recording a
  rejection with a distinct request-changes reason and audit event. The
  author can prefill a **new**, linked change from it; the old change, checks,
  author and decision are immutable. Revalidate base revisions, run fresh
  checks and require a new decision. No automatic prose merge. Highlight
  changed words within line diffs, with accessible text and unchanged API
  and terminal semantics where possible.
- **Search and UI** (step 20): explicit relevance/prefix search, safe
  snippets, type/tag filters and account-owned saved views. Preserve
  existing query behaviour for clients unless they opt into a new mode.
  Keep online and offline semantics tested, including the FTS5-unavailable
  fallback; do not promise identical ranking until it is implemented. A
  header suggestion dropdown is optional later polish, not the owner's
  selected meaning of real time. Add Auto/Dark/Light (respect existing saved
  dark/light choices), keyboard shortcuts and an accessible help view.
- **Wanted entries** (step 21): opt-in recording of unmatched key values
  from `knowledgebase match`, with a list ranked by explicitly reported occurrences.
  Transmit only an explicitly allowed key definition and normalized value,
  never raw input records or host/port context. Even key values can be
  sensitive: show what will be sent and require explicit consent. Dedupe
  retries; default matching and `--report-missing` stay local/read-only.
  A wanted entry can prefill a normal entry editor but cannot publish anything.
- **Notifications** (step 22): account-specific, in-app notices for review
  decisions and requested changes, stored durably and fetched with normal
  authorization. Live invalidations may prompt a refresh but are not the
  notification store. No email or webhooks by default.

## Shared verification

Every step adds unit, store, API and UI/CLI tests appropriate to the change,
including negative permission and CSRF cases. Use a fake GitHub provider and
documentation-only fixtures; CI needs no credentials, real scans or
third-party service. Run `scripts/check.sh` and applicable full and
slim container smoke tests. Step 14 additionally performs the end-to-end,
load, soak, security and restore drills on the combined pre-release design.

Review external documentation at implementation time:
[GitHub OAuth web flow](https://docs.github.com/en/apps/oauth-apps/building-oauth-apps/authorizing-oauth-apps),
and [GitHub PKCE](https://github.blog/changelog/2025-07-14-pkce-support-for-oauth-and-github-app-authentication/).
