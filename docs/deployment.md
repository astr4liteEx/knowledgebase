# Deploying knowledgebase

`knowledgebase-server` is one process with one SQLite database and one data directory.
Run it in the provided container or as a systemd service. It serves plain HTTP
on a private address; put TLS and the tailnet in front of it.

## Images

The images are pinned by version, never `latest`:

| Image | Contents | Use |
| --- | --- | --- |
| `ghcr.io/astr4liteex/knowledgebase:<version>` | `knowledgebase`, `knowledgebase-server`, CA certificates, the pinned prosecheck and its backends | The default; policy checks run |
| `ghcr.io/astr4liteex/knowledgebase:<version>-slim` | The same server without prosecheck or backends | Deployments that manage checker binaries themselves |

Both run as UID/GID `10001`, with `HOME=/data`,
`KNOWLEDGEBASE_DATA_DIR=/data` and a writable `/data` volume. The root filesystem is
read-only; `/tmp` is a tmpfs. The healthcheck calls
`knowledgebase-server healthcheck --url http://127.0.0.1:8080/readyz`, so the image needs
no curl or wget.

Build the full image locally with `docker build -t knowledgebase:dev .` or let compose
build it. `WITH_CHECKS=0` builds the slim image:

```sh
WITH_CHECKS=0 docker compose build
WITH_CHECKS=0 docker compose up -d
```

The slim entrypoint sets `KNOWLEDGEBASE_CHECKS_DISABLED=1` when
`/usr/local/bin/prosecheck` is absent. The server logs a warning, the admin UI
shows a banner, `GET /api/v1/settings` reports `checks.disabled: true` and
`GET /api/v1/info` lists the `checks-disabled` capability.

## First run with compose

```sh
cp .env.example .env
token=$(printf 'kb_%s_%s' "$(openssl rand -hex 4)" "$(openssl rand -hex 24)")
sed -i "s/^KNOWLEDGEBASE_ADMIN_TOKEN=.*/KNOWLEDGEBASE_ADMIN_TOKEN=$token/" .env
unset token
docker compose up -d
docker compose ps
```

Use a token with the shape `kb_<8 characters>_<secret>`. The server stores
only its SHA-256 hash. The first start creates the admin token from
`KNOWLEDGEBASE_ADMIN_TOKEN`; later starts ignore the variable. A longer random token is
fine; the 8-character part is the public prefix shown in the UI and audit log.

`.env` is not committed. `.env.example` also carries `KNOWLEDGEBASE_IMAGE`,
`KNOWLEDGEBASE_VERSION`, `KNOWLEDGEBASE_BASE_URL`, `KNOWLEDGEBASE_PORT` and `WITH_CHECKS`. `KNOWLEDGEBASE_PORT` changes
the host port only; the container always listens on 8080.

The compose file mounts:

| Host | Container | Purpose |
| --- | --- | --- |
| `./config.yaml` | `/etc/knowledgebase/config.yaml` (read-only) | Process settings |
| named volume `knowledgebase-data` | `/data` | Database, lock and local check files |
| named volume `knowledgebase-backups` | `/backups` | Scheduled and manual backups |

The database and backups are separate volumes so a backup survives the data
volume. Copy backups off the host; they are not encrypted.

To use a host directory instead of a named volume, change the volume entry to
a bind mount and set ownership to `10001:10001`:

```yaml
volumes:
  - /srv/knowledgebase/data:/data
  - /srv/knowledgebase/backups:/backups
```

## Configuration

