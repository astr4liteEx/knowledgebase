# API

`knowledgebase-server` exposes a JSON API for `knowledgebase` and other clients. The admin UI uses
the same service layer internally, not HTTP calls to this API. The full
machine-readable description is in
[`docs/api/openapi.yaml`](api/openapi.yaml); this page is the map and the
conventions.

## Ground rules

- Base path `/api/v1`; JSON only; UTF-8.
- Authenticate with `Authorization: Bearer kb_<prefix>_<secret>`.
- Timestamps are UTC RFC 3339 with `Z`.
- IDs and revisions are opaque; compare them, do not parse them.
- Every response carries `X-Request-ID`; errors repeat it.
- The path versions the API. A breaking change needs `/api/v2`.
- Record kinds and their `schema_version` are separate from the API version.

## Authentication and scopes

A token is `kb_<8 characters>_<secret>`. The server stores only its SHA-256
hash and the public prefix. Tokens carry scopes:

| Scope | Grants |
| --- | --- |
| `read` | Entries, types, keys, tags, sync, changelog, lookup and lifecycle records |
| `propose` | Create, withdraw and read own changes |
| `review` | List every change; approve, reject and recheck |
| `admin` | Types, keys, checks, settings, tokens, audit, backups, export and import |
| `force` | Force a change with a reason |

The built-in **service-token** roles are bundles: `admin` has every scope;
`client` has `read` and `propose`. A custom token can name a subset, for
example `review` only. Existing service tokens remain independent principals.
Personal tokens belong to accounts and have only the scopes both requested on
the token and currently granted to the account. Account roles are viewer
(`read`), contributor (also `propose`), reviewer (also `review`) and admin
(also `admin`); `force` is a separate account grant.

