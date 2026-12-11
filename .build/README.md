# Build plan (historical)

> **Historical: pre-rehaul build plan.** The steps below built the server,
> client cache, admin UI and lifecycle product that the solo rehaul removed.
> They are kept as history, not as a current work plan. Current behaviour is in
> [`README.md`](../README.md); current work follows the reviewed plan in the
> coordinator repository. See ADRs 0028–0031.

This was the implementation plan for the pre-rehaul `knowledgebase`. The
design is in [`.design/`](../.design/README.md); the steps here add order,
scope and acceptance criteria. A step was done only when its acceptance
commands passed and the work was committed.

## Status

The statuses below record the pre-rehaul build, not the current solo product.

| # | Step | Depends on | Status |
| --- | --- | --- | --- |
| 01 | [Repository scaffold](01-repo-scaffold.md) | — | **done** |
| 02 | [Domain model and schemas](02-domain-model.md) | 01 | **done** |
| 03 | [Render and emit](03-render-and-emit.md) | 02 | **done** |
| 04 | [Server store](04-server-store.md) | 02 | **done** |
| 05 | [API, auth and server commands](05-api-auth.md) | 03, 04 | **done** |
| 06 | [Change pipeline and checks](06-change-pipeline.md) | 03, 04, 05 | **done** |
| 07 | [Admin UI](07-admin-ui.md) | 06 | **done** |
| 08 | [Backups, export, import and settings](08-backups-and-settings.md) | 06, 07 | **done** |
| 09 | [Client foundation](09-client-foundation.md) | 05 | **done** |
| 10 | [Client reads, sync and cache](10-client-reads-sync.md) | 05, 09 | **done** |
| 11 | [Client writes and pending changes](11-client-writes.md) | 06, 10 | **done** |
| 12 | [Match, render and pipeline integration](12-match-render.md) | 03, 10, 11 | **done** |
| 13 | [Packaging, CI, release and docs](13-packaging-release.md) | 07, 08, 11, 12 | **done** |
| 14 | [Hardening and v0.1 release](14-hardening.md) | 15–16 | **in progress** |
| 15 | [GitHub accounts and access](15-github-accounts.md) | 13 | **done** |
| 16 | [Live updates and sync watch](16-live-updates.md) | 15 | **done** |
| 19 | [Review revisions and word diffs](19-review-revisions.md) | 14, 15 | todo |
| 20 | [Search, saved views and UI preferences](20-search-and-ui.md) | 14, 15, 16 | todo |
| 21 | [Wanted entries](21-wanted-entries.md) | 14, 15 | todo |
| 22 | [Notifications](22-notifications.md) | 14, 15, 16, 19 | todo |

**Execution order is not numerical:** step 14 keeps its existing number and
links, but is the release gate *after* steps 15–16. The recommended order is
15 → 16 → 14 → 19 → 20 → 21 → 22. Steps with satisfied dependencies may be
worked in another order. Steps 19–22 are not prerequisites
for the first release. This is a plan, not a claim that any new feature is
already implemented. See the planned design in
[19 — Collaboration and assistance](../.design/19-collaboration-and-assistance.md).

## Working rules

1. Read the step and its linked design documents before writing code.
2. Claim a step by setting `Status: in-progress` and an `Owner`, and commit
   that alone. Only claim a step whose dependencies are `done`.
3. Keep changes inside the step. If the design is wrong, change the design
   and its ADR first; if the scope is wrong, add an issue under
   `.build/issues/`.
4. Tick the acceptance boxes only after running the commands. A skipped test
   is a failed test unless the step says otherwise.
5. Mark `Status: done`, update the table above, and commit the implementation
   with the step update.
6. Never commit real scans, reports, captures or client content. Fixtures use
   documentation addresses (`192.0.2.0/24`, `198.51.100.0/24`,
   `2001:db8::/32`) and `example.test`.

See [`docs/agents/issue-tracker.md`](../docs/agents/issue-tracker.md) for
claiming, blocking and issue format.

## Delivery shape

- Steps 02–08 build the server and its data path.
- Steps 09–12 build the client against it.
- Step 13 made the original vertical slice shippable.
- Steps 15–16 add the chosen pre-release collaboration features.
- Step 14 proves the expanded release and tags it.
- Steps 19–22 extend review, search and knowledge discovery after that
  release.
- Steps 17, 18, 23 and 24 were removed: AI-assisted drafting, the local and
  hosted MCP surfaces and the advisory model check are not in this plan.

The first vertical slice that matters is: create a type and entry in the UI,
propose a change from the CLI, run a check, approve it, sync, and render it.
Steps 02–12 are ordered so that slice is possible as early as step 12; do not
cut ahead of a dependency for a sample.
