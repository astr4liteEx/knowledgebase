# 09 — API

The server exposes a JSON API for the CLI and, in future, other clients. The
admin UI uses the same service layer internally, not the public API.

## Ground rules

- Base path `/api/v1`; JSON only; UTF-8.
- Bearer token in `Authorization: Bearer <token>`; UI session cookies are
  used on `/admin`, not as bearer credentials for the JSON API.
- Request and response bodies are JSON objects unless stated.
- Timestamps are UTC RFC 3339 with `Z`.
- IDs and revisions are opaque strings; compare, do not parse.
- Every response has `X-Request-ID`; errors include it.
- The API is versioned by the path. A breaking change needs `/api/v2`.
- Record kinds and `schema_version` are separate from the API version.

## Authentication

### Tokens

A token looks like `kb_<prefix>_<secret>`; only a SHA-256 hash and the prefix
are stored. Tokens carry:

| Scope | Allows |
| --- | --- |
| `read` | Read entries, types, keys, tags, changelog, sync, lookup and lifecycle records. |
| `propose` | Create, withdraw and read own changes. |
| `review` | List all changes and approve/reject them. |
| `admin` | Types, keys, checks, settings, tokens, audit, backups, export/import. |
| `force` | Force a change, with a reason. |

Service-token roles are bundles: admin = all scopes; client = `read`,
`propose`. Custom service tokens can carry selected scopes. Existing tokens
remain independent service principals. A personal token belongs to an account
and exercises only the intersection of its requested scopes and that
account's current grants. Downgrading or disabling the account takes effect
on the next request; disabling revokes its personal tokens.

Account roles are viewer (`read`), contributor (`read`, `propose`), reviewer
(also `review`) and admin (also `admin`). The `force` grant is separate.
Actions by a personal token record its account as principal and its token ID
as `credential_id`. Existing service-token author IDs are preserved.

### Sessions

The UI supports token login and GitHub OAuth App sign-in with PKCE. A verified
GitHub identity initially gets a restricted pending session; only an admin
can approve it, and the applicant must sign in again afterwards. Account
sessions and token sessions use random `HttpOnly`, `SameSite=Lax` cookies,
`Secure` when the base URL is HTTPS. Revocation, account status and role
changes are checked on each request. Unsafe cookie-authenticated requests
require a CSRF token in `X-CSRF-Token` or a `_csrf` form field. Bearer
requests do not need CSRF.

### Bootstrap

`knowledgebase-server init` (or `KNOWLEDGEBASE_ADMIN_TOKEN` on a fresh database) creates the first
admin token. `serve` refuses to start without an admin token. Tokens are
shown once; the server stores a hash. The UI and `/api/v1/tokens` manage the
rest while the server runs. `knowledgebase-server token create|revoke` are offline
writers and refuse beside the server; `knowledgebase-server token list` is read-only.

## Errors

Non-2xx responses use:

```json
{
  "error": {
    "code": "rev",
    "message": "the entry changed since it was read",
    "request_id": "req_...",
    "problems": [<problem records>]
  }
}
```

`problems` is present when the failure is about content, with report's `problem`
schema. The CLI maps the HTTP status and code to its own `problem` output and
exit code:

| HTTP | Code examples | CLI |
| --- | --- | --- |
| 400 | `input`, `usage` | problem, exit 1 or 2 if the request itself was malformed |
| 401 | `auth` | problem, exit 1 |
| 403 | `permission`, `force` | problem, exit 1 |
| 404 | `exists` | problem, exit 1 |
| 409 | `rev`, `slug`, `id` | problem, exit 1; the client syncs and can retry |
| 413 | `limit` | problem, exit 1 |
| 422 | `schema`, `link`, `key` | problem, exit 1 |
| 409 | `busy` | problem, exit 1; another backup is running, try later |
| 429 | `rate` | stderr line, exit 3, retry after the `Retry-After` hint |
| 500 | `server` | stderr line, exit 3 |
| 503 | `unavailable` | stderr line, exit 3 |

