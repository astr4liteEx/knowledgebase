# 13 — Operations

`knowledgebase-server` is one process with one SQLite database and one data volume. This
document covers configuration, first run, containers, backups, upgrades and
disaster recovery.

## Configuration

Configuration has three layers: built-in defaults, a YAML file, environment
variables, then command-line flags. Unknown YAML keys are errors (except
`x-*`), with the file and key named.

`/etc/knowledgebase/config.yaml`:

```yaml
listen: 127.0.0.1:8080
base_url: https://kb.example.ts.net
data_dir: /data
log:
  level: info        # debug, info, warn, error
  format: text       # text or json
limits:
  request_body: 32MiB
checks:
  workers: 2
  timeout: 120s
  change_budget: 10m
  disabled: false    # the slim image sets this through the environment
backup:
  enabled: true
  dir: /backups
  every: 24h
  keep: 14
  on_start: false
  after: ""          # optional command; receives the backup path
lifecycle:
  enabled: false     # true asks eol.network for hardware lifecycles
  software_enabled: false # true fetches endoflife.date's complete dataset
  user_agent: lifecycle-lookup/1.0
```

Application settings editable in the UI (backup schedule, check defaults,
site name) live in the database. Process settings (listen, data dir, base URL,
log format) live in the file and need a restart. The UI shows which layer set
each effective value.

The application settings are `backup.enabled`, `backup.dir`, `backup.every`,
`backup.keep`, `backup.on_start`, `checks.workers`, `checks.timeout`,
`checks.change_budget` and `checks.global_set`; `site_name` is fixed at `knowledgebase`
in v1. `review.four_eyes` is an application setting, off by default. Each
one's effective value is the database value if an admin set one,
else the file's or the environment's, else the built-in default. The file's
`backup` and `checks` sections are therefore the layer under the database,
and every layer obeys the same ranges (`every` at least 1h, `keep` 1–1000,
`workers` 1–16, an absolute `dir`). A database value can be reset, which
deletes it so the lower layer shows again; saving the settings form stores
only the values that changed. Every write is audited with its before and
after values. The check settings apply to the next check without a restart:
`workers` bounds the checks running at once across every change, `timeout`
applies to a check without its own, and `change_budget` caps one change's
checks. `backup.after` runs a command, so it is a process setting: file
only, shown read-only in the UI. `GET /api/v1/settings` reports every
setting with its value, default, source (`default`, `file`, `env`, `flag`,
`database`, `fixed`) and scope.

### Environment

| Variable | Meaning |
| --- | --- |
| `KNOWLEDGEBASE_CONFIG` | Config file path. |
| `KNOWLEDGEBASE_LISTEN` | Listen address. |
| `KNOWLEDGEBASE_BASE_URL` | Public URL used in links and cookies. |
| `KNOWLEDGEBASE_DATA_DIR` | Data directory. |
| `KNOWLEDGEBASE_LOG_LEVEL`, `KNOWLEDGEBASE_LOG_FORMAT` | Logging. |
| `KNOWLEDGEBASE_LIMITS_REQUEST_BODY` | Largest API request body, such as `32MiB`. |
| `KNOWLEDGEBASE_CHECKS_DISABLED` | `1` records one skipped check per change instead of running policy checks. Structural validation still runs. |
| `KNOWLEDGEBASE_ADMIN_TOKEN` | First-run admin token; used only when no token exists. Never logged. |
| `KNOWLEDGEBASE_ADMIN_TOKEN_FILE` | First-run admin token read from a `0600` file; used only when no token exists. |
| `KNOWLEDGEBASE_GITHUB_CLIENT_ID` | Optional GitHub OAuth App client ID; also configurable as `github.client_id` in YAML. |
| `KNOWLEDGEBASE_GITHUB_CLIENT_SECRET` | GitHub OAuth App client secret; environment only, not shown in settings. |
| `KNOWLEDGEBASE_AI_ENABLED` | Explicitly enable optional OpenAI drafting; off by default. |
| `KNOWLEDGEBASE_AI_MODEL` | Operator-selected OpenAI model. |
| `KNOWLEDGEBASE_AI_OPENAI_API_KEY` | Provider credential; environment only, not shown in settings. |
| `KNOWLEDGEBASE_LIFECYCLE_ENABLED` | Explicitly enable hardware lifecycle lookups at eol.network; off by default. |
| `KNOWLEDGEBASE_LIFECYCLE_SOFTWARE_ENABLED` | Independently enable the endoflife.date software dataset; off by default. |
| `KNOWLEDGEBASE_LIFECYCLE_USER_AGENT` | How the server names itself to the lifecycle sources. |
| `KNOWLEDGEBASE_LIFECYCLE_API_KEY` | Optional eol.network key; environment only, not shown in settings. |
| `PROSECHECK_BACKENDS` | Backend directory for the bundled prosecheck, passed to its checks through `env_from`. |