The UI supports token login and optional GitHub OAuth App sign-in. New GitHub
accounts have no access until an admin approves a role; approval requires a
fresh sign-in. Both login methods create a random `HttpOnly`, `SameSite=Lax`
session cookie, `Secure` when `base_url` is HTTPS. Unsafe UI requests need
`X-CSRF-Token` or a `_csrf` form field. The JSON API uses bearer tokens, not
the UI cookie. See [deployment](deployment.md#github-sign-in-and-account-approval).

The first admin token comes from `knowledgebase-server init` or `KNOWLEDGEBASE_ADMIN_TOKEN` on a
fresh database. `serve` refuses to start without an admin token.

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

`problems` is present when the failure is about content. The CLI maps the
status and code to a `problem` and an exit code.

| HTTP | Code examples | Meaning |
| --- | --- | --- |
| 400 | `input` | Malformed request or value |
| 401 | `auth` | Missing or bad token |
| 403 | `permission`, `force` | Scope or force reason missing; an assisted change decided or forced outside an approved reviewer's account session |
| 404 | `exists` | Unknown entry, type, key or backup |
| 409 | `rev`, `slug`, `exists`, `busy` | Stale revision, taken slug, duplicate ID, backup already running |
| 413 | `limit` | Request body too large |
| 422 | `schema`, `link`, `key` | Content failed structural validation |
| 429 | `rate` | Retry after the `Retry-After` hint |
| 500 | `server` | Internal failure; quote the request ID |
| 503 | `unavailable` | Not ready or shutting down |

An unreachable server is not an HTTP error; the CLI reports it as exit 3.

## Endpoints

### Public and session

| Method | Path | Scope | Purpose |
| --- | --- | --- | --- |
| GET | `/healthz` | none | Liveness; no database access |
| GET | `/readyz` | none | Readiness: database ping and current migrations |
| GET | `/api/v1/info` | none | Name, version, API/schema versions, cursor, capabilities |
| GET | `/api/v1/me` | any token | Token name, role and effective scopes; personal tokens also report `account_id` and `account_name` |
| POST | `/admin/login` | none | Form login; sets the session cookie |
| GET | `/admin/auth/github/start`, `/admin/auth/github/callback` | none | GitHub sign-in when configured |
| GET | `/admin/account/pending` | pending session | Approval or denial status |
| POST | `/admin/logout` | session | Clears the session |
| GET | `/admin/live` | session | Live invalidations for the admin UI; 401 rather than a redirect without a session |

`/api/v1/info` is public and does not include database size, review counts or
backup details, even when called with a token. Backup state is available to
admins from `/api/v1/backups`; see [ADR 0019](adr/0019-public-info-and-monitoring.md).

`/api/v1/info` capabilities include `agent-assistance-v1`, `live`, `lookup`, `sync`,
`sync-definition-tombstones`, `fts5` or
`search-like`, `checks-disabled` when the deployment has policy checks
off, and `lifecycle` when lifecycle lookups are on. Example:

```json
{"kind":"kb-server-info","schema_version":1,"name":"knowledgebase","version":"0.1.0","api":1,"cursor":42,"capabilities":["agent-assistance-v1","live","lookup","sync","fts5"]}
```

### Reads

| Method | Path | Scope | Purpose |
| --- | --- | --- | --- |
| GET | `/api/v1/entries` | read | List and filter published entries |
| GET | `/api/v1/entries/{idOrSlug}` | read | One entry; `?incoming=1` adds referrers |
| GET | `/api/v1/entries/{idOrSlug}/history` | read | Revisions, newest first |
| GET | `/api/v1/entries/{idOrSlug}/history/{rev}` | read | One revision's entry snapshot |
| GET | `/api/v1/types` | read | All types |
| GET | `/api/v1/types/{name}` | read | One type |
| GET | `/api/v1/types/{name}/schema` | read | Generated JSON Schema for its content |
| GET | `/api/v1/keys` | read | Key definitions |
| GET | `/api/v1/keys/{name}` | read | One key |
| GET | `/api/v1/tags` | read | Tag counts |
| GET | `/api/v1/log` | read | Changelog |
| GET | `/api/v1/sync` | read | Delta or full snapshot |
| POST | `/api/v1/lookup` | read | Batch key lookup |
| GET | `/api/v1/lifecycle` | read | A hardware product's end of sale and support |

`GET /entries` takes `type`, repeatable `tag` (OR), repeatable `all_tags`
(AND), `key` + `value`, `q` (FTS), `sort` (`type`, `title`, `updated`) and
`limit` (default 100, maximum 1,000). The response is:

```json
{"entries": [<kb-entry>...], "next": "opaque-or-null", "total": 1234}
```

Only published entries are returned. Pending proposals live in the client's
overlay, not in the store.

`GET /log` takes `since` (sequence or RFC 3339 time), `until`, `entry`, `type`
and `limit`, and answers `{"entries": [<kb-log>...]}` newest first.

### Lookup

```http
POST /api/v1/lookup
Content-Type: application/json

{"key":"nessus.plugin_id","type":"report-finding","values":["11219","57608"]}
```

```json
{"matches":[
  {"value":"11219","entries":[<kb-entry>]},
  {"value":"57608","entries":[<kb-entry>]}
]}
```

`values` is required, 1–10,000, normalised server-side. An unknown value has
an empty list, not an error. `type` is optional; the CLI always sends it.
Only published entries are returned; the client merges its pending overlay.

### Lifecycle

```http
GET /api/v1/lifecycle?q=WS-C2960X-48FPD-L&vendor=cisco
```

```json
{"records": [<kb-lifecycle>], "total": 1, "fetched_at": "2026-12-08T21:19:40Z"}
```

The server answers from its cache, or asks eol.network when it has no answer
or one more than seven days old. The operator turns this on; otherwise the
endpoint is 404.

`q` is a product ID or model of at most 100 characters; `vendor` is optional.
The product named comes back alone with `match` `exact`. Otherwise up to 50
products come back with `match` `similar`, which can have other dates, and
`total` says how many there are. Empty `records` means eol.network has no
record, not that the product is supported. An address, a host name or an
unknown vendor is 400 `input`.

`stale: true` marks an older answer, given because eol.network could not be
asked. With nothing cached, the answer is 429 `rate` when the request limit is
reached and 503 `unavailable` when eol.network fails, with `Retry-After`. See
[the guide](lifecycle.md).

### Sync

```http
GET /api/v1/sync?since=0&limit=2000
```

```json
{
  "cursor": 4812,
  "more": false,
  "types": [<kb-type>],
  "keys": [<kb-key>],
  "entries": [<kb-entry>],
  "deleted": [{"id":"kb_...","seq":4810}],
  "deleted_types": [{"name":"retired-type","seq":4811}],
  "deleted_keys": [{"name":"retired.key","seq":4812}]
}
```

`since=0` or absent is a full snapshot. Every applied change allocates a
sequence; rows carry their sequence as a sync-only member, so the client can
merge read-through data. Deleted entries arrive as tombstones; deleted type
and key names arrive in optional `deleted_types` and `deleted_keys` arrays,
each with its sequence. Definition tombstones are included in full sync too
and removed when a name is recreated. `/info` advertises
`sync-definition-tombstones`; older clients ignore these members and must be
upgraded and full-synced. The server caps a batch and sets `more` when another
call is needed with the returned `cursor`. A sequence's rows are never split
across batches. Each batch is a consistent read, but a paged full sync is not
one point-in-time snapshot: the first batch omits entry tombstones and later
delta batches can include them, including deletions made between pages.
Check configuration, audit, tokens and pending changes are not synced.

### Live updates

```http
GET /api/v1/live
Accept: text/event-stream
Last-Event-ID: 6f1c2a9b3d40-4812
```

A Server-Sent Events stream of invalidation hints for a token with `read`,
`propose`, `review` or `admin`; the admin UI uses the same format at
`/admin/live` with its session cookie. An event says what to read again; it
never carries a record, and the sync cursor stays the source of truth.

```text
retry: 3000

event: ready
id: 6f1c2a9b3d40-4812
data: {}

event: sync
id: 6f1c2a9b3d40-4813
data: {"cursor":4813}

event: change
id: 6f1c2a9b3d40-4814
data: {"id":"chg_01m8..."}
```

| Event | Data | Sent to |
| --- | --- | --- |
| `ready` | `{}` | everyone; the stream is open |
| `reset` | `{}` | everyone; read every view again |
| `sync` | `{"cursor":n}` | tokens that may read |
| `change` | `{"id":"chg_..."}` or `{}` for every change | reviewers and admins, or the change's author |
| `backup` | `{}` | admins |
| `auth` | `{}` | a stream whose credential lost access; it then ends |

Invalidations are sent only after their write commits and are coalesced per
stream (one `sync` with the highest cursor, at most 64 change IDs before one
`change` `{}`, at most one write every 250 ms). Comment lines are heartbeats
every 20 seconds. The `id` is an opaque position: a reconnect sends it as
`Last-Event-ID` (or `?since=` on the first request) and first receives what
it missed that it may see, or a `reset` when that is unknown. There is no
durable replay. A token's scopes are rechecked before every delivery; losing
them gives a `reset`, losing access `auth` and the end of the stream. Limits:
256 streams, 16 per principal (429 with `Retry-After`); a reader that does not
take a write within 10 seconds is dropped. See
[design 09](../.design/09-api.md#live-updates) and
[ADR 0015](adr/0015-live-invalidations.md).

### Changes

| Method | Path | Scope | Purpose |
| --- | --- | --- | --- |
| POST | `/api/v1/changes` | propose | Submit a change |
| GET | `/api/v1/changes` | propose/review | Own changes, or all with `all=1`; `status` filters |
| GET | `/api/v1/changes/{id}` | author/review | Change, diff, text diff and checks |
| POST | `/api/v1/changes/{id}/withdraw` | propose | Withdraw before a decision |
| POST | `/api/v1/changes/{id}/recheck` | review | Re-run checks |
| POST | `/api/v1/changes/{id}/approve` | review | Approve and apply |
| POST | `/api/v1/changes/{id}/reject` | review | Reject with a reason |
| POST | `/api/v1/changes/{id}/force` | force | Apply without policy gates |

Submission:

```json
{
  "id": "chg_01j...",
  "message": "Fix remediation wording",
  "ops": [
    {"op":"set","entry_id":"kb_...","base_rev":"sha256:...","entry":{<kb-entry>}}
  ]
}
```

`id` is client-generated and makes retries idempotent. `set` and `remove`
need `base_rev`; `add` carries a complete entry with a client ID. The response
is the `kb-change` record with status `pending`.

Set optional `agent_assisted: true` to declare agent assistance. The server
records the declaration and requires an explicit account-session review:
approving, rejecting or forcing the change with a bearer token answers 403
`permission`, and apply-when-ready is unavailable.
Omitting the declaration on a retry does not clear a recorded mark; an
unmarked change cannot be marked retroactively with the same ID. Clients that
depend on this restriction must first verify the `agent-assistance-v1`
capability. See [drafting setup and privacy](deployment.md#optional-ai-assisted-drafting).

Approval body: `{"note":"..."}`. Rejection and force need
`{"reason":"..."}`. Force still runs structural validation; policy checks run
after apply and attach their problems.

When `review.four_eyes` is enabled, a principal cannot approve or force its
own change. Different personal tokens of the same account are the same
principal; service tokens are independent principals. A personal token's
`credential_id` is recorded alongside the account author or reviewer in
change and audit records. Admin imports are a separate audited exception.

### Admin configuration

These require `admin` unless noted.

| Method | Path | Purpose |
| --- | --- | --- |
| POST, PUT | `/api/v1/types`, `/api/v1/types/{name}` | Create or replace a type |
| DELETE | `/api/v1/types/{name}` | Delete an unused type |
| POST, PUT | `/api/v1/keys`, `/api/v1/keys/{name}` | Create or replace a key |
| DELETE | `/api/v1/keys/{name}` | Delete an unused key |
| GET, POST | `/api/v1/checks`, `/api/v1/check-sets` | List or create checks and sets |
| PUT, DELETE | `/api/v1/checks/{name}`, `/api/v1/check-sets/{name}` | Edit or delete |
| POST | `/api/v1/checks/{name}/test` | Test against a staged entry |
| GET, PUT | `/api/v1/settings` | Read or update application settings |
| GET, POST | `/api/v1/tokens` | List or create tokens; creation shows the token once |
| DELETE | `/api/v1/tokens/{id}` | Revoke |
| GET | `/api/v1/audit` | Audit log |
| GET, POST | `/api/v1/backups` | List or start a backup |
| GET | `/api/v1/backups/{name}` | Download a backup |
| GET | `/api/v1/export` | JSON Lines export |
| POST | `/api/v1/import` | Import an export; `?dry_run=1` reports only |

Type and key payloads carry `base_rev` for optimistic concurrency; a mismatch
is 409. Configuration writes are audited and return the new record.

Settings:

- `GET /api/v1/settings` answers `{"settings": {key: value}, "items": [...]}`.
  Each item has `key`, `value`, `default`, `source` (`default`, `file`, `env`,
  `flag`, `database`, `fixed`), `scope` (`application` or `process`), `kind`,
  `group`, `title`, `editable` and `restart`.
- `PUT` takes `{"settings": {key: value-or-null}}`, writes every key in one
  transaction, and treats `null` as deleting the database value. A process
  setting, unknown key or bad value refuses the whole request with 400 and a
  problem per key.

Backups:

- `GET /api/v1/backups` returns the schedule, the backup in progress, the last
  attempt and success, the next run, the files and warnings.
- `POST /api/v1/backups` starts a backup and answers 202; `?wait=1` answers
  201 with the run, or 500 when it failed. A second backup is 409 `busy`.
- `GET /api/v1/backups/{name}` is the file as `application/vnd.sqlite3` with
  `Content-Disposition` and `X-KNOWLEDGEBASE-SHA256`; downloads are audited.

Export and import:

- `GET /api/v1/export` is JSON Lines, an attachment named
  `kb-export-<time>.jsonl`, audited.
- `POST /api/v1/import` takes the export body, capped by
  `limits.request_body`. `?dry_run=1` returns the report without writing.
  Otherwise the import applies all or nothing; conflicts are 409
  `exists`/`slug`, bad records 422 `schema`.

## Records

The API returns the same shapes as the JSON Lines records:

- `kb-entry`, `kb-type`, `kb-key`, `kb-change`, `kb-log`, `kb-problem`,
  `kb-server-info`, `kb-sync`, `kb-lifecycle` and the rest are in [`schema/`](../schema/).
- Unknown members are preserved.
- A `problem` is report's kind, with `command` naming `knowledgebase`, a `rule`, a `level`,
  and optional `path`, `line`, `column` and `x-kb-*` members.

## Caching and transport

- `ETag`/`If-None-Match` are not used; sync is the cache protocol.
- Responses are `application/json` except the export, backup download, the
  admin UI and the two live streams (`text/event-stream`).
- The request body limit is 32 MiB by default and is checked before decoding.
- Request logs include method, route pattern, status, duration, request ID and
  actor, never path parameters, query strings, tokens or bodies.

## Versioning

`/api/v1` is stable for v0.1. `/api/v1/info` reports the API version and the
record schema versions. A client refuses an unknown major API version and
warns on unknown record kinds. Breaking API changes move to `/api/v2`;
additive endpoints and members stay in v1.