An unreachable server is exit 3, not a problem record (there is no response to
record).

knowledgebase-server sends every API error with the envelope above. A redirect (code
`redirect`), or a 401, 403 or 407 (`auth`, `permission`) without the envelope,
came from something in front of the server, such as an authenticating proxy
whose session cookie is missing or expired. The CLI never follows the
redirect. It reports a problem with exit 1, naming only the redirect's host,
and points at the proxy cookie ([proxy cookies](../docs/proxy-cookies.md)),
not at the token.

## Endpoints

### Public / session

| Method | Path | Scope | Purpose |
| --- | --- | --- | --- |
| GET | `/api/v1/info` | none | Name, version, API/schema versions, cursor, capabilities. |
| GET | `/api/v1/me` | any token | Token name, role, effective scopes; personal tokens also include `account_id` and `account_name`. |
| GET | `/healthz` | none | Liveness; no database access. |
| GET | `/readyz` | none | Readiness: DB ping, migrations current. |
| POST | `/admin/login` | none | Form login; sets the session cookie. |
| GET | `/admin/auth/github/start`, `/admin/auth/github/callback` | none | Start and complete GitHub sign-in when configured. |
| GET | `/admin/account/pending` | pending session | Approval or denial status. |
| POST | `/admin/logout` | session | Clears the session. |
| GET | `/admin/live` | session | The admin UI's live stream; 401 rather than a redirect without a session. |

### Read

