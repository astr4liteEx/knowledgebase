# 14 — Security

The KNOWLEDGEBASE stores reusable report content and correlations, not engagement data.
A leak still matters: wording can reveal a client, and a forced change can
publish a secret. This document states the threat model and the controls.

## Assets

- Entries, types, keys, links and history.
- Tokens and sessions.
- Audit and changelog records.
- Backups and exports.
- The checker executables and their backends.
- The server host and data volume.

## Trust boundaries

| Boundary | Trust |
| --- | --- |
| Admin | Fully trusted to configure types, keys, checks, tokens and force. Actions are audited. |
| Client token | Trusted to read and propose; not to configure or approve. |
| GitHub account | No access until approved. Its current role and explicit force grant bound its sessions and personal tokens. |
| GitHub OAuth app | Used only to establish GitHub identity. OAuth authorization does not approve a knowledgebase account. |
| Content from clients | Untrusted until reviewed; always validated, escaped and checked. |
| Model provider and generated content | Outbound disclosure is explicit; model output is untrusted and does not publish. |
| Lifecycle source | Off by default. Receives the models people ask for; its answers are untrusted data and a reference, not an authority. |
| Custom checkers | Admin-configured code running as the server user. Trusted by configuration, contained by the runner. |
| Server host | Trusted. |
| Tailnet / proxy | Trusted for transport when TLS/WireGuard is used; not for identity beyond the token. |
| Browser | Untrusted input echo; all output escaped, CSP enforced. |

## Authentication

- Tokens are 256-bit random values formatted `kb_<prefix>_<secret>`. Only a
  SHA-256 hash and the 8-character prefix are stored.
- Tokens are shown once at creation. There is no recovery; rotate.
- Scopes: `read`, `propose`, `review`, `admin`, `force`. Service-token roles
  bundle them: client = read + propose; admin = all. Account roles are viewer,
  contributor, reviewer and admin; `force` is a separate account grant.
- GitHub OAuth App sign-in uses authorization code, PKCE S256 and
  single-use session-bound state. The callback is constructed from the
  configured `base_url`, not request headers. HTTPS is required except on
  loopback. The GitHub numeric ID is the stable identity; the returned
  transient access token is discarded. Only unscoped identity access is
  accepted. A pending or denied account has no knowledge-base scopes.
- Personal-token scopes are intersected with the owner's current grants on
  every request. Disable revokes personal tokens and account sessions;
  previously existing service tokens remain independent principals.
- Tokens can be disabled/revoked; sessions bound to a revoked token are
  invalid on their next request.
- `last_used_at` is updated at most once a minute to avoid write amplification.
- Login attempts (UI and API 401s) are rate-limited per IP/token prefix and
  audited without revealing whether a token exists.
- The first admin token comes from `knowledgebase-server init` or `KNOWLEDGEBASE_ADMIN_TOKEN`;
  `serve` refuses to run with no recovery admin. The last independent admin
  service token cannot be revoked.
- A proxy cookie is a separate optional client credential for a gate such as
  Pangolin, not knowledgebase authentication. Login checks it alongside the bearer token
  before saving a file path and server URL binding. The cookie file is
  `0600`, its value never enters settings, argv, logs or the cache, and
  redirects are not followed. Explicit cookie file or environment overrides
  intentionally apply to the requested URL. See ADR 0022.

## Sessions and CSRF

- UI token login and verified GitHub login create random 256-bit sessions,
  stored hashed with an expiry (12h idle, 7d absolute).
- Cookie: `HttpOnly`, `SameSite=Lax`, `Secure` when `base_url` is HTTPS,
  `Path=/admin`.
- Unsafe requests with cookie auth require a per-session CSRF token in
  `X-CSRF-Token` or `_csrf`; missing/invalid is 403. Bearer requests are not
  CSRF-vulnerable and are exempt.
- Logout deletes the session. Revoking a token deletes its sessions.
- Account approval requires a new sign-in. No "remember me" or local password
  reset. A verified GitHub identity can request access but cannot approve
  itself merely by signing in.

### Live streams

- A live stream (ADR 0015) carries invalidations, never records, prompts,
  audit data or credentials: a sync cursor, which `/api/v1/info` already
  shows, and change IDs. A change ID goes only to principals who may read
  that change: reviewers, admins and its author. Another person's
  unpublished proposal is not even named to a viewer or contributor.
- The UI stream takes only the session cookie on its same-origin `/admin`
  path and answers 401 without one; the API stream takes only a bearer
  token in its header, never in a query. Both are GETs that change nothing,
  so CSRF does not apply.
- Access is checked again before every delivery, with every heartbeat, and
  at once after a revocation, logout or account change in this process. A
  revoked token, an ended session or a disabled account ends the stream; a
  narrowed role restricts it and resets the client, which reads again with
  its new permissions. Offline token writes refuse while the server holds
  the data directory lock, so they cannot bypass these invalidations.
- An invalidation is published only after its transaction commits, so a
  rolled-back write cannot announce state that never existed.

## Transport

- The server serves plain HTTP on loopback by default. Deploy on a tailnet or
  behind a TLS proxy; `base_url` is HTTPS then.
