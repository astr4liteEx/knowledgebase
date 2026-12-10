# 19 — Collaboration and assistance

Status: **GitHub accounts, live updates, AI drafting and local MCP
implemented (steps 15–18); later additions planned**. This document captures
the owner's request and the design for implementation. GitHub accounts and
live updates are implemented under ADRs 0014 and 0015, and AI drafting and
local MCP under ADR 0016; hosted MCP (step 24) and ADRs 0017–0018 remain
proposed. The build order and acceptance criteria are in
[`.build/`](../.build/README.md).

## Direction and release boundary

- Working assumption: one team shares one knowledge base; per-tenant
  isolation is not in this plan. Confirm this before starting accounts.
- Sign in with GitHub; an admin must approve each new account before it can
  use the knowledge base. GitHub identity is not an admin grant.
- “Real time” means that a page reflects changes made elsewhere without a
  manual reload. It does **not** mean that the owner selected a new
  search-as-you-type interface. The existing entries search already updates
  as one types. Richer search is separate, later work.
- Cloud generation is permitted for pre-review assistance. An optional,
  best-effort local secrets pass is useful, but is not required to generate.
- The repository is private and the first release may wait for some of this
  work. Build GitHub accounts, live updates, AI drafting and local MCP before
  step 14's v0.1 release gate; the other additions follow. No release is
  implied by writing this plan.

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

## AI-assisted entry drafting

See [ADR 0016](../docs/adr/0016-ai-assistance-and-mcp.md) and
[step 17](../.build/17-ai-entry-drafting.md).

An authenticated contributor selects a type and describes a reusable issue.
The server asks an explicitly configured provider to suggest fields, tags and
links. The result fills an editable form, not the entry store. The person
reviews the result and explicitly submits a normal change; structural
validation, the deployment's policy checks and human review still apply.
Show the actual checks-disabled state in slim deployments; do not imply that
prosecheck ran when it did not.

