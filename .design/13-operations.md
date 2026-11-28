# 13 — Operations

`kb-server` is one process with one SQLite database and one data volume. This
document covers configuration, first run, containers, backups, upgrades and
disaster recovery.

## Configuration

Configuration has three layers: built-in defaults, a YAML file, environment
variables, then command-line flags. Unknown YAML keys are errors (except
`x-*`), with the file and key named.

`/etc/kb/config.yaml`:

```yaml
listen: 127.0.0.1:8080
base_url: https://kb.example.ts.net
data_dir: /data
log:
  level: info        # debug, info, warn, error
  format: text       # text or json
  requests: true
limits:
  request_body: 32MiB
  check_output: 4MiB
  render_output: 4MiB
checks:
  workers: 2
  timeout: 120s
  change_budget: 10m
backup:
  enabled: true
  dir: /backups
  every: 24h
  keep: 14
  on_start: false
  after: ""          # optional command; receives the backup path
```

Application settings editable in the UI (backup schedule, check defaults,
site name) live in the database. Process settings (listen, data dir, base URL,
log format) live in the file and need a restart. The UI shows which layer set
each effective value.

### Environment

| Variable | Meaning |
| --- | --- |
| `KB_CONFIG` | Config file path. |
| `KB_LISTEN` | Listen address. |
| `KB_BASE_URL` | Public URL used in links and cookies. |
| `KB_DATA_DIR` | Data directory. |
| `KB_LOG_LEVEL`, `KB_LOG_FORMAT` | Logging. |
| `KB_ADMIN_TOKEN` | First-run admin token; used only when no token exists. Never logged. |
| `KB_ADMIN_TOKEN_FILE` | First-run admin token read from a `0600` file; used only when no token exists. |
| `KB_THEMIS_BACKENDS` | Backend directory for the bundled themis. |

A token is never read from argv. The admin token is hashed on first use and
the environment value is not stored.

### First run

```sh
# On a host
kb-server init --data /var/lib/kb --admin-name admin
# prints the admin token once

# Or in a container with the environment set
KB_ADMIN_TOKEN=... kb-server serve
```

`init` creates the data directory, database, migrations and one admin token,
then exits. `serve` on an empty database without `KB_ADMIN_TOKEN` exits 3 with
instructions. It never prints a generated token to logs; the operator chooses
it or captures it from `init`'s stdout.

## Data directory

```text
/data/
├── kb.sqlite          the database
├── kb.sqlite-wal      WAL (while running)
├── kb.sqlite-shm
├── checks/            per-run temporary directories (removed after)
└── backups/           if backup.dir is under data (default uses /backups)
```

The directory and files are owned by the server user, mode `0700`/`0600`.
Backups should be on a different filesystem or copied off-host by the
post-backup hook.

## Container

The image is a multi-stage build:

- a Go stage builds `kb` and `kb-server` with `CGO_ENABLED=0`, `-trimpath` and
  version ldflags;
- an optional checks stage downloads the pinned themis release, verifies its
  sha256 and runs `themis setup` into a fixed backend directory;
- the runtime is `debian:bookworm-slim` with CA certificates and a non-root
  `kb` user (UID/GID 10001), copying both binaries, the schema, seed files and
  the admin assets;
- `WITH_CHECKS=0` builds a slim image with no themis; the operator mounts a
  compatible binary and backends and configures the check commands.

Pins live in `versions` at the repository root: the themis release, its
sha256 per architecture, and the backend set. A version is never named
elsewhere.

`compose.yaml` example:

```yaml
services:
  kb:
    image: ghcr.io/astr4liteex/kb:0.1.0
    build:
      context: .
      args:
        WITH_CHECKS: "1"
    environment:
      KB_BASE_URL: ${KB_BASE_URL:-http://localhost:8080}
      KB_ADMIN_TOKEN: ${KB_ADMIN_TOKEN:?set KB_ADMIN_TOKEN in .env}
      KB_LOG_FORMAT: json
    volumes:
      - kb-data:/data
      - ./backups:/backups
      - ./config.yaml:/etc/kb/config.yaml:ro
    ports:
      - "127.0.0.1:8080:8080"
    user: "10001:10001"
    read_only: true
    tmpfs: ["/tmp"]
    cap_drop: ["ALL"]
    security_opt: ["no-new-privileges:true"]
    restart: unless-stopped
    healthcheck:
      test: ["CMD", "/usr/local/bin/kb-server", "healthcheck", "--url", "http://127.0.0.1:8080/readyz"]
      interval: 30s
      timeout: 5s
      retries: 3

volumes:
  kb-data:
```

The compose file pins an image tag, not `latest`. `docker compose up -d` and
`docker compose logs -f` are the expected workflow. The container is one
replica; do not scale it.

### Healthchecks