A token is never read from argv. The admin token is hashed on first use and
the environment value is not stored.

AI drafting sends the prompt, generated type schema and deliberately supplied
excerpts to OpenAI only after disclosure and consent. A local, best-effort
preflight is optional. Requests, output, concurrency and per-account use are
bounded; no monetary budget is claimed. Review provider retention and egress
before enabling it. Setup, receipt recovery and failure handling are in
[`docs/deployment.md`](../docs/deployment.md#optional-ai-assisted-drafting).

Lifecycle lookups need outbound HTTPS to `eol.network`. The server sends at
most 10 requests a minute, or 60 with a key, one at a time, and waits as the
source asks. Its cache is the `lifecycle_answers` table: at most 5,000 answers,
in backups but never in sync or exports. See
[the guide](../docs/lifecycle.md) and ADR 0023.

Software lookups need outbound HTTPS to `endoflife.date`; only the complete
dataset is fetched, with no inventory query. Its validated dataset is kept in
the `lifecycle_dataset` table, including in backups but not sync or exports.
See the guide and ADR 0024.

### First run

```sh
# On a host
knowledgebase-server init --data /var/lib/kb --admin-name admin
# prints the admin token once

# Or in a container with the environment set
KNOWLEDGEBASE_ADMIN_TOKEN=... knowledgebase-server serve
```

`init` creates the data directory, database, migrations and one admin token,
then exits. On a missing database, `serve` without a valid bootstrap token
exits 3 with instructions before creating a data directory, lock or database.
An existing recovery admin does not require the bootstrap environment or file.
The server never prints a generated token to logs; the operator chooses it or
captures it from `init`'s stdout.

## Data directory

```text
/data/
├── knowledgebase.sqlite          the database
├── knowledgebase.sqlite-wal      WAL (while running)
├── knowledgebase.sqlite-shm
├── knowledgebase.lock            the data directory lock (holder's PID)
├── checks/            per-run temporary directories (removed after)
└── backups/           if backup.dir is under data (default uses /backups)
```

`serve` holds an exclusive lock on `knowledgebase.lock` for its whole life, so a second
server on the same data directory refuses to start. `init`, `seed`, `restore`,
`import`, `token create` and `token revoke` take the same lock and refuse to
run beside a server; the lock is also the migration lock. Manage tokens
through the admin UI or API while the server runs. `backup now`, `backup
list`, `backup verify`, `verify`, `export` and `token list` open the database
read-only and are safe while the server runs. Token commands require an
existing database with a current schema; they do not migrate it. The kernel
releases the lock when the process exits, so a crash never leaves it stale.

The directory and files are owned by the server user, mode `0700`/`0600`.
Backups should be on a different filesystem or copied off-host by the
post-backup hook.

## Container

The image is a multi-stage build:

- a Go stage builds `knowledgebase` and `knowledgebase-server` with `CGO_ENABLED=0`, `-trimpath` and
  version ldflags;
- an optional checks stage downloads the pinned prosecheck release, verifies its
  sha256 and runs `prosecheck setup` into a fixed backend directory;
- the runtime is `debian:bookworm-slim` with CA certificates and a non-root
  `knowledgebase` user (UID/GID 10001), copying both binaries, the schema and seed
  files; the admin UI assets are embedded in the server binary;
- `WITH_CHECKS=0` builds a slim image with no prosecheck. Its entrypoint sets
  `KNOWLEDGEBASE_CHECKS_DISABLED=1` when `/usr/local/bin/prosecheck` is absent. The server
  logs a warning, shows a UI banner, reports `checks.disabled` in settings and
  adds the `checks-disabled` capability to `/api/v1/info`. Every change then
  records one `skipped` check and goes ready; force records
  `skipped-after-force`. Structural validation still runs. To turn checks
  back on, mount a compatible binary and backends and set
  `KNOWLEDGEBASE_CHECKS_DISABLED=0`.

Pins live in `versions` at the repository root: the prosecheck release, its URL
and sha256 per architecture. The backends are pinned by the prosecheck release's
own embedded versions file. A version is never named elsewhere.

`compose.yaml` example:

```yaml
services:
  knowledgebase:
    image: ghcr.io/astr4liteex/knowledgebase:0.1.0
    build:
      context: .
      args:
        WITH_CHECKS: "1"
    environment:
      KNOWLEDGEBASE_BASE_URL: ${KNOWLEDGEBASE_BASE_URL:-http://localhost:8080}
      KNOWLEDGEBASE_ADMIN_TOKEN: ${KNOWLEDGEBASE_ADMIN_TOKEN:?set KNOWLEDGEBASE_ADMIN_TOKEN in .env}
      KNOWLEDGEBASE_LOG_FORMAT: json
    volumes:
      - knowledgebase-data:/data
      - ./backups:/backups
      - ./config.yaml:/etc/knowledgebase/config.yaml:ro
    ports:
      - "127.0.0.1:8080:8080"
    user: "10001:10001"
    read_only: true
    tmpfs: ["/tmp"]
    cap_drop: ["ALL"]
    security_opt: ["no-new-privileges:true"]
    restart: unless-stopped
    healthcheck:
      test: ["CMD", "/usr/local/bin/knowledgebase-server", "healthcheck", "--url", "http://127.0.0.1:8080/readyz"]
      interval: 30s
      timeout: 5s
      retries: 3

volumes:
  knowledgebase-data:
```

The compose file pins an image tag, not `latest`. `docker compose up -d` and
`docker compose logs -f` are the expected workflow. The container is one
replica; do not scale it.

### Healthchecks

- `GET /healthz` — process alive, no DB access.
- `GET /readyz` — DB ping, migrations current, not in read-only maintenance.
- `knowledgebase-server healthcheck --url ...` exits 0/1 for container healthchecks
  without requiring curl or wget in the image.

## Network and TLS

- Default `listen: 127.0.0.1:8080`. Inside compose it listens on all
  interfaces in the container network but is published only to localhost on
  the host.
On a tailnet, either publish to the tailnet IP or put `tailscale serve` / a
reverse proxy in front:

```sh
tailscale serve --bg http://127.0.0.1:8080
```

Caddy example:

```caddyfile
knowledgebase.example.ts.net {
    reverse_proxy 127.0.0.1:8080
}
```

`base_url` must match the public URL so cookies and links are correct. The
server trusts no `X-Forwarded-*` headers unless a trusted proxy is configured;
use `base_url`, not the request host, for generated links. TLS is terminated
by the proxy or tailnet. The server serves plain HTTP on loopback.

### Live streams

`/admin/live` and `/api/v1/live` are long-lived Server-Sent Events responses
([09 — API](09-api.md#live-updates)). The server lifts its own read and write
timeouts for them and sends a heartbeat every 20 seconds. A proxy must pass
each event on as it is written and keep an idle stream open longer than the
heartbeat: `tailscale serve` and Caddy do so as configured above; nginx needs
`proxy_buffering off` (the server also sends `X-Accel-Buffering: no`),
`proxy_http_version 1.1` and a `proxy_read_timeout` above 20 seconds. A proxy
that buffers or times streams out does not break the UI: pages fall back to
polling and manual refresh, and `knowledgebase sync --watch` keeps reconnecting. Each
stream is one connection; one browser shares one stream between its tabs.
On shutdown the server ends its streams first, so clients reconnect to the
next process and start with a reset.

## Backups

A backup is a SQLite snapshot:

1. Create an empty `0600` temp file in the backup directory (created `0700`
   if missing).
2. `VACUUM INTO` the temp path (consistent, includes committed data). It runs
   on a read connection, so writers keep committing.
3. Open the copy immutably, run `PRAGMA integrity_check`, close it.
4. Compute SHA-256.
5. Rename into place as `kb-YYYYMMDDTHHMMSSZ.sqlite` (a taken name moves the
   time forward a second), then write the sidecar
   `kb-YYYYMMDDTHHMMSSZ.sqlite.sha256` in `sha256sum` format, so
   `sha256sum -c` works in the backup directory.
6. Prune snapshots beyond `keep`, oldest first, with their sidecars. Only
   files with a backup name are touched.
7. Run `backup.after` with the new path if configured; a failure is logged and
   shown but does not delete the backup.

Any failure before the rename removes the temp file and leaves earlier
backups alone. Temp files older than an hour, left by a crash, are removed at
the next backup.

Settings:

- `enabled` (default true), `dir` (default `/backups`), `every` (default 24h,
  minimum 1h), `keep` (default 14), `on_start` (default false).
- The scheduler starts after migrations. The next scheduled backup is one
  interval after the last attempt of any kind (or after the server started,
  before the first attempt); after a failed attempt it tries again an hour
  later. `on_start` takes a backup at each start when the schedule is on.
  Changing a backup setting wakes the scheduler.
- The UI shows the next run, last run, last error, size and a download link.
  The last attempt and the last success are stored in the database; each
  backup, failure, hook failure and download is audited.
- A manual "Back up now" (UI, `POST /api/v1/backups`) uses the same path and
  lock, and works when the schedule is off. A second backup while one runs
  is refused with `busy`.
- `knowledgebase-server backup now` takes the same backup from a read-only connection,
  prunes and runs the hook. It records no status in the database, which it
  does not write; its output is the record.
- Downloads (`GET /api/v1/backups/{name}`, and the UI link) are admin only,
  audited, and carry `Content-Disposition` and `X-KNOWLEDGEBASE-SHA256`. Only a regular
  file with a backup name in the backup directory is served.
- Backups are not encrypted. Use the post-backup hook to copy with
  `age`/`gpg`/`restic` if the backup medium is not trusted.

The post-backup hook (`backup.after`, configuration file only) runs as
`/bin/sh -c "<command>" kb-backup-hook <path>`, so the backup path is `$1`.
Its working directory is the backup directory and its environment is the
server's without `KNOWLEDGEBASE_*` variables, so the first-run admin token never reaches
it. It may run 10 minutes; then its process group is killed. Its output is
logged line by line and the first 4 KiB are kept with the last run. The
settings page and `GET /api/v1/backups` show the command to admins, so keep
secrets out of it: pass them through the server's environment (for example
`RESTIC_PASSWORD_FILE`).

A pre-migration backup is named
`kb-YYYYMMDDTHHMMSSZ-pre-migration-<from>-to-<to>.sqlite`. Retention never
deletes it; remove it by hand once the new version has proved itself.

### Restore

Live restore is not supported in v1. The documented procedure:

1. Stop the server.
2. Run `knowledgebase-server restore --from <backup> --data <dir>`. It refuses while a
   server holds the data directory, verifies the backup (its sidecar hash
   when there is one, and the integrity check), moves the current
   `knowledgebase.sqlite`, `-wal` and `-shm` aside as `knowledgebase.sqlite.before-restore-<stamp>`,
   copies the backup into place (`0600`), checks the result and records the
   restore in its audit log. Set the data directory's ownership if the
   command ran as another user.
3. Start the server, watch `/readyz`, run `knowledgebase-server verify` (integrity and
   migration check).
4. Run a smoke read (`knowledgebase server info`, `knowledgebase entry get --limit 1`).
5. Re-point clients if the URL changed; otherwise sync.

`serve` runs `PRAGMA integrity_check` before it serves and refuses a damaged
database with the restore command to run.

A restore drill is part of build step 14: restore the latest backup into a
temporary data directory, start a second instance on another port, and compare
record counts and a sample of entries.

### Export and import

- `GET /api/v1/export` and `knowledgebase-server export` write JSONL records: a header,
  types, keys, then current entries. It is for portability and review, not a
  substitute for a backup (no history, check logs or audit).
- `knowledgebase-server import` validates and applies records in one admin operation
  with a dry-run. IDs and slugs are preserved; conflicts are refused.
- Import is admin-only and audited.

The export's first record is a `kb-export` header (`schema/kb-export.schema.json`)
with the server version, the time, the sync cursor and the record counts.
Types follow by name, then key definitions by name, then published entries by
type and slug, read in one transaction. The bytes are deterministic for one
database state and clock. Tombstones, history, changes, check runs, audit,
settings, sessions and tokens are never exported. The export download is
audited.

An import reads the whole stream first. A malformed line, an unknown kind or
version, a second header, or counts that do not match the header (a cut-off
stream) refuse it, with each problem's line. Then, in one write transaction:

- a type or key definition that exists with the same definition is left
  alone; one that differs is a conflict;
- an entry whose ID or slug exists on this server, published or deleted, is a
  conflict;
- new key definitions and types are written with their timestamps, then the
  entries go in as changes of at most 500 add ops each, all applied in the
  same transaction and approved by the importing admin. Each change is
  structurally validated against the final state, so links may point
  anywhere in the import. Policy checks do not run (ADR 0003, amended). Each
  change carries an `x-kb-import` member naming the import, its part and the
  source header;
- entries keep `created_at` and `updated_at`, so their revisions equal the
  source's, and re-exporting gives the same records.

Any conflict or invalid record refuses the whole import and nothing is
written; `--dry-run` (CLI), `?dry_run=1` (API) and the UI's first step report
the same problems without writing. The API and UI take at most the request
body limit (32 MiB); `knowledgebase-server import` takes any size but only while the
server is stopped. The UI keeps an uploaded export in memory for 30 minutes
between its dry run and the admin's confirmation, for the uploading token
only. To move a knowledge base, import into an empty data directory
(`knowledgebase-server import --data <new>`), then run `init` for an admin token; `init`
and `serve` add the built-in checks and any built-in type the export lacks.

## Upgrades

1. Take a backup (or confirm the pre-migration one).
2. Pull the new image/binary.
3. Start; embedded migrations run in a transaction after a pre-migration
   backup. `serve` and `init` take it under the data directory lock, into the
   database's `backup.dir` setting or the configuration's. If the backup
   fails, the database is not migrated and the server does not start. A
   database newer than the binary is refused.
4. Watch `/readyz` and the logs.
5. Sync a client and read one entry/type.
6. Roll back by stopping and restoring the pre-migration backup; the new
   binary's schema is not readable by the old one.

The API version and record schema versions are printed by `knowledgebase-server version`
and `/api/v1/info`. A client refuses an unknown major rather than guessing.

## Monitoring

- Logs to stderr as text or JSON: startup, listen address, DB path, migration
  result, request line (method, path, status, duration, request ID, actor),
  check runs, backups, errors. Never tokens or request bodies. A live
  stream's request line is written when it ends, with how long it lasted.
- `/readyz` for the container; an external tailnet monitor can poll it.
- The authenticated dashboard shows the main DB file size (excluding WAL)
  and pending, ready, blocked and failed changes among the latest 500 changes
  visible to the viewer. Reviewers see all authors; other users see their
  own. Backup status is shown to admins, and `GET /api/v1/backups` is the
  admin-only API for it. `/api/v1/info` is public and reports compatibility,
  cursor and capabilities, not operational counts or backup details. There
  is no consolidated monitoring API in v0.1 (ADR 0019).
- A backup older than two intervals, or a failed backup, is shown as a
  warning. No paging/alerting in v1; use the JSON logs.

## Resource sizing

| Resource | Guidance |
| --- | --- |
| CPU | 1–2 cores; checks dominate bursts. |
| Memory | 256–512 MiB for the server; check backends add their own. |
| Disk | Database plus 2× backups; text data is small. |
| File descriptors | One SQLite writer, a read pool and check subprocesses, plus one connection per live stream (at most 256); defaults are fine. |

The check worker defaults to 2 parallel checks to keep prosecheck/Vale memory
predictable. Raise it only after measuring.

## systemd (host install)

```ini
[Unit]
Description=knowledgebase server
After=network-online.target
Wants=network-online.target

[Service]
User=knowledgebase
Group=knowledgebase
ExecStart=/usr/local/bin/knowledgebase-server serve --config /etc/knowledgebase/config.yaml
Restart=on-failure
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ReadWritePaths=/var/lib/kb /var/backups/kb
Environment=KNOWLEDGEBASE_ADMIN_TOKEN_FILE=/etc/knowledgebase/admin-token

[Install]
WantedBy=multi-user.target
```

The token file is `0600`, owned by `knowledgebase`, and read at first start only. Keep
the environment file out of the repository.

## Disaster recovery checklist

1. Stop the server (or confirm it is down).
2. Preserve logs and the broken database for diagnosis.
3. Restore the newest backup that passes `integrity_check`.
4. Start on the same version; verify migrations and `/readyz`.
5. Check counts, a sample entry, a type, the changelog tail and one client
   sync.
6. Rotate all tokens if the host or token store was compromised.
7. Record the incident and the restore point in the audit log (admin note).
