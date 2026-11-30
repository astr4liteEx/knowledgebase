# Deploying kb

`kb-server` is one process with one SQLite database and one data directory.
Run it in the provided container or as a systemd service. It serves plain HTTP
on a private address; put TLS and the tailnet in front of it.

## Images

The images are pinned by version, never `latest`:

| Image | Contents | Use |
| --- | --- | --- |
| `ghcr.io/astr4liteex/kb:<version>` | `kb`, `kb-server`, CA certificates, the pinned themis and its backends | The default; policy checks run |
| `ghcr.io/astr4liteex/kb:<version>-slim` | The same server without themis or backends | Deployments that manage checker binaries themselves |

Both run as UID/GID `10001`, with `HOME=/data`,
`KB_DATA_DIR=/data` and a writable `/data` volume. The root filesystem is
read-only; `/tmp` is a tmpfs. The healthcheck calls
`kb-server healthcheck --url http://127.0.0.1:8080/readyz`, so the image needs
no curl or wget.

Build the full image locally with `docker build -t kb:dev .` or let compose
build it. `WITH_CHECKS=0` builds the slim image:

```sh
WITH_CHECKS=0 docker compose build
WITH_CHECKS=0 docker compose up -d
```

The slim entrypoint sets `KB_CHECKS_DISABLED=1` when
`/usr/local/bin/themis` is absent. The server logs a warning, the admin UI
shows a banner, `GET /api/v1/settings` reports `checks.disabled: true` and
`GET /api/v1/info` lists the `checks-disabled` capability.

## First run with compose

```sh
cp .env.example .env
token=$(printf 'kb_%s_%s' "$(openssl rand -hex 4)" "$(openssl rand -hex 24)")
sed -i "s/^KB_ADMIN_TOKEN=.*/KB_ADMIN_TOKEN=$token/" .env
unset token
docker compose up -d
docker compose ps
```

Use a token with the shape `kb_<8 characters>_<secret>`. The server stores
only its SHA-256 hash. The first start creates the admin token from
`KB_ADMIN_TOKEN`; later starts ignore the variable. A longer random token is
fine; the 8-character part is the public prefix shown in the UI and audit log.

`.env` is not committed. `.env.example` also carries `KB_IMAGE`,
`KB_VERSION`, `KB_BASE_URL`, `KB_PORT` and `WITH_CHECKS`. `KB_PORT` changes
the host port only; the container always listens on 8080.

The compose file mounts:

| Host | Container | Purpose |
| --- | --- | --- |
| `./config.yaml` | `/etc/kb/config.yaml` (read-only) | Process settings |
| named volume `kb-data` | `/data` | Database, lock and local check files |
| named volume `kb-backups` | `/backups` | Scheduled and manual backups |

The database and backups are separate volumes so a backup survives the data
volume. Copy backups off the host; they are not encrypted.

To use a host directory instead of a named volume, change the volume entry to
a bind mount and set ownership to `10001:10001`:

```yaml
volumes:
  - /srv/kb/data:/data
  - /srv/kb/backups:/backups
```

## Configuration

The compose file mounts `config.yaml` at the default path. `KB_CONFIG` or
`--config` names another file. The file is optional; its absence leaves the
built-in defaults. Unknown keys are errors except `x-*`.

```yaml
listen: 0.0.0.0:8080
base_url: https://kb.example.ts.net
data_dir: /data
log:
  level: info
  format: json
limits:
  request_body: 32MiB
checks:
  workers: 2
  timeout: 120s
  change_budget: 10m
  disabled: false
backup:
  enabled: true
  dir: /backups
  every: 24h
  keep: 14
  on_start: false
  after: ""
```

Process settings need a restart. Application settings (backup schedule,
check defaults) live in the database, are edited in the admin UI, and take
effect without one. The UI and `GET /api/v1/settings` show each value's
source (`default`, `file`, `env`, `flag` or `database`).

Environment variables:

| Variable | Default | Meaning |
| --- | --- | --- |
| `KB_CONFIG` | `/etc/kb/config.yaml` | Configuration file |
| `KB_LISTEN` | `127.0.0.1:8080` | Listen address |
| `KB_BASE_URL` | empty | Public URL for links and secure cookies |
| `KB_DATA_DIR` | `./data` | Data directory |
| `KB_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `KB_LOG_FORMAT` | `text` | `text` or `json` |
| `KB_LIMITS_REQUEST_BODY` | `32MiB` | Largest request body |
| `KB_CHECKS_DISABLED` | `false` | Record skipped checks instead of running policy checks |
| `KB_ADMIN_TOKEN` | empty | Bootstrap admin token, first start only |
| `KB_ADMIN_TOKEN_FILE` | empty | File holding the bootstrap token |

The server reads no other environment variable; checkers only receive what
their definition names in `config.env` or `config.env_from`.

## Network and TLS

Compose publishes the port on `127.0.0.1` only. Keep it there and put a
reverse proxy or the tailnet in front.

Caddy on the same host:

```caddyfile
kb.example.ts.net {
    reverse_proxy 127.0.0.1:8080
}
```

Tailscale:

```sh
tailscale serve --bg http://127.0.0.1:8080
tailscale serve status
```

Set `base_url` to the public URL, including `https://`. The server uses it
for generated links and for cookie security; a mismatch produces wrong links
or insecure cookies. The server does not trust `X-Forwarded-*` headers from an
unconfigured proxy, so terminate TLS in front and keep the public URL in
`base_url`.