- HSTS is set by the proxy when HTTPS; the server sets security headers that
  do not depend on scheme.
- No mixed content: the admin UI loads no external assets.

## Input and output

- Request bodies capped at 32 MiB; record lines at 16 MiB; fields, types and
  check outputs have their own caps (see the domain and checks documents).
- JSON is parsed strictly; unknown request members are ignored only where the
  API says so.
- All HTML output is escaped by `html/template`.
- Markdown is rendered with raw HTML disabled and link schemes restricted to
  `http`, `https`, `mailto` and relative links. Images from data URLs are
  allowed only in the admin preview, with CSP.
- CSP: `default-src 'self'; img-src 'self' data:; style-src 'self'; script-src
  'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'`.
- No reflected request data in error pages beyond an escaped message.
- `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`,
  `X-Frame-Options: DENY`.

## Templates

Renderers and emits are Go `text/template` with a fixed function set. There
are no environment, file, network, process or reflection functions. Output is
capped and timed. A type change is validated against existing entries; a
template cannot be used to read the client's token or files.

## Checks

- Admin-configured only. A client cannot add, edit, disable or choose a
  check.
- Direct `exec` with an argument list, no shell; `Dir` is a per-run temp
  directory; `HOME`/`TMPDIR` are inside it.
- Environment allow-list; no `KNOWLEDGEBASE_*` tokens or database paths. `env_from` names
  variables the admin deliberately passes from the server environment.
- Timeout, process-group kill, stdout/stderr caps, problem cap.
- The checker runs as the server user; this is containment, not a sandbox
  against malicious admins. Document that check configuration is equivalent
  to running code on the host.
- The prosecheck image bundles a pinned prosecheck and verifies its release sha256;
  the backend versions are pinned by prosecheck itself.

## Force and secrets

Force requires the `force` scope and a reason. It never bypasses structural
validation. Policy checks, including secrets, still run after apply and their
problems attach to the change. A forced change can publish a secret; the UI
shows a red warning, the known problems and the reason, and the audit log
records it. This is a deliberate risk accepted by the owner (ADR 0007).

Mitigations:

- The secrets check runs on every change of every type by default (global
  `baseline` set).
- Problems from a forced change appear on the dashboard until acknowledged by
  a revert or a fix.
- Token scopes keep `force` off client tokens.
- The audit log is append-only.

## Secrets in logs and output

- Tokens, session IDs and CSRF tokens are never logged or printed. Errors show
  at most a prefix and length.
- Request bodies are not logged.
- Request logs use the route pattern, not path parameters or queries.
  Configure proxies to omit the OAuth callback query too: it contains a
  short-lived code and state.
- With four-eyes enabled, a principal cannot approve or force its own change.
  Personal tokens share their account's principal. Service tokens remain
  independent: their custodians and admins who can create credentials or
  change settings are trusted, and can undermine the policy. Imports are a
  separate audited exception.
- Check problems may include masked previews from prosecheck; custom checkers are
  responsible for not printing secrets, and their logs are admin-only.
- SQLite files, backups and exports are not encrypted; protect the volume and
  copy off-host with encryption if the medium is untrusted.
- Optional AI drafting does not log prompts, completions, provider credentials
  or unredacted provider errors. The generation audit contains minimal
  provenance. Submitted change content remains in the change, as usual.
- Draft receipts are session-bound, short-lived and stored hashed. A
  server-side binding prevents omission of the receipt from clearing
  provenance for the same new-entry ID. Provider output is escaped and
  checked as untrusted data. Assisted changes require explicit account-session
  decisions and cannot be forced or applied when ready. Manual paste and
  outside assistance cannot be reliably detected.
- `knowledgebase mcp` gives the SDK no logger. Its own stderr lines name the server and
  the token's name and scopes, never the token, a tool's arguments or
  results; its tool errors carry the server's error envelope, which never
  holds the request.

- Lifecycle queries are not logged, by the request log or on a failure. The
  query and its answer are kept in the database, and so in backups. The
  optional eol.network key is read from the environment, sent only to
  eol.network, and never in settings, logs or errors.

## Denial of service

- Body, line, field, type, change, check-output, render-output and sync-batch
  caps.
- Per-token request rate limit (default 120/min) and login rate limit.
- Check timeouts and a per-change budget; the worker pool is bounded.
- FTS queries are bounded; no unbounded `LIKE` over huge bodies in the API.
- Pagination everywhere; no endpoint returns an unbounded table.
- SQLite busy timeout and a single writer prevent write storms; the server
  sheds load with 503 when the DB is unavailable.
- Live streams are bounded: 256 open, 16 per principal, each with a
  bounded, coalesced queue (change IDs collapse past 64), at most one write
  every 250 ms and a 10-second write deadline that drops a reader that
  stopped reading. Opening an API stream counts against the token's
  request rate limit; a stream ends when the server shuts down.
- `knowledgebase mcp` bounds a client message to 4 MiB, a tool result to 256 KiB, its
  calls to four at once and two minutes each, and the entries, values and
  linked reads one call may ask for; its requests count against the token's
  rate limit like any other client's.