The compose file mounts `config.yaml` at the default path. `KNOWLEDGEBASE_CONFIG` or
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
| `KNOWLEDGEBASE_CONFIG` | `/etc/knowledgebase/config.yaml` | Configuration file |
| `KNOWLEDGEBASE_LISTEN` | `127.0.0.1:8080` | Listen address |
| `KNOWLEDGEBASE_BASE_URL` | empty | Public URL for links and secure cookies |
| `KNOWLEDGEBASE_DATA_DIR` | `./data` | Data directory |
| `KNOWLEDGEBASE_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `KNOWLEDGEBASE_LOG_FORMAT` | `text` | `text` or `json` |
| `KNOWLEDGEBASE_LIMITS_REQUEST_BODY` | `32MiB` | Largest request body |
| `KNOWLEDGEBASE_CHECKS_DISABLED` | `false` | Record skipped checks instead of running policy checks |
| `KNOWLEDGEBASE_ADMIN_TOKEN` | empty | Bootstrap admin token, first start only |
| `KNOWLEDGEBASE_ADMIN_TOKEN_FILE` | empty | File holding the bootstrap token |
| `KNOWLEDGEBASE_GITHUB_CLIENT_ID` | empty | GitHub OAuth App client ID; alternatively set `github.client_id` in YAML |
| `KNOWLEDGEBASE_GITHUB_CLIENT_SECRET` | empty | GitHub OAuth App client secret; environment only |
| `KNOWLEDGEBASE_AI_ENABLED` | `false` | Explicitly enable OpenAI drafting |
| `KNOWLEDGEBASE_AI_MODEL` | empty | Operator-selected OpenAI model |
| `KNOWLEDGEBASE_AI_OPENAI_API_KEY` | empty | Provider credential; environment only |
| `KNOWLEDGEBASE_LIFECYCLE_ENABLED` | `false` | Explicitly enable hardware lifecycle lookups at eol.network |
| `KNOWLEDGEBASE_LIFECYCLE_USER_AGENT` | `lifecycle-lookup/1.0` | How the server names itself to eol.network |
| `KNOWLEDGEBASE_LIFECYCLE_API_KEY` | empty | Optional eol.network key; environment only |

The server reads no other environment variable; checkers only receive what
their definition names in `config.env` or `config.env_from`.

## GitHub sign-in and account approval

GitHub sign-in is optional. To enable it:

1. Register a dedicated **OAuth App** on GitHub.com, not an OIDC client.
   Set its callback to exactly
   `https://kb.example.test/admin/auth/github/callback`, substituting your
   public server URL. Disable callback wildcard matching.
2. Set `KNOWLEDGEBASE_BASE_URL` to that public HTTPS origin, without a path, query or
   fragment. HTTP is accepted only for loopback development. Set
   `KNOWLEDGEBASE_GITHUB_CLIENT_ID` and `KNOWLEDGEBASE_GITHUB_CLIENT_SECRET` in the server's
   environment and restart. Compose passes both through from `.env`; keep
   `.env` private. The secret is not a YAML or settings value.
3. Sign in as an existing admin using the independent bootstrap token.
   Each user signs in with GitHub, then waits on the pending page. In
   **Accounts**, approve the intended role. The user must sign in again;
   approving a request does not turn its pending session into an active one.
   If access changes during sign-in, retry the sign-in.
4. Viewer can read; contributor can also submit changes; reviewer can also
   decide changes; admin can also manage configuration and accounts. `force`
   is a separate grant, including for an admin account. Disable or deny
   unwanted accounts and review access periodically.

The server requests unscoped GitHub identity access and rejects a returned
token carrying broader scopes. GitHub can reuse earlier grants for an OAuth
App, so use a dedicated app; if a user has previously granted it broader
permissions, they may need to revoke that authorization in GitHub before
signing in again. knowledgebase keys accounts by GitHub's numeric user ID, not login
name, email or organization membership. The GitHub token is transient and
is not a knowledgebase API token.

An active account can register a personal API token from its **Account**
page. Generate it locally with a cryptographically secure source, save it
before registration, and select only the required scopes. For example, this
creates a new mode-0600 file without printing the token:

```sh
install -d -m 700 "$HOME/.config/knowledgebase"
python3 -c 'import os,secrets,sys; fd=os.open(sys.argv[1],os.O_WRONLY|os.O_CREAT|os.O_EXCL,0o600); os.write(fd,("kb_"+secrets.token_hex(4)+"_"+secrets.token_urlsafe(32)+"\n").encode()); os.close(fd)' "$HOME/.config/knowledgebase/personal-token"
```

Paste the value from the protected file into the password field on the
account page; it is not shown again by the server. Use the same file with
`knowledgebase server login --token-file "$HOME/.config/knowledgebase/personal-token"`. Personal
tokens never gain scopes their account lacks, and a role reduction takes
effect on the next request. Disabling an account revokes its personal tokens;
re-enabling it does not restore them. The account, personal-token and session
lists have pagination controls for reaching older records.

Service tokens are independent automation principals, including those created
by admins. Disabling an account does **not** revoke service tokens it created.
Keep track of their custodians and revoke them separately. An admin who can
manage accounts, credentials and settings is trusted; four-eyes is not a
defense against a malicious admin creating another principal or changing the
setting.

Enable **Require another reviewer** (`review.four_eyes`) in Settings when a
principal must not approve or force its own change. It is off by default.
Personal tokens share the account's principal. Apply-when-ready is unavailable
while enabled. Admin imports remain a separately audited exception, not
independent review.

Keep a recovery admin service token outside GitHub. The server refuses to
revoke the last independent admin token. During a GitHub outage, new GitHub
sign-ins fail; existing valid sessions and the recovery token still work.
Request logs use route patterns and omit path parameters and queries, but
configure every reverse proxy to omit the query string on
`/admin/auth/github/callback` too: it contains a short-lived OAuth code and
state.

