# knowledgebase design (historical)

> **Historical: pre-rehaul client/server product.** This directory records the
> design of the old server, client cache, admin UI and lifecycle work. Those
> products are removed from the default binary (ADR 0029). The current product
> is one local binary, one SQLite database and the local CLI workflow described
> in [`README.md`](../README.md) and ADRs 0028–0031. Do not treat this directory
> as current behaviour or a current work plan.

Status: **historical** (design locked 2026-11-28; rehauled 2026-12-11). The
implementation order and acceptance criteria in [`.build/`](../.build/README.md)
are historical too; the hard-to-reverse choices are recorded as short ADRs in
[`docs/adr/`](../docs/adr/).

The original documents described the then-implemented server baseline,
including GitHub accounts and live updates. Those features, the planned
collaboration additions and the old build order are historical. The solo
rehaul replaced them; this directory is not updated as current design.

A change to current behaviour needs a new or amended ADR in `docs/adr/`, not an
edit here.

## Historical decision register (pre-rehaul)

| Area | Decision |
| --- | --- |
| Language | One Go 1.27 module; `knowledgebase` and `knowledgebase-server` share domain, render and API packages. [ADR 0001](../docs/adr/0001-go-client-and-server.md) |
| Solo core | One module and one binary, one local `data.dir/knowledgebase.sqlite`, local config, one writer. The CLI authors types, keys, extras and emits before the admin UI is removed; the server, auth, cache and admin UI are transitional until later steps. [ADR 0028](../docs/adr/0028-solo-core-shape.md) |
| Store | SQLite, WAL, one writer held by a data directory lock, embedded migrations after a pre-migration backup, `VACUUM INTO` backups. [ADR 0006](../docs/adr/0006-sqlite.md) |
| Data model | Entries are typed by declarative, admin-editable types with fields, keys, links, renderers and emits. [ADR 0002](../docs/adr/0002-typed-entries.md) |
| Key values | An entry may carry up to 10,000 values per key definition, including Nessus plugin IDs. [ADR 0020](../docs/adr/0020-key-value-limit.md) |
| Writes | Every entry mutation is an atomic change; types, keys, checks and settings are audited admin configuration writes. An import applies its entries as changes of at most 500 ops in one transaction, without policy checks. [ADR 0003](../docs/adr/0003-entry-writes-are-changes.md) |
| Settings | Application settings (backup schedule, check defaults) live in the database over the configuration file; process settings come from the file, environment and flags. The UI and API name each value's source. |
| Monitoring | Public `/api/v1/info` reports compatibility and capabilities, not operational counts or backup details; use the authenticated dashboard and existing admin endpoints. [ADR 0019](../docs/adr/0019-public-info-and-monitoring.md) |
| Review | A reviewer approves or rejects a change; optional four-eyes forbids self-review. No in-place amendment in v1. |
| Force | Force requires the `force` scope and a reason; it skips policy checks, never structural validation. Policy checks still run after apply and their problems are attached. [ADR 0007](../docs/adr/0007-force-never-bypasses-structure.md) |
| Checks | Structural validation is built in; policy checks are staged builtin, command and HTTP checks, configured per type. prosecheck is the first command preset. [ADR 0004](../docs/adr/0004-checks-are-staged-and-external.md) |
| Admin UI | Server-rendered Go templates plus vendored htmx; no SPA or Node toolchain. [ADR 0005](../docs/adr/0005-admin-ui-is-server-rendered.md) It looks like Glance: vendored JetBrains Mono, dark by default with a light toggle, titled widgets in columns; the CSS is knowledgebase's own. [ADR 0013](../docs/adr/0013-admin-ui-follows-glance-look.md) |
| Templates | Renderers and emits are sandboxed Go templates; custom code lives in checks. [ADR 0009](../docs/adr/0009-templates-not-code.md) |
| Client cache | Always-on SQLite cache, online reads by default, explicit `knowledgebase sync`, local pending overlay. [ADR 0008](../docs/adr/0008-client-cache.md) |
| Entry picker | A built-in terminal menu selects one server or cached entry and emits its record; report-tui chains use it. [ADR 0021](../docs/adr/0021-entry-picker-and-report-tui-chains.md) |
| Match problems | `knowledgebase match` passes upstream problems unchanged and exits by its own result. [ADR 0025](../docs/adr/0025-match-passes-upstream-problems.md) |
| Table problems | `knowledgebase table` is a filter and exits by its own result, including on a terminal. [ADR 0026](../docs/adr/0026-table-is-a-filter.md) |
| Proxy cookies | Optional private cookie files supplement bearer authentication and are bound to the server URL at login. [ADR 0022](../docs/adr/0022-proxy-cookie-credentials.md) |
| Lifecycle lookups | Optional independent hardware and software sources, cached for seven days and served as reference records, not entries. Structured queries keep asset correlation IDs in the client, and knowledgebase resolves local product aliases. [ADR 0023](../docs/adr/0023-lifecycle-lookups-through-the-server.md), [ADR 0024](../docs/adr/0024-software-lifecycle-dataset-and-structured-queries.md), [ADR 0027](../docs/adr/0027-product-aliases.md) |
| Identity | Client-generated `kb_<ulid>` IDs; globally unique immutable slugs. [ADR 0010](../docs/adr/0010-identifiers-and-slugs.md) |
| Tags | Freeform normalised tags plus a type `group` for UI. Rename/merge is v1.1. |
| Deployment | One server process/container on a tailnet, bearer-token API and optional GitHub account login, static client binaries. The slim image starts with policy checks deliberately disabled and reports it. [ADR 0011](../docs/adr/0011-slim-image-disables-checks-explicitly.md) |
| Release | Tags are `v0.1.0`; the version in binaries, archives and images is `0.1.0`. [ADR 0012](../docs/adr/0012-release-version-has-no-v-prefix.md) |
| Collaboration | GitHub-approved accounts and live invalidations are implemented; later additions remain planned. [Design](19-collaboration-and-assistance.md); ADRs 0014–0015 are accepted, and ADRs 0017–0018 are proposed. |