- Lifecycle lookups send one request at a time, stay under the source's
  limit, and pause after a failure, so many queries cost a failing source one
  request. A query, an answer (16 MiB), its records (50) and the cache (5,000
  answers) are bounded. A client can spend the shared request limit; cached
  answers are still served.

## Supply chain

- Go dependencies are few and pinned; `go.sum` committed; `govulncheck` in
  `scripts/check.sh`. `docs/dependencies.md` lists every module linked into
  the binaries with its licence, and `scripts/check.sh` fails when it
  differs from what is linked. The MCP Go SDK, the largest, is linked into
  `knowledgebase` only.
- prosecheck and its backends are pinned by version and sha256 in `versions`; the
  image build verifies them.
- htmx is vendored with its version and licence; no CDN.
- Release archives carry `SHA256SUMS`; container images are tagged by version
  and digest.
- CI runs formatting, vet, staticcheck, race tests, vulnerability checks and
  the container smoke test.

## Privacy and content

- The repository never contains real scans, reports, captures or client
  quotes. Fixtures use `192.0.2.0/24`, `198.51.100.0/24`, `2001:db8::/32` and
  `example.test`.
- Entries are assumed shareable within the team; the KNOWLEDGEBASE is not a secret store.
  Do not put credentials, private keys or client data in it.
- The client cache and backups inherit the host's protection; document the
  risk and the `0600` mode.

## Incident response

1. Revoke the affected token(s); sessions die with them.
2. Rotate the admin token and any `env_from` secrets.
3. Inspect the audit log for actions by the token and the changelog for
   entries it touched.
4. If a secret was published, revert the change, rotate the secret and treat
   the exposure as real; a revert does not un-leak it.
5. Restore from a known-good backup if content integrity is in doubt.
6. Record the incident, the restore point and the rotations in the audit log.

## Threat table

| Threat | Control |
| --- | --- |
| Stolen client token | Read/propose only; no review/force; revoke and audit. |
| Stolen admin token | Full control; rotate, inspect audit, restore if needed. |
| Malicious proposal | Structural validation, review, checks, escaped rendering. |
| XSS in entry Markdown | Raw HTML off, scheme filtering, CSP, escaping. |
| Template data exfiltration | No env/file/network functions; client templates only see passed data. |
| Malicious checker | Admin-only configuration; temp dir/env scrub/timeout; host trust documented. |
| Secret in content | Secrets check, force warning, audit; no hard block by owner's choice. |
| Brute-force login | Rate limit, high-entropy tokens, audit. |
| CSRF | SameSite, CSRF token on unsafe session requests. |
| Path traversal in import | No filesystem paths from content; import is a validated record stream. |
| Backup theft | Volume/file permissions, off-host encryption via hook. |
| DB corruption | Integrity checks, pre-migration backup, restore drill. |
| Dependency compromise | Pins, checksums, govulncheck, vendored JS, minimal deps. |
| Sensitive input sent to a model provider | Drafting off by default; provider and model disclosed and consent required per request; only the prompt, type schema and author-entered excerpts sent; optional local scan; disclosure audited before each call. |
| Instructions or markup in model output | Output parsed strictly against the type, escaped, only filling empty editable fields; nothing publishes without structural validation, policy checks and an account-session review. |
| Stripping AI provenance | Assistance is immutable; a session-bound draft receipt reserves the entry ID, so an API or edited form cannot submit it unmarked; token decisions, force and apply-when-ready refused. Manual paste cannot be detected. |
| Provider credential leak | Environment only; never in YAML, settings, logs, errors or audit; redirects refused. |
| Instructions in entries read through MCP | Read-only by default; results are structured data, and the server's instructions tell the client's model to treat them as information; no tool approves, forces, administers or executes; proposals need an account-session review. |
| Overprivileged token given to `knowledgebase mcp` | Tools use only read and propose; a token with review, force or admin is warned about at start; the guide recommends a dedicated read (and propose) token, whose authority outside MCP is unchanged. |
| MCP proposal decided without a person | Proposal mode needs `agent-assistance-v1` and `propose` to start, rechecks the capability per submission, and withdraws an unmarked change; token decisions, force and apply-when-ready are refused for marked changes. |
| Stale or revoked access through `knowledgebase mcp` | No cache: each call is an API request the server authorizes; updates and removals carry the revision the client read. |
| Client data sent to the lifecycle source | Off by default; only the query, the vendor and an operator-chosen User-Agent are sent; addresses, URLs and host names are refused, and `knowledgebase` refuses JSON records. Serial numbers and bare machine names cannot be recognised; the guide says so. |
| Structured lifecycle queries | Only allowlisted identifiers reach knowledgebase-server; correlation IDs remain in knowledgebase. Software fetches the whole endoflife.date dataset, never individual inventory queries. Both sources are independently off by default. |
| Wrong or hostile lifecycle data | Read into typed, bounded, printable members; dates parsed; redirects refused; similar products marked; the status follows the dates; each record links to its source. |
| Knowledge-base content sent to the MCP client's model | Documented in the MCP guide; the operator chooses the client; results are bounded; read-only mode cannot write. |