Built as designed with one provider: OpenAI Chat Completions at a fixed
endpoint, off until an operator sets `ai.enabled`, `ai.model` and the
environment-only `KNOWLEDGEBASE_AI_OPENAI_API_KEY`; no local-model adapter yet. The
new-entry editor of an approved account session discloses the provider and
model and needs consent per request, offers an optional local pattern scan,
and fills only empty fields. A 30-minute receipt, stored hashed and bound to
the session, reserves the new entry's ID, so the change it submits carries
immutable `assistance` provenance. `agent_assisted: true` on the API adds
the same mark. Token decisions and force on a marked change answer 403
`permission`; an approved reviewer's account session decides it. See
[09 — API](09-api.md#changes) and
[deployment](../docs/deployment.md#optional-ai-assisted-drafting).

- Disabled until an admin configures a provider and explicitly enables it.
  Support one cloud provider and an optional locally hosted model endpoint
  behind narrow adapters, with fake providers for tests; the operator
  chooses the provider and model. Provider URLs are operator-configured,
  never taken from a prompt or untrusted request. No model name, credential
  or network call is assumed available by default.
- Before generation, show which provider/model receives what: the user's
  prompt, the selected type's schema, and only any existing entry excerpts
  the person deliberately selected. Do not automatically send full entries,
  scan records, hosts, tokens, environment variables or other files. Explain
  that sending a prompt is an external disclosure **before** review, even if
  the draft is discarded.
- An optional local preflight secrets scan can warn before the request; it
  must say whether it ran and that it is not a guarantee. The owner permits
  initial generation without it, so an unavailable or disabled scanner does
  not silently block generation. Never log prompts, generated content,
  provider credentials or unredacted provider error bodies.
- Bound request size, response size, elapsed time, concurrency and per-account
  use. Do not claim a hard monetary budget unless the implementation can
  reliably enforce one. Provider errors or invalid output leave the user's
  form intact and never publish anything.
- Treat retrieved content and model output as untrusted data, not instructions.
  Validate generated field names and types locally, escape output, and check
  all constraints again on submission. A valid schema is not evidence of
  factual accuracy; reviewers verify claims and references.
- Record minimal provenance (provider, model, generation time and principal,
  not prompt/response) when knowledgebase's generation is used. A server-issued,
  short-lived receipt binds provenance to the session and submission without
  treating generated content as approved; authors can edit it. An expired
  receipt or failed submission must not discard that work. The API can also
  accept a client declaration of agent assistance that only *adds*
  restrictions; it must never accept a declaration that clears a recorded
  receipt or relaxes them. AI-assisted changes need an explicit review
  decision by an approved reviewer through an account web session; no
  service-token approval, apply-when-ready or force for those changes in the
  initial design. An external assistant or manually pasted text cannot be
  reliably detected, so this is provenance for kb-assisted or declared work,
  not a guarantee about all content or proof that a reviewer is human.
  Existing privileged import remains a separate audited exception, not an
  AI-review guarantee.

## Local and hosted MCP

[Step 18](../.build/18-local-mcp.md) adds `knowledgebase mcp` over standard input/output,
using the existing configured server and token. It is read-only by default:
search/read published entries, types and key definitions, lookup, and render.
It may locally prepare a draft without mutation. A deliberate
`--enable-proposals` enables submitting add/set/remove changes and reading
their status; these proposals declare agent assistance and get the review
restrictions above. If the server cannot accept that declaration and enforce
the restrictions, proposal mode refuses to run. MCP never exposes review,
force, account management, checks configuration, arbitrary shell or direct
store writes. The server still enforces the token's scopes. Recommend a
separate least-privilege personal token: limiting MCP tools does not make an
overprivileged credential safe if another process can access it. Generated
or model-supplied input is untrusted; descriptions, result limits and
revision conflicts are explicit.

Use the official MCP Go SDK at a pinned, supported version chosen and
audited at implementation time. MCP's protocol uses stdio, so it is an
explicit exception to ordinary JSON Lines on stdout while serving; help and
`--describe` remain side-effect free, and diagnostics go to stderr without
credentials or content. An MCP client can use its own model; this does not
require the web server to configure one.

Built as designed with the official Go SDK, pinned at v1.9.0 (licence in
[dependencies](../docs/dependencies.md)). `knowledgebase mcp` builds its API client from
the ordinary settings and never touches the cache, so every call is checked
by the server and `--offline` is refused. The read tools are
`search_entries`, `get_entries`, `list_types`, `get_type`, `get_keys`,
`lookup_key` and `render_entries`; `--enable-proposals` adds
`propose_new_entry`, `propose_entry_update`, `propose_entry_removal` and
`get_change`. Proposals are single changes with `agent_assisted: true`;
updates and removals carry the `base_rev` the client read, and a mismatch
submits nothing. Proposal mode needs `agent-assistance-v1` in `/info` and the
`propose` scope to start, checks the capability before each submission, and
withdraws a change returned without the mark. Every input schema is bounded:
4 MiB a message, 256 KiB a result, four calls at once and two minutes a
call. See [10 — CLI](10-cli.md#kb-mcp) and the [MCP guide](../docs/mcp.md).

[Step 24](../.build/24-hosted-mcp.md) considers an opt-in hosted endpoint
after accounts, the local server and release. Use the same restricted tool
surface and underlying service authorization. A GitHub OAuth token is not a
knowledgebase API credential and GitHub sign-in alone is not an MCP authorization
server. Start with explicitly configured knowledgebase bearer credentials on a trusted
network; if interoperable delegated OAuth is wanted, design its authorization
server, resource/audience binding, metadata, PKCE and revocation separately
before advertising it. Never promise anonymous access or put credentials in
URLs. MCP protocol and SDK capabilities must be verified when implemented,
not assumed from a particular draft or deprecation.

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
  A wanted entry can start the AI drafting form but cannot publish anything.
- **Notifications** (step 22): account-specific, in-app notices for review
  decisions and requested changes, stored durably and fetched with normal
  authorization. Live invalidations may prompt a refresh but are not the
  notification store. No email or webhooks by default.
- **Advisory AI review check** (step 23): an opt-in, explicitly configured
  check suggests possible factual, clarity or remediation problems. It is
  advisory, not an authority on truth; its outputs are untrusted and it must
  not block approval by default. An operator may configure an existing
  external-check mechanism only after its outbound data and failure semantics
  are documented. Do not assume the current command-check protocol already
  supplies every needed integration.
- **Hosted MCP** follows in step 24.

## Shared verification

Every step adds unit, store, API and UI/CLI tests appropriate to the change,
including negative permission and CSRF cases. Use fake GitHub and model
providers and documentation-only fixtures; CI needs no credentials, real
scans or third-party service. Run `scripts/check.sh` and applicable full and
slim container smoke tests. Step 14 additionally performs the end-to-end,
load, soak, security and restore drills on the combined pre-release design.

Review external documentation at implementation time:
[GitHub OAuth web flow](https://docs.github.com/en/apps/oauth-apps/building-oauth-apps/authorizing-oauth-apps),
[GitHub PKCE](https://github.blog/changelog/2025-07-14-pkce-support-for-oauth-and-github-app-authentication/),
and the [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk).