Rows that mention the server, admin UI, client cache, sync, tokens, accounts,
lifecycle or containers describe the removed product. ADR 0029 supersedes
them; ADRs 0028, 0030 and 0031 describe the solo core. Use `README.md` and
`GLOSSARY.md` for current behaviour.

## Reading order

1. [01 — Vision and scope](01-vision-and-scope.md): the problem, users, use
   cases and boundaries.
2. [02 — Architecture](02-architecture.md): components, flows, process model
   and failure modes.
3. [03 — Domain model](03-domain-model.md): entries, types, keys, links,
   changes, revisions and invariants.
4. [04 — Type system](04-type-system.md): fields, constraints, type lifecycle
   and examples.
5. [05 — Rendering and projections](05-rendering-and-projections.md): formats,
   templates and emits.
6. [06 — Correlation and matching](06-correlation-and-matching.md): keys,
   grouping and the nessie-to-report pipeline.
7. [07 — Review pipeline](07-review-pipeline.md): change states, checks,
   approval, force and revert.
8. [08 — Checks](08-checks.md): structural validation, checker protocol,
   prosecheck and check sets.
9. [09 — API](09-api.md): endpoints, auth, errors, sync and limits.
10. [10 — CLI](10-cli.md): commands, flags, output, exit codes and extensions.
11. [11 — Client cache and sync](11-client-cache-and-sync.md): cache schema,
    cursor sync, pending overlay and offline.
12. [12 — Admin UI](12-admin-ui.md): pages, interactions and permissions.
13. [13 — Operations](13-operations.md): configuration, container, backups,
    upgrades and disaster recovery.
14. [14 — Security](14-security.md): threat model, tokens, CSRF, sandboxing
    and the force/secrets policy.
15. [15 — Testing and release](15-testing-and-release.md): test layers,
    conformance, CI and releases.
16. [16 — Prototypes](16-prototypes.md): CLI transcripts and UI wireframes.
17. [17 — Non-goals and roadmap](17-non-goals-and-roadmap.md): what v1 does
    not do and what may follow.
18. [18 — Open questions](18-open-questions.md): deliberate deferrals and
    defaults.
19. [19 — Collaboration and assistance](19-collaboration-and-assistance.md):
    planned additions, security boundaries, contracts and release order.

The vocabulary is in [`GLOSSARY.md`](../GLOSSARY.md). If a design document
and the glossary disagree, the glossary wins and the document is fixed.

## Conventions

`knowledgebase` follows the house tool pages:
[chainable-tools](../../../conventions/chainable-tools.md) for records, streams,
problems and exit codes, and
[cli-tools](../../../conventions/cli-tools.md) for the command line, terminal
output, settings, testing, release and docs.

## Status of the implementation

This section described the pre-rehaul server/client build. Its steps and their
delivery order are historical; the server, admin UI, client cache, sync,
lifecycle, AI drafting, MCP and demo are gone. The current solo product is the
local binary and CLI workflow in [`README.md`](../README.md), with the
decisions in ADRs 0028–0031. Current work is tracked by the reviewed plan in
the coordinator repository, not by `.build/`.
