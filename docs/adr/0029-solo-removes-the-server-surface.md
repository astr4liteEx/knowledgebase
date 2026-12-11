# 0029 — The default product has no server, auth, cache or admin UI

Status: accepted (2026-12-11)

## Context

Decision K1 held the admin UI until the CLI could author types, keys, extras
and emits; step 02.2 supplied that CLI. K3 requires old auth/admin tables to
stay dormant rather than being dropped. K7 schedules the final command-name
confirmation for 02.11.

## Decision

`knowledgebase` is the only default binary. It reads and writes
`<data.dir>/knowledgebase.sqlite` directly and keeps the one-writer lock.
Accounts, sessions, tokens, OAuth, roles, the HTTP API, the admin UI,
live/SSE, the healthcheck and the `server` command tree are removed from the
default product. `sync`, `cache` and client `--offline` are removed with the
client cache; local reads are offline by construction.

Old auth/account/session/token/OAuth/role/cache tables are left in an existing
database, unread and undropped, so audit evidence survives (K3). Lifecycle
cache/reference tables are removed by step 02.7's migration 0010 because
lifecycle belongs to the source platform. No stored entry is deleted. The
migration is one-way and documented in `docs/solo-migration.md`.

Entry writes stage a local change, checks run locally, and step 02.6 replaced
peer approval with `change validate`, `change check`, `change diff`,
`change apply` and `change undo`. Step 02.7 removes the remaining
lifecycle/provider/cache code and docs; step 02.5 owns container and archive
packaging.

## Consequences

- A solo machine needs no network service, token or browser.
- An old database opens as-is; old tables are dormant history.
- Pending drafts that lived only in `cache.sqlite` are not rescued by this
  step (K2 is 02.4); export them with the old client if needed.
- Compose and the two-binary release remain until 02.5.

## Update (step 02.7)

Step 02.7 finishes the lifecycle and network removal that 02.3 left dormant.
The `kb-lifecycle`, `kb-lifecycle-query` and `kb-lifecycle-answer` kinds and
their schemas are gone, along with the `internal/lifecycle` providers, product
aliases, dataset/answer caches, seed aliases and lifecycle tables. Migration
0010 drops `lifecycle_answers`, `lifecycle_dataset` and `lifecycle_aliases`
only; entries, definitions, changes and audit rows are untouched. The HTTP
check kind is also removed, so the binary makes no network request. Lifecycle
facts are now the source platform's; assetcheck asks `sources query` instead
of knowledgebase. ADRs 0024 and 0027 (lifecycle dataset and product aliases)
are superseded by this update and removed.

## Update (step 02.5)

The container packaging is gone: no Dockerfile, compose file, compose release
file, entrypoint, `.env.example`, container smoke script, image build or
`--images` release path remains. The archive carries one local `knowledgebase`
binary, its optional `knowledgebase-stats` extension, `schema/`, `seed/`, the
report-tui chain and `install.sh`. The source and archive installers install
that one binary; `--client-only` and `--server-only` are removed.