- `GET /healthz` — process alive, no DB access.
- `GET /readyz` — DB ping, migrations current, not in read-only maintenance.
- `kb-server healthcheck --url ...` exits 0/1 for container healthchecks
  without requiring curl or wget in the image.

## Network and TLS

- Default `listen: 127.0.0.1:8080`. Inside compose it listens on all
  interfaces in the container network but is published only to localhost on
  the host.
- On a tailnet, either publish to the tailnet IP or put `tailscale serve` /
  a reverse proxy in front:

  ```sh
  tailscale serve --bg https / http://127.0.0.1:8080
  ```

- Caddy example:

  ```caddyfile
  kb.example.ts.net {
      reverse_proxy 127.0.0.1:8080
  }
  ```

- `base_url` must match the public URL so cookies and links are correct.
  The server trusts no `X-Forwarded-*` headers unless a trusted proxy is
  configured; use `base_url`, not the request host, for generated links.
- TLS is terminated by the proxy or tailnet. The server serves plain HTTP on
  loopback.

## Backups

A backup is a SQLite snapshot:

1. Create a temp file in the backup directory.
2. `VACUUM INTO` the temp path (consistent, includes committed data).
3. Open the copy, run `PRAGMA integrity_check`, close it.
4. Compute SHA-256, write it to a `.sha256` file.
5. Rename into place as `kb-YYYYMMDDTHHMMSSZ.sqlite`.
6. Prune snapshots beyond `keep`, oldest first.
7. Run `backup.after` with the new path if configured; a failure is logged and
   shown but does not delete the backup.

Settings:

- `enabled` (default true), `dir` (default `/backups`), `every` (default 24h,
  minimum 1h), `keep` (default 14), `on_start` (default false).
- The scheduler starts after migrations. The UI shows the next run, last run,
  last error, size and a download link.
- A manual "Back up now" uses the same path and lock.
- Backups are not encrypted. Use the post-backup hook to copy with
  `age`/`gpg`/`restic` if the backup medium is not trusted.

### Restore

Live restore is not supported in v1. The documented procedure:

1. Stop the server.
2. Move the current `/data/kb.sqlite*` aside.
3. Copy the backup to `/data/kb.sqlite`, set ownership and mode.
4. Start the server, watch `/readyz`, run `kb-server verify` (integrity and
   migration check).
5. Run a smoke read (`kb server info`, `kb entry get --limit 1`).
6. Re-point clients if the URL changed; otherwise sync.

A restore drill is part of build step 14: restore the latest backup into a
temporary data directory, start a second instance on another port, and compare
record counts and a sample of entries.

### Export and import

- `GET /api/v1/export` and `kb-server export` write JSONL records: a header,
  types, keys, then current entries. It is for portability and review, not a
  substitute for a backup (no history, check logs or audit).
- `kb-server import` validates and applies records in one admin operation
  with a dry-run. IDs and slugs are preserved; conflicts are refused.
- Import is admin-only and audited.

## Upgrades

1. Take a backup (or confirm the pre-migration one).
2. Pull the new image/binary.
3. Start; embedded migrations run in a transaction after a pre-migration
   backup.
4. Watch `/readyz` and the logs.
5. Sync a client and read one entry/type.
6. Roll back by stopping and restoring the pre-migration backup; the new
   binary's schema is not readable by the old one.

The API version and record schema versions are printed by `kb-server version`
and `/api/v1/info`. A client refuses an unknown major rather than guessing.

## Monitoring

- Logs to stderr as text or JSON: startup, listen address, DB path, migration
  result, request line (method, path, status, duration, request ID, actor),
  check runs, backups, errors. Never tokens or request bodies.
- `/readyz` for the container; an external tailnet monitor can poll it.
- The dashboard and `/api/v1/info` show DB size, last backup, pending/blocked
  changes and failed checks.
- A backup older than two intervals, or a failed backup, is shown as a
  warning. No paging/alerting in v1; use the JSON logs.

## Resource sizing

| Resource | Guidance |
| --- | --- |
| CPU | 1–2 cores; checks dominate bursts. |
| Memory | 256–512 MiB for the server; check backends add their own. |
| Disk | Database plus 2× backups; text data is small. |
| File descriptors | One SQLite writer, a read pool and check subprocesses; defaults are fine. |

The check worker defaults to 2 parallel checks to keep themis/Vale memory
predictable. Raise it only after measuring.

## systemd (host install)

```ini
[Unit]
Description=kb server
After=network-online.target
Wants=network-online.target

[Service]
User=kb
Group=kb
ExecStart=/usr/local/bin/kb-server serve --config /etc/kb/config.yaml
Restart=on-failure
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ReadWritePaths=/var/lib/kb /var/backups/kb
Environment=KB_ADMIN_TOKEN_FILE=/etc/kb/admin-token

[Install]
WantedBy=multi-user.target
```

The token file is `0600`, owned by `kb`, and read at first start only. Keep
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