| Method | Path | Scope | Purpose |
| --- | --- | --- | --- |
| GET | `/api/v1/entries` | read | List/filter entries. |
| GET | `/api/v1/entries/{idOrSlug}` | read | One entry; `?incoming=1` adds referrers for cleanup. |
| GET | `/api/v1/entries/{idOrSlug}/history` | read | Revisions, newest first; `limit` 50 by default, at most 500. |
| GET | `/api/v1/entries/{idOrSlug}/history/{rev}` | read | One revision's entry snapshot, which a revert restores. |
| GET | `/api/v1/types` | read | All types. |
| GET | `/api/v1/types/{name}` | read | One type. |
| GET | `/api/v1/types/{name}/schema` | read | Generated JSON Schema. |
| GET | `/api/v1/keys` | read | Key definitions. |
| GET | `/api/v1/keys/{name}` | read | One key. |
| GET | `/api/v1/tags` | read | Tag counts. |
| GET | `/api/v1/log` | read | Changelog. |
| GET | `/api/v1/sync` | read | Delta or full snapshot. |
| GET | `/api/v1/live` | read, propose, review or admin | Live invalidations as Server-Sent Events; see [Live updates](#live-updates). |
| POST | `/api/v1/lookup` | read | Batch key lookup for `knowledgebase match`. |
| GET | `/api/v1/lifecycle` | read | One hardware product's lifecycle records; see [Lifecycle](#lifecycle). |
| GET | `/api/v1/lifecycle/software` | read | One software identifier and version, without a local correlation ID. |

`GET /entries` query parameters: `type`, `tag` (repeatable; OR), `all_tags`
(repeatable; AND), `key` + `value`, `q` (FTS), `sort` (`type`, `title`,
`updated`, default `type`), `limit` (default 100, max 1,000), `cursor`
(opaque). Only published entries are returned; the CLI's `--status pending`
is a filter over its local overlay. The response:

```json
{"entries": [<kb-entry>...], "next": "opaque-or-null", "total": 1234}
```

`GET /log` query parameters, each narrowing the rows: `since` (a sequence
number, rows at or after it, or an RFC 3339 time), `until` (an RFC 3339
time), `entry` (an entry ID or slug), `type`, and `limit` (default 100, max
1,000). Times are compared in UTC and both bounds are inclusive. Rows come
newest first: `{"entries": [<kb-log>...]}`.

With `incoming=1`, an entry response also carries:

```json
{"incoming": [
  {"from": "kb_...", "from_rev": "sha256:...", "relation": "related", "target": "kb_..."}
]}
```

That is enough for the client to build the link-removal ops for `entry remove
--cleanup`.

### Lookup

```json
POST /api/v1/lookup
{"key": "nessus.plugin_id", "type": "report-finding", "values": ["12345", "67890"]}
```

```json
{"matches": [
  {"value": "12345", "entries": [<kb-entry>]},
  {"value": "67890", "entries": []}
]}
```

- `values` is required, 1–10,000, normalised server-side.
- Unknown values return an empty list; they are not an error.
- `type` is optional; the CLI always sends it.
- Only published entries are returned. The client merges its own pending
  overlay locally; pending changes are not applied to the store.

### Lifecycle

`GET /api/v1/lifecycle?q=WS-C2960X-48FPD-L&vendor=cisco`:

```json
{"records": [<kb-lifecycle>...], "total": 1, "fetched_at": "2026-12-08T21:19:40Z"}
```

- Off unless the operator enables it: then `/info` lists the `lifecycle`
  capability, and without it the endpoint is 404 `exists`.
- `q` is a product ID or model, at most 100 characters. Text holding an IP or
  MAC address, a URL, an email address or a host name is 400 `input` and is
  not sent on. `vendor` is optional, by name or short name; one eol.network
  does not know is 400 `input`.
- The product named comes back alone with `match` `exact`. Without one, up to
  50 products the search found come back with `match` `similar`, and `total`
  is how many there are. There is no second page.
- An empty `records` means eol.network has no record, not that the product is
  supported.
- An answer is served from the server's cache for seven days. `stale` marks an
  older one, given because eol.network could not be asked.
- With nothing cached, a reached request limit is 429 `rate` and a failing
  source 503 `unavailable`, both with `Retry-After`.
- The status is worked out from the dates at each read. See
  [ADR 0023](../docs/adr/0023-lifecycle-lookups-through-the-server.md) and
  [the guide](../docs/lifecycle.md).

`GET /api/v1/lifecycle/software?product=tomcat&version=8.5.62` accepts
exactly one `product` or `cpe`, plus `version`; `product` may be a canonical
endoflife.date ID or a local alias knowledgebase knows. Extra or repeated parameters are
refused. It returns the ID-free lookup fields of a
`kb-lifecycle-answer`. This endpoint is independently enabled and advertises
`lifecycle-software-v1`; disabled is 404, unavailable with no dataset is 503.
The provider sees only the complete dataset request. See ADR 0024, ADR 0027
and the guide for CPE/version matching, alias resolution, evidence and
stale-cache semantics.

### Sync

`GET /api/v1/sync?since=<seq>&limit=2000`:

```json
{
  "cursor": 4812,
  "more": false,
  "types": [<kb-type>],
  "keys": [<kb-key>],
  "entries": [<kb-entry>],
  "deleted": [{"id": "kb_...", "seq": 4810}],
  "deleted_types": [{"name": "retired-type", "seq": 4811}],
  "deleted_keys": [{"name": "retired.key", "seq": 4812}]
}
```

- `since=0` (or absent) is a full snapshot.
- Every applied change allocates one sequence; the store records it on the
  touched types/keys/entries. The sync response carries `updated_seq` on each
  object as a sync-only member (not part of the stored record), so the client
  can merge read-through data. The server returns rows with
  `updated_seq > since`, in sequence order, batched.
- Deleted entries appear as tombstones with at least their ID and sequence.
  Deleted types and key definitions appear in optional `deleted_types` and
  `deleted_keys` arrays with their names and sequences. Their latest
  tombstones are retained while the name is deleted, included in full and
  incremental syncs, and removed when the definition is recreated. Each
  deletion advances the cursor and emits a live sync invalidation. The
  `sync-definition-tombstones` capability advertises this contract; older
  clients ignore the arrays and need upgrading and a full sync.
- The server caps the batch; `more` says to call again with the returned
  cursor. A sequence's rows are never split across batches.
- Each batch is read in one transaction, so a change committing meanwhile is
  wholly in it or wholly after its cursor. A full sync is not one snapshot
  across all requests: its first `since=0` batch omits entry tombstones, but
  continuation batches are ordinary deltas and may include them, including
  deletions committed between pages. The last batch (`more` false) ends at
  the store cursor, so a no-change delta does not send them again (ADR 0008).
- Check configuration, audit records, tokens and pending changes are not
  synced. A client's own pending changes are already local.
- A client whose cursor is older than the retained history (not currently
  pruned) is told to full-sync.

### Live updates

`GET /api/v1/live` streams live invalidations as Server-Sent Events
(`text/event-stream`) for a bearer token with `read`, `propose`, `review`
or `admin`; the admin UI uses the same format at `GET /admin/live` with its
session cookie (ADR 0015). An invalidation says what to read again through
the endpoints above; it never carries a record, and the sync cursor stays
the source of truth.

| Event | Data | Sent to | Meaning |
| --- | --- | --- | --- |
| `ready` | `{}` | everyone | The stream is open and caught up. |
| `reset` | `{}` | everyone | What changed since the stream's position is unknown: read everything again. |
| `sync` | `{"cursor":n}` | `read` | Published entries, types or keys changed up to cursor `n`. |
| `change` | `{"id":"chg_..."}` or `{}` | `review`/`admin`, or the change's author | That change, or with `{}` every change, changed. |
| `backup` | `{}` | `admin` | A backup started or finished. |
| `auth` | `{}` | the stream's owner | Its credential lost access; the stream ends. |

- Invalidations are published only after the write's transaction commits;
  a write that rolls back sends nothing. Each stream's pending
  invalidations are coalesced: one `sync` with the highest cursor, change
  IDs up to 64 (then one `change` `{}`), and a stream writes at most every
  250 ms.
- Every event carries an `id`, an opaque position. A reconnect sends the
  last one as `Last-Event-ID` (or `?since=` when a client cannot set it)
  and first receives what it missed that it may see, or a `reset` when the
  position belongs to another server process or is older than the last
  1,024 invalidations. A connection without a position starts with a
  `reset`. There is no durable replay and no exactly-once delivery.
- The stream rechecks its credential before every delivery and with a
  heartbeat comment every 20 seconds, and at once after a revocation,
  logout or account change: lost access ends it with `auth`; narrowed
  scopes give a `reset` and filter what follows.
- Limits are read-only defaults in v1: 256 open streams and 16 per
  principal (429 `rate` with `Retry-After`). A reader that does not take a
  write within 10 seconds is dropped. The stream asks clients to reconnect
  after 3 seconds; `knowledgebase sync --watch` backs off up to a minute. A server
  shutting down ends its streams first and refuses new ones (503).
- `/api/v1/info` lists the `live` capability.

### Changes

| Method | Path | Scope | Purpose |
| --- | --- | --- | --- |
| POST | `/api/v1/changes` | propose | Submit a change. |
| GET | `/api/v1/changes/{id}` | author/review | Change, ops, diff, checks. |
| GET | `/api/v1/changes` | propose/review | Own changes, or every author's with `all=1`; `status` filters. |
| POST | `/api/v1/changes/{id}/withdraw` | author | Withdraw before decision. |
| POST | `/api/v1/changes/{id}/recheck` | author/review | Re-run checks. |
| POST | `/api/v1/changes/{id}/approve` | review | Approve and apply. |
| POST | `/api/v1/changes/{id}/reject` | review | Reject with a reason. |
| POST | `/api/v1/changes/{id}/force` | force | Apply without policy gates. |

Submission body:

```json
{
  "id": "chg_01j...",
  "message": "Fix remediation wording",
  "agent_assisted": true,
  "ops": [
    {"op": "set", "entry_id": "kb_...", "base_rev": "sha256:...", "entry": {<kb-entry>}}
  ]
}
```

`id` is generated by the client and makes retries idempotent. `base_rev` is
required for `set`/`remove`. Add ops carry a complete entry with a client ID;
the server refuses an entry whose status is `pending` (that is the client's
overlay mark, never a submitted state). The response is the `kb-change`
record with status `pending`.

`agent_assisted: true` is optional and only adds restrictions: the stored
change has `assistance.source: "agent"` and its principal. Omission on an
idempotent retry never removes the mark. An existing unmarked change cannot
be retroactively marked by retrying its ID; submit a new change instead.
Marked changes require approval or rejection through an approved reviewer
account's web session, not the bearer-token API, which answers a decision or
force with 403 `permission`; apply-when-ready is unavailable.
`/api/v1/info` advertises `agent-assistance-v1` when this contract is
supported, even when the optional model provider is disabled; `knowledgebase mcp`
offers proposals only to a server that advertises it (see
[10 — CLI](10-cli.md#kb-mcp)). Receipt-bound web drafts additionally record
provider, model and generation time; neither prompts nor responses are
included in provenance.

`GET /changes` returns the caller's own changes by default; `all=1` returns
every author's when the token has `review` or `admin`, and `status` narrows to
a comma-separated list. The CLI's `--review` is `all=1` with the queue's
statuses, and `--all` is `all=1` with no status filter; both need the scope.

`GET /changes/{id}` answers `{"change": <kb-change>, "diff": [...],
"text_diff": "..."}`. The diff is deterministic and built from the
before/after snapshots; `text_diff` is the unified view a terminal prints.

Approval body: `{"note": "..."}`. Rejection: `{"reason": "..."}` (required).
Force: `{"reason": "..."}` (required) plus the same structural checks.
When `review.four_eyes` is enabled, a principal cannot approve or force its
own change, including through another personal token. Service tokens are
independent principals. Apply-when-ready is unavailable under this setting;
an earlier deferred decision is cancelled if the setting or review access
changes before apply. Admin imports are a separate audited exception.

### Admin configuration

All require `admin` scope (except approval, which needs `review`).

| Method | Path | Purpose |
| --- | --- | --- |
| POST/PUT | `/api/v1/types` and `/api/v1/types/{name}` | Create or replace a type. |
| DELETE | `/api/v1/types/{name}` | Delete an unused type. |
| POST/PUT | `/api/v1/keys` and `/api/v1/keys/{name}` | Create or replace a key. |
| DELETE | `/api/v1/keys/{name}` | Delete an unused key. |
| GET/POST | `/api/v1/checks`, `/api/v1/check-sets` | List/create checks and sets. |
| PUT/DELETE | `/api/v1/checks/{name}`, `/api/v1/check-sets/{name}` | Edit/delete. |
| POST | `/api/v1/checks/{name}/test` | Run a check against a staged entry. |
| GET/PUT | `/api/v1/settings` | Read/update application settings. |
| GET/POST | `/api/v1/tokens` | List/create tokens (creation shows the token once). |
| DELETE | `/api/v1/tokens/{id}` | Revoke. |
| GET | `/api/v1/audit` | Audit log (paginated, filterable). |
| GET/POST | `/api/v1/backups` | List/create backups. |
| GET | `/api/v1/backups/{name}` | Download a backup (admin, `Content-Disposition`). |
| GET | `/api/v1/export` | JSONL export. |
| POST | `/api/v1/import` | Import JSONL (admin, dry-run option). |

Type and key payloads carry a `base_rev` for optimistic concurrency. A
mismatch returns 409. Configuration writes are audited and return the new
record.

Settings, backups, export and import:

- `GET /api/v1/settings` answers `{"settings": {key: value}, "items": [...]}`.
  Each item has its `key`, `value`, `default`, `source` (`default`, `file`,
  `env`, `flag`, `database`, `fixed`), `scope` (`application` or `process`),
  `kind`, `group`, `title`, `editable` and `restart`.
  `PUT /api/v1/settings` takes `{"settings": {key: value-or-null}}` and writes
  every key in one transaction; `null` deletes the database value. A process
  setting, an unknown key or a bad value refuses the whole request with 400
  `input` and a problem per key.
- `GET /api/v1/backups` answers the schedule, the backup in progress, the
  last attempt and the last success, the next scheduled time, the backup files
  (name, kind, time, bytes, sha256) and warnings. `POST /api/v1/backups`
  starts a backup and answers 202; with `?wait=1` it answers 201 with the run,
  or 500 when the backup failed. A backup already running is 409 `busy`.
  `GET /api/v1/backups/{name}` is the file as `application/vnd.sqlite3` with
  `Content-Disposition` and `X-KNOWLEDGEBASE-SHA256`; downloads are audited.
- `GET /api/v1/export` is the JSONL export as `application/x-ndjson`, an
  attachment named `kb-export-<time>.jsonl`; exports are audited.
- `POST /api/v1/import` takes the JSONL export as its body (at most the
  request body limit). `?dry_run=1` answers 200 with the report: what would be
  created or left unchanged, the change count and every problem, with `ok`
  saying whether the import would apply. Without it the import applies all or
  nothing: 200 with the report, or the error envelope with every problem —
  409 `exists`/`slug` for a conflict, 413 `limit`, 422 `schema` for invalid
  records.

## Records over the API

The API returns the same shapes as the records, so the CLI can translate
directly:

- `kb-entry` (schema_version 1)
- `kb-type` (1)
- `kb-key` (1)
- `kb-change` (1)
- `kb-revision` (1)
- `kb-log` (1)
- `kb-server-info` (1)
- `kb-lifecycle` (1)
- `kb-lifecycle-query` and `kb-lifecycle-answer` (1) are CLI records; the
  software API returns the ID-free answer fields.
- `kb-sync` is a CLI record; the API response is `{cursor,more,types,keys,entries,deleted}`.

See `schema/` (build step 02) for the JSON Schemas. Unknown members are
preserved in records; the API ignores unknown request members except where a
problem requires it.

## Caching and transport

- Authenticated API responses: `Cache-Control: no-store`.
- `/info` and health: short cache only in development; no CDN assumptions.
- No CORS by default; the admin UI is same-origin. A future external UI needs
  an explicit allow-list.
- Request body cap 32 MiB; response entries are paginated.
- Keep-alive and HTTP/1.1; the server sets sensible read/write/idle timeouts.
  A live stream lifts the read and write timeouts for itself and bounds
  each write instead; proxies must not buffer it (see
  [13 — Operations](13-operations.md)).

## Examples

Submit a proposal:

```sh
curl -fsS -H "Authorization: Bearer $KNOWLEDGEBASE_TOKEN" -H 'Content-Type: application/json' \
  -d @change.json "$KNOWLEDGEBASE_URL/api/v1/changes"
```

Approve:

```sh
curl -fsS -X POST -H "Authorization: Bearer $KNOWLEDGEBASE_TOKEN" -H 'Content-Type: application/json' \
  -d '{"note":"looks good"}' "$KNOWLEDGEBASE_URL/api/v1/changes/chg_.../approve"
```

Lookup:

```sh
curl -fsS -H "Authorization: Bearer $KNOWLEDGEBASE_TOKEN" -H 'Content-Type: application/json' \
  -d '{"key":"nessus.plugin_id","type":"report-finding","values":["12345"]}' \
  "$KNOWLEDGEBASE_URL/api/v1/lookup"
```

## Compatibility

- Additive fields are allowed; clients keep unknown members.
- A removed or changed member needs a new API version.
- The client checks `/info`'s `api` and record `schema_version` on login/sync;
  it refuses a major it does not know rather than guessing.
- Golden API tests pin the JSON shape; a change to a pinned shape updates the
  goldens and the docs together.
