# 02 — Architecture

## Components

```text
                  tailnet / TLS
 clients ───────────────────────────────┐
   knowledgebase CLI                               │
   scripts                              ▼
                              ┌────────────────────┐
                              │     knowledgebase-server      │
                              │                    │
                              │  HTTP API  /api/v1 │
                              │  Admin UI  /admin  │
                              │  Auth + sessions   │
                              │  Change service    │
                              │  Check worker      │
                              │  Backup scheduler  │
                              └─────────┬──────────┘
                                        │
                              ┌─────────▼──────────┐
                              │  SQLite (WAL)      │
                              │  entries, types,   │
                              │  changes, history, │
                              │  checks, audit     │
                              └────────────────────┘
                                        │
                              ┌─────────▼──────────┐
                              │ external checkers  │
                              │ prosecheck, commands,  │
                              │ HTTP endpoints     │
                              └────────────────────┘
```

### `knowledgebase` (client)

A single static Go binary. It has:

- a command table (help, `--describe`, completion and dispatch from one
  source);
- an API client with token auth and timeouts;
- a local SQLite cache and pending overlay;
- domain validation, renderers and emits shared with the server;
- a JSON Lines reader/writer, report `problem` output, terminal tables and
  extension dispatch.

It never opens the server's database and never reads another tool's files
except through that tool's records.

### `knowledgebase-server` (server)

A single static Go binary serving:

- the `/api/v1` JSON API for clients;
- the `/admin` server-rendered UI;
- authentication (bearer tokens and UI sessions);
- the change service (validation, diffing, approval, application, audit);
- the check worker (staged external programs, builtin checks, timeouts);
- the backup scheduler and export/import;
- optional lifecycle lookups, cached from eol.network for hardware and from
  endoflife.date for software (ADRs 0023–0024);
- embedded migrations and static assets.

It is a single process and a single writer. SQLite WAL allows concurrent
readers while one writer commits.

### The solo core (in progress)

The approved solo-first product is one `knowledgebase` binary over one local
SQLite database at `data.dir/knowledgebase.sqlite`, configured by the local
settings file and flags, with one writer. The CLI takes the data-directory
lock for every write; the server holds the same lock while it serves, so the
two never write together. The CLI now authors types, keys, extras and emits
(ADR 0028). The client/server components and flows below remain the
transitional implementation until the server, auth, admin UI and cache are
removed; the local shape is the destination, not a second mode.

### External checkers

Any executable that follows the check protocol in
[08 — Checks](08-checks.md). The default image includes a pinned `prosecheck`
and its backends. Checks are configured by an admin; a change's author cannot
choose or alter them.

## Boundaries

| Boundary | Contract |
| --- | --- |
| Client ↔ server | HTTPS JSON over `/api/v1`; bearer tokens and optional proxy cookies; no other access to the database. |
| Admin ↔ server | HTML over `/admin`; session cookie and CSRF token; same service layer as the API. |
| Server ↔ checker | A staged temporary directory and argv; report `problem` records on stdout; exit codes 0/1/3. |
| Server ↔ lifecycle source | Off unless enabled. HTTPS GETs to eol.network carrying a product ID or model; bounded, rate-limited and cached; its answers are untrusted data. |
| Server ↔ software lifecycle source | Independently off by default. Bounded HTTPS GET of the complete endoflife.date dataset; no inventory query or correlation ID goes to the source. |
| Server ↔ SQLite | One writer; embedded migrations; no second process. `serve` holds the data directory lock; offline writers (`init`, `seed`, `restore`, `import`, `token create` and `token revoke`) take it and refuse beside a server; read-only commands open the database read-only. |
| KNOWLEDGEBASE ↔ other tools | JSON Lines records; report `problem`; exit codes; `--describe`; rendered Markdown/text where a renderer is the point. |
| KNOWLEDGEBASE ↔ backup | SQLite `VACUUM INTO` snapshots and JSONL export; no live restore. |

## The two record worlds

There are two related but distinct shapes:

1. **API DTOs** — JSON objects used by the client and server. They are
   versioned by `/api/v1` and by the shared Go types; they are not the tool
   protocol.
2. **Records** — JSON Lines the CLI emits on stdout: `kb-entry`, `kb-type`,
   `kb-key`, `kb-change`, `kb-revision`, `kb-log`, `kb-status`, `kb-sync`,
   `kb-server-info`, `kb-config` (one client setting, from `knowledgebase config`),
   `kb-cache` (the client cache, from `knowledgebase cache verify` and `clear`),
   `kb-lifecycle` and `kb-lifecycle-answer` (from `knowledgebase lifecycle get`), plus
   report's `problem`, `command` and `version` and, through emits, kinds owned
   by other tools such as `finding`.

The client translates API responses into records. An emit template can
produce any record kind its type declares. This keeps the API free to change
without breaking pipelines, and keeps the pipeline records stable and
schema-published.

## Process model

- HTTP handlers are concurrent; writes go through one change service that
  serialises commits.
- The check worker is a small pool (default 2 checks in parallel). Jobs are
  persisted before execution, so a restart can mark interrupted runs and
  re-queue the change.
- Approval and apply are separate: approval records a decision; apply is a
  transaction. The UI can show `approved` briefly before `applied` if another
  write is committing.
