# 17 — Non-goals and roadmap

This page describes the original baseline. The owner has since requested
several additions, including GitHub-approved accounts and live updates before
the first release. Their design and delivery order are in
[19 — Collaboration and assistance](19-collaboration-and-assistance.md) and
[the build plan](../.build/README.md). GitHub-approved accounts are
implemented (step 15) and the rows below reflect them; until the other
additions are implemented, the baseline below continues to describe current
behaviour.

## v1 non-goals

| Not in v1 | Why |
| --- | --- |
| Teams, generic OIDC, local passwords | v1 has GitHub-approved accounts (ADR 0014) and token scopes. Organisation mapping and other identity providers are out of scope. |
| Force limited by tag or type | `force` is a token scope or an explicit per-account grant; it applies to any change. |
| Attachments and binary blobs | v1 is text. Report screenshots belong to report, not to a finding template. |
| Postgres, HA, multiple replicas | One admin, one writer. SQLite is enough; the store interface keeps the door open. |
| Serverless/local-only mode | The server owns review, checks, history and backup. A local-only mode would duplicate it. |
| Tag rename/merge/descriptions, bulk tag edit | Freeform tags and type groups cover v1. |
| Amending a pending proposal | Approve/reject only; a follow-up change fixes content. |
| Arbitrary scripts as renderers/emits | Templates are sandboxed; checks are the code extension point. |
| Windows/macOS official support | Linux static binaries and a Linux container, like the sibling tools. |
| Public unauthenticated reads | Every API call needs a token. |
| Rich-text/WYSIWYG editor | Markdown textarea plus render preview. |
| Client-side checks | Checks run on the server so publication is enforceable. |
| Entry slug or type renames | Immutable in v1; a rename/alias design is needed. |
| Webhooks/notifications on apply | Polling and the changelog suffice. |
| S3/remote backup targets | A post-backup hook copies with restic/rclone/age. |
| Full history pruning | Text history is small; keep it. |
| i18n/localisation | English UI and messages. |
| Content importers for navi/Arsenal/Nessus | Converters are extensions or scripts emitting `kb-entry`; the core is format-agnostic. |

## v1.1 candidates

Ordered roughly by value and cost:

1. **Tag management**: descriptions, rename, merge, aliases and bulk tag
   edits, with an atomic change that updates entries.
2. **Proposal amendment**: an admin edits a pending change and re-runs checks,
   with clear authorship semantics (in place or a superseding change).
3. **Entry slug aliases**: rename a slug with redirects and preserved links.
4. **Attachments**: a blob store with content types, size limits, checksum,
   backup inclusion and a link from findings; needs a real design.
5. **Teams and other identity providers**: teams and visibility rules on
   top of GitHub-approved accounts; generic OIDC only with a new ADR. Tokens
   stay for automation.
6. **Webhooks**: POST a signed event on apply/reject/backup; retries and a
   dead-letter view.
7. **Importers**: `kb-navi`, `kb-arsenal` extensions and a `kb-nessie` helper
   for grouped items; keep them out of the core.
8. **Postgres store**: when one instance or SQLite concurrency is the
   bottleneck; a new ADR and a store implementation.
9. **S3/Litestream backups**: continuous replication and point-in-time
   restore, with credentials from the environment.
10. **Richer search**: field filters, facets, saved queries.
11. **Markdown editor upgrades**: toolbar, keyboard shortcuts, side-by-side
    scroll; still no WYSIWYG.
12. **Check improvements**: file/line mapping to fields, parallel change
    budgets, check-level caching.
13. **Multi-server profiles** in the client: named `server` profiles with
    separate caches.
14. **Report package export**: a bundle of entries for an air-gapped server.

## Won't do

- Parse Nessus/nuclei/nmap in knowledgebase. Scanner tools own their formats.
- Assemble, validate or render reports. report does that.
- Store credentials, private keys or client engagement data.
- Execute arbitrary renderer code in a client or server template.
- Become a general wiki/CMS with comments, likes or page hierarchies.
- Multi-tenant hosting with per-tenant isolation in v1.

## Triggers for revisiting

| If… | Then consider… |
| --- | --- |
| More than one server instance is needed | Postgres store ADR; split the check worker. |
| A type needs nested objects or attachments | Type-system v2 and blob storage design. |
| Clients need to share pending proposals | Accounts/teams and proposal visibility rules. |
| Checks take minutes | Dedicated worker, queue, progress streaming. |
| The cache grows beyond a device's comfort | `cache prune`, revision retention, attachments excluded. |
| Admins spend more time merging than reviewing | Proposal amendment and rebase. |
| Off-host backup is a manual cron | Litestream/S3 with restore drills. |