Do not expose the token endpoint or admin UI over plain HTTP outside a trusted
network. Tokens are bearer credentials; anyone who reads one has its role.

## Reverse proxy and body limits

The server caps request bodies at `limits.request_body` (32 MiB by default),
including imports. A proxy should allow at least that size and should not
buffer responses indefinitely. Sync responses are streamed JSON Lines, not one
large JSON document.

## Slim image with external checks

Mount a compatible `themis` at `/usr/local/bin/themis` and its backends where
the seeded checks expect them:

```yaml
services:
  kb:
    image: ghcr.io/astr4liteex/kb:0.1.0-slim
    environment:
      KB_CHECKS_DISABLED: "0"
      THEMIS_BACKENDS: /opt/themis/backends
    volumes:
      - /usr/local/bin/themis:/usr/local/bin/themis:ro
      - /var/lib/themis/backends:/opt/themis/backends:ro
```

The entrypoint only sets `KB_CHECKS_DISABLED=1` when `/usr/local/bin/themis`
is absent, so mounting the binary is enough; the explicit `0` makes the
intent clear. The seeded checks call `themis` from `PATH` and pass
`THEMIS_BACKENDS` through `config.env_from`. Run `themis setup` on the host
first, or point `THEMIS_BACKENDS` at a directory with one executable per
backend (`betterleaks`, `harper-cli`, `rumdl`, `vale`).

## Backups

The server takes scheduled backups into `/backups` (or the configured
directory), keeps 14 by default, and writes a SHA-256 sidecar. Take one before
every upgrade:

```sh
docker compose exec kb kb-server backup now --dir /backups
docker compose exec kb kb-server backup verify --dir /backups
```

The backup volume is the only copy on the host. Copy it off-host with the
`backup.after` hook (file only), for example `restic backup "$1"`, or a host
job that reads the volume. See [`backup-restore.md`](backup-restore.md).

## Upgrades

1. Take a backup and verify it.
2. Change `KB_IMAGE`/`KB_VERSION` or pull the new image.
3. `docker compose up -d`.
4. Watch `/readyz` and the logs. Embedded migrations run in a transaction
   after a pre-migration backup; if the backup fails, the server does not
   start.
5. Sync a client and read one entry and one type.
6. If the new version fails, stop it and restore the pre-migration backup with
   the old image. A database newer than the binary is refused.

Do not run two server processes against one data directory. The data
directory lock makes the second refuse, but the supported deployment is one
container.

## Monitoring

- `/healthz`: the process is alive; no database access.
- `/readyz`: database ping and current migrations.
- Logs to stderr as text or JSON: startup, listen address, database path,
  migrations, requests, checks, backups and errors. Tokens and request bodies
  are never logged.
- A backup older than two intervals, or a failed backup, is shown as a warning
  in the UI. There is no paging in v1; use the JSON logs.
- The admin dashboard shows database size, last backup, pending and blocked
  changes and failed checks.

## Resources

| Resource | Guidance |
| --- | --- |
| CPU | 1–2 cores; check bursts dominate |
| Memory | 256–512 MiB for the server; backends add their own |
| Disk | Database plus at least 2× backups |
| File descriptors | One SQLite writer, a read pool and check subprocesses |

`checks.workers` defaults to 2. Raise it only after measuring themis or Vale
memory use.

## Troubleshooting

| Symptom | Check |
| --- | --- |
| Container exits with `no admin token` | Set `KB_ADMIN_TOKEN` or run `kb-server init` on the volume |
| `/readyz` fails | `docker compose logs kb`; the database may be migrating or damaged |
| Browser login loops | `KB_BASE_URL` does not match the URL in the browser; HTTPS sets secure cookies |
| `permission denied` on `/data` | The bind mount is not owned by `10001:10001` |
| Slim image has no checks | Expected; mount themis and set `KB_CHECKS_DISABLED=0` |
| Backup hook fails | The hook runs without `KB_*` variables; pass secrets through its own environment |