## Optional AI-assisted drafting

Drafting is off by default. It requires a GitHub account web session, an
approved account with `propose`, and an OpenAI model that supports Chat
Completions JSON mode. No local model endpoint is included. To enable it:

1. Review the provider's terms, data retention, pricing and network egress
   policy. Configure the account and review access described above.
2. Set `KNOWLEDGEBASE_AI_ENABLED=1`, `KNOWLEDGEBASE_AI_MODEL` to a supported model ID, and
   `KNOWLEDGEBASE_AI_OPENAI_API_KEY` to the provider credential in the server's
   protected environment. Compose passes these variables through from `.env`;
   protect that file and do not commit it or put credentials in shell history.
   `ai.enabled` and `ai.model` may instead be set in YAML. The credential is
   accepted only from the environment, never from YAML or the settings API.
3. Restart the server. The new-entry editor discloses the provider and model.
   It requires explicit consent before any generation request, and asks again
   if the configured model has changed since the form was opened.

The server sends the prompt, the selected type's generated schema and
relation constraints, and only the excerpts the author enters deliberately.
It does not automatically send entries, scans, hosts or files. The request
goes to `https://api.openai.com/v1/chat/completions`; redirects are not
followed. `store: false` is requested, but this is not a promise of zero
retention: check the provider's current terms and settings. The optional
local scan checks a few secret patterns; it can miss sensitive data, and
generation is allowed without it.

Suggestions fill empty text, number, list, tag and link fields; existing
input and boolean controls are left unchanged. The author verifies claims and
references and submits a normal change. The server stores minimal provenance
(principal, provider, model and time), not prompts or generated responses in
its generation audit. Once submitted, the change itself necessarily contains
the author's chosen entry content. Provider failure never publishes a change.

A 30-minute draft receipt binds the editor to the initiating account session
and reserves the new entry's ID for its assisted submission. Use **Renew
draft receipt** in that same session if it expires; an error or renewal
leaves the editor contents in the form. A receipt cannot move to another
session or account, so a draft whose session has ended can no longer be
submitted. If a submission response is lost, retrying that form from the same
session returns the same change rather than creating another one. After a
rejection or withdrawal, start a new entry: submitting the closed draft again
only shows its existing change. Draft reservations and their minimal metadata
persist in the database and its backups, including after an abandoned draft;
prompts and responses are not stored there.

Assisted changes require an explicit approval or rejection by an approved
reviewer in an account web session; token decisions and force are refused
with 403 `permission`, and apply-when-ready is unavailable. A reviewer who
signs in with a token, including the bootstrap admin token, cannot decide
them, so without GitHub sign-in nobody can; their authors can still withdraw
them. Structural validation always runs and policy checks reflect the
deployment, including a visible warning when they are disabled. An API client
may set `agent_assisted: true` on a new change to add the same restrictions;
`knowledgebase mcp --enable-proposals` marks every proposal this way (see the
[MCP guide](mcp.md)). Manual paste or external assistance cannot be
detected. Admin import remains a separate audited exception.

The server allows two concurrent requests and a per-account token bucket of
four per minute with a burst of two; the bucket resets on restart. A request
has a 40-second deadline, 12 KiB prompt and 32 KiB excerpt limits, a 256 KiB
outbound and response cap, and a 4,096 completion-token limit. These bounds
are not a monetary budget. Request logs and error messages omit prompts,
responses and credentials. A minimal audit record is written before every
provider call, including calls that fail or are cancelled; a successful
generation also records its provenance. The server still displays the user's
input in the editor.

## Optional hardware lifecycle lookups