- The backup scheduler is one goroutine with a context; a manual backup takes
  the same lock. A manual backup from the UI or API runs in the background and
  the page follows its live stream, or polls it without one.
- Committed writes report what they changed to an in-process live hub, which
  fans coalesced invalidations out to the open admin UI and API streams. It is
  not a queue: nothing is persisted, and a client that misses a hint reads
  current state instead (ADR 0015).
- The check runner bounds the checks running at once across every change by
  the `checks.workers` setting.
- There is no message queue, cache server, cron daemon or sidecar.

## Request flows

### Read

1. `knowledgebase` validates flags and reads its config.
2. It calls the API (or `--offline` reads SQLite).
3. The server authorises the token for `read`, queries the store, returns
   entries/types/keys.
4. The client writes through to the cache, then prints records or tables.
5. `knowledgebase render` or `knowledgebase match` uses the synced type definition and templates
   locally.

### Lifecycle lookup

1. `knowledgebase lifecycle get` sends one model to the server; it keeps no copy.
2. The server refuses text that is an address or a host name, then looks in
   its lifecycle cache. An answer less than seven days old ends here.
3. Otherwise it waits its turn, looks again, and asks eol.network if the last
   minute's requests and any pause the source asked for allow it.
4. It reduces the answer to the members knowledgebase uses, marks each product exact or
   similar, stores the answer and returns it.
5. If the source cannot be asked, it returns an older answer marked stale, or
   429 or 503 with `Retry-After`.

Structured lifecycle queries retain their opaque IDs in knowledgebase. For software, the
server validates and caches one complete endoflife.date dataset, matches
identifiers and releases locally, and returns evidence or ambiguity; it never
sends individual software queries to the provider (ADR 0024).

### Propose

1. The client reads the current entry (or builds a new one with a ULID).
2. It applies the local edit, validates what it can, and sends a change with
   base revisions and a client-generated change ID.
3. The server checks structure and base revisions, stores the change as
   `pending`, and queues policy checks.
4. The client stores the change and shows a pending overlay; it can poll with
   `knowledgebase change get` or wait.
5. Checks finish; the change becomes `ready` or `blocked`.
6. An admin approves or rejects it. Applying writes entry revisions and
   audit rows in one transaction.
7. The client syncs the new entry revision and removes the overlay.

### Live update

1. A page takes the live hub's position, then reads what it shows.
2. It opens its live stream from that position and receives whatever was
   published meanwhile, then `ready`.
3. A commit publishes a `sync`, `change` or `backup` invalidation after it
   commits; the store reports it to the hub inside the writer.
4. Each stream rechecks its credential, takes its coalesced invalidations and
   writes them as events.
5. The page reads the views the invalidation names again, with ordinary
   authorised GETs; `knowledgebase sync --watch` runs its normal sync instead.

### Admin edit

The admin UI submits the same change shape with an auto-approve preference.
The server validates, checks, and either applies immediately (when the admin
chose and checks pass) or leaves it for the review queue. The change and its
history remain visible either way.

### Backup

The scheduler runs `VACUUM INTO` into a temp file, runs
`PRAGMA integrity_check` on the copy, hashes it, renames it into place, prunes
old snapshots and optionally runs a configured post-backup command. The live
database stays open.

## Deployment envelope

- One container or host, one data volume, one admin, a handful of client
  tokens.
- Expected v1 size: 1,000–20,000 entries, each a few KiB; changes and history
  kept indefinitely; text only.
- Expected read latency: milliseconds on a tailnet; `knowledgebase match` adds one batch
  lookup, not one request per key.
- Backup size: the database, likely tens to hundreds of MiB.
- CPU: negligible except checks; memory: check backends dominate.
- The default server binds `127.0.0.1:8080`; compose publishes it on the
  tailnet or behind a TLS proxy.

## Failure modes

| Failure | Behaviour |
| --- | --- |
| Server unreachable | Client exits 3 with a one-line reason; `--offline` uses the cache. |
| Stale base revision | Change refused with a `rev` problem; client syncs and resubmits. No automatic rebase. |
| Policy check fails | Change becomes `blocked`; the author sees the problems. |
| Checker missing or times out | Check run `failed`; a required check blocks; admin can fix and recheck. |
| SQLite busy | Short busy timeout; writes fail with exit 3; retry is safe for idempotent change IDs. |
| Check worker crashes/restarts | Queued changes are re-queued; interrupted runs are marked and re-run. |
| Backup fails | Snapshot temp is removed; the failure is logged and shown in the UI; the server keeps serving. |
| DB corrupt | Server refuses to start after an integrity check; restore the last good backup (documented). |
| Client cache corrupt | `knowledgebase cache verify`/`knowledgebase sync --full` rebuilds; pending changes are reported before deletion. |
| Lifecycle source down or limiting | Cached answers are served, marked stale past seven days; other queries get 503 or 429 with `Retry-After`. Nothing else in knowledgebase depends on it. |
| Token revoked | API 401; UI session invalidated on its next request. |
| Force with policy problems | Change applies; problems are attached afterwards, flagged; admin can revert. |

## Why one module and one process

The client and server share validation, templates and records. A split
language or repository would duplicate the most error-prone code and drift
the offline result from the server preview. The load is small; a single
process is an operational advantage, not a compromise.

The API and service layer are separate packages so a future Postgres store or
a read-only replica is an implementation behind an interface, not a rewrite.