`knowledgebase lifecycle get` is off by default, because the server sends the models
people ask for to [eol.network](https://eol.network). To turn it on, allow
outbound HTTPS to `eol.network`, set `KNOWLEDGEBASE_LIFECYCLE_ENABLED=1` (or
`lifecycle.enabled` in YAML) and restart. Set `KNOWLEDGEBASE_LIFECYCLE_USER_AGENT` to a
project name and a contact, which eol.network asks for; the default identifies
nobody. No key is needed.

The server caches each answer for seven days, keeps to eol.network's request
limit and does not log what people ask. See the
[lifecycle guide](lifecycle.md) for what is sent, the limits and how far to
trust the dates.

## Network and TLS

Compose publishes the port on `127.0.0.1` only. Keep it there and put a
reverse proxy or the tailnet in front.

Caddy on the same host:

```caddyfile
knowledgebase.example.ts.net {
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
buffer responses indefinitely. A sync batch is one JSON object, at most a few
MiB.

## Live updates

Pages keep a Server-Sent Events stream open at `/admin/live`, and
`knowledgebase sync --watch` keeps one at `/api/v1/live`. Each stream is one long-lived
response; the server sends a heartbeat every 20 seconds, lifts its own
timeouts for it, and closes it on shutdown so clients reconnect at once.

Caddy and `tailscale serve` need no setting: they pass events through and
leave an idle stream open. nginx needs buffering off and a read timeout above
the heartbeat:

```nginx
location ~ ^/(admin|api/v1)/live$ {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Connection "";
    proxy_buffering off;          # the server also sends X-Accel-Buffering: no
    proxy_read_timeout 65s;       # longer than the 20 s heartbeat
}
```

A proxy that buffers or times the stream out does not break the UI: a page
that loses its stream falls back to polling and manual refresh and says so in
the header, and `knowledgebase sync --watch` reconnects with a growing pause and says on
stderr when live updates stop and resume. If a proxy limits concurrent
connections per client, raise it above the number of open browser tabs and
watchers: one browser shares one stream between its tabs, and a user has at
most 16.

## Slim image with external checks

Mount a compatible `prosecheck` at `/usr/local/bin/prosecheck` and its backends where
the seeded checks expect them:

```yaml
services:
  knowledgebase:
    image: ghcr.io/astr4liteex/knowledgebase:0.1.0-slim
    environment:
      KNOWLEDGEBASE_CHECKS_DISABLED: "0"
      PROSECHECK_BACKENDS: /opt/prosecheck/backends
    volumes:
      - /usr/local/bin/prosecheck:/usr/local/bin/prosecheck:ro
      - /var/lib/prosecheck/backends:/opt/prosecheck/backends:ro
```

The entrypoint only sets `KNOWLEDGEBASE_CHECKS_DISABLED=1` when `/usr/local/bin/prosecheck`
is absent, so mounting the binary is enough; the explicit `0` makes the
intent clear. The seeded checks call `prosecheck` from `PATH` and pass
`PROSECHECK_BACKENDS` through `config.env_from`. Run `prosecheck setup` on the host
first, or point `PROSECHECK_BACKENDS` at a directory with one executable per
backend (`betterleaks`, `harper-cli`, `rumdl`, `vale`).

## Backups

The server takes scheduled backups into `/backups` (or the configured
directory), keeps 14 by default, and writes a SHA-256 sidecar. Take one before
every upgrade:

```sh
docker compose exec knowledgebase knowledgebase-server backup now --dir /backups
docker compose exec knowledgebase knowledgebase-server backup verify --dir /backups
```

The backup volume is the only copy on the host. Copy it off-host with the
`backup.after` hook (file only), for example `restic backup "$1"`, or a host
job that reads the volume. See [`backup-restore.md`](backup-restore.md).

## Upgrades

1. Take a backup and verify it.
2. Change `KNOWLEDGEBASE_IMAGE`/`KNOWLEDGEBASE_VERSION` or pull the new image.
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
- The dashboard shows the main database file's size (excluding WAL) and
  pending, ready, blocked and failed changes among the latest 500 changes
  visible to the viewer; non-reviewers see only their own. Admins also see
  backup status, available from `GET /api/v1/backups` with an admin token.
  Public `/api/v1/info` reports compatibility, cursor and capabilities, not
  these operational details. There is no consolidated monitoring API in v0.1.

## Resources

| Resource | Guidance |
| --- | --- |
| CPU | 1–2 cores; check bursts dominate |
| Memory | 256–512 MiB for the server; backends add their own |
| Disk | Database plus at least 2× backups |
| File descriptors | One SQLite writer, a read pool and check subprocesses |

`checks.workers` defaults to 2. Raise it only after measuring prosecheck or Vale
memory use.

## Troubleshooting

| Symptom | Check |
| --- | --- |
| Container exits with `no admin token` | Set `KNOWLEDGEBASE_ADMIN_TOKEN` or run `knowledgebase-server init` on the volume |
| `/readyz` fails | `docker compose logs knowledgebase`; the database may be migrating or damaged |
| Browser login loops | `KNOWLEDGEBASE_BASE_URL` does not match the URL in the browser; HTTPS sets secure cookies |
| `permission denied` on `/data` | The bind mount is not owned by `10001:10001` |
| Slim image has no checks | Expected; mount prosecheck and set `KNOWLEDGEBASE_CHECKS_DISABLED=0` |
| `knowledgebase lifecycle get` exits 3 | Lookups are off, or eol.network cannot be reached or refuses the server; search the log for `lifecycle source failed` |
| Backup hook fails | The hook runs without `KNOWLEDGEBASE_*` variables; pass secrets through its own environment |
