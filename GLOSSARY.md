# knowledgebase glossary

The vocabulary this repository uses in code, docs, records and tests. Words
shared with other tools are in the [shared glossary](../chainkit/docs/glossary.md).
Where a word belongs to another tool, it is qualified.

## The product

**knowledgebase**:
The client executable. It queries a server, keeps a cache and submits changes.
_Avoid_: knowledge base (that is the system), client (alone, unless the role is meant)

**knowledgebase-server**:
The server executable: API, admin UI, store, check runner and backups.
_Avoid_: server (alone when the binary is meant), backend

**Knowledge base**:
One knowledgebase-server's stored entries, types, keys and history.
_Avoid_: KNOWLEDGEBASE (in prose), database (that is the implementation)

**Entry**:
One published unit of knowledge: a report finding, a command cheat, a note and so on. It has an ID, a type, a slug, content, keys, tags and links.
_Avoid_: item, object, record (a record is the wire form of an entry), document, article, node

**Type**:
A named definition of an entry's schema: its fields, keys, relations, renderers, emits and check set. Types are data, not code.
_Avoid_: schema (a JSON Schema is a generated description of a type), category, model, template (a renderer contains templates)

**Field**:
One named value inside a type, with a kind and constraints.
_Avoid_: property, attribute, column

**Content**:
The field values of one entry, as an object keyed by field name.
_Avoid_: body (only a `body` field is a body), payload, data

## Identity and linking

In knowledgebase a revision can describe an entry; a client supplies the revision it
read as the base revision for a change.

**Key definition**:
A server-wide name for an external identifier, such as `nessus.plugin_id` or `cve`, with the input path that extracts it from scanner records, its normalisation and its pattern.
_Avoid_: key (alone), matcher, correlation rule

**Key value**:
One value an entry carries for a key definition. An entry may have several values for one key.
_Avoid_: key, tag, identifier

**Slug**:
The human-readable, globally unique and immutable name of an entry, such as `reflected-xss`.
_Avoid_: name (the title is the name people read), permalink

**Relation**:
A named kind of link a source type allows, such as `related` or `supersedes`.
_Avoid_: edge, association

**Link**:
One stored reference from an entry, under a relation, to another entry's ID.
_Avoid_: reference (a field may hold a reference in future), edge

**Tag**:
A freeform, normalised label on an entry, used for filtering. Tags are not types.
_Avoid_: category, label, keyword

**Group**:
The display grouping of a type in the admin UI. It has no effect on validation or records.
_Avoid_: category, section, folder

## Output

knowledgebase represents entries, types and changes as records. When writing records, it
emits its own problems as records on stdout and diagnostics on stderr.

**Renderer**:
A named output format a type defines with a template, such as `markdown`, `text`, `navi` or `arsenal`.
_Avoid_: formatter, view, template (the template is the implementation)

**Format**:
The name chosen for a renderer, or the built-in `json` output of entry records.
_Avoid_: output type, encoding

**Emit** (projection):
A named transformation of an entry, plus the inputs matched for it, into a record of another kind. `finding` and `page` are seeded emits.
_Avoid_: export, converter, mapping, transform

## Changes and review

**Change**:
One atomic proposal to add, set or remove entries: a batch of ops with a message, a diff, checks, a reviewer and a result. Every entry mutation is a change.
_Avoid_: commit, pull request, patch, edit, draft

**Proposal**:
A change submitted by a client token; the word for the client's side of a change.
_Avoid_: request, submission

**Unknown change**:
A local copy of a change the server no longer has. Its diff and reason stay in
the client's cache, it stops overlaying reads, and `knowledgebase change get` prints it
with `status: unknown`.
_Avoid_: lost change, orphan, missing change

**Op**:
One add, set or remove inside a change.
_Avoid_: action, operation, mutation

**Base revision**:
The revision of an entry when a client read it and built a change from it. A stale base refuses the change; it is never overwritten.
_Avoid_: etag, parent, old rev

**Published entry**:
An entry an approved change has applied. Only published entries are in sync.
_Avoid_: live entry, committed entry

**Pending overlay**:
The client-side view of the entries touched by the client's own open changes, shown on top of the published cache and marked pending.
_Avoid_: draft cache, local branch

**Force**:
Applying a change without policy checks passing. Structural validation always runs, the principal needs the `force` scope and the reason is recorded. Policy checks still run afterwards and their problems are attached.
_Avoid_: bypass, override, admin merge

**Structural validation**:
The checks that make an entry or change coherent: schema, field constraints, key format, link targets, relation rules, slug and ID uniqueness, base revisions. Force never skips it.
_Avoid_: schema check (a policy check can also inspect a schema), validation (alone)

**Policy check**:
A check that judges content or process rather than structure: prose, spelling, secrets, required tags, custom rules. Approval requires policy checks to pass unless the change is forced.
_Avoid_: lint (one kind), quality gate

**Check**:
One configured policy check: builtin, external command or HTTP endpoint.
_Avoid_: test (a test checks the code), linter, scanner

**Check set**:
An ordered list of checks and stages that a type or the whole server uses.
_Avoid_: pipeline (the whole review flow is the pipeline), suite

**Stage**:
One step of a check set. Checks in a stage run together; later stages wait when the set stops on error.
_Avoid_: phase, step

**Approval**:
A reviewer's decision that a ready change may apply.
_Avoid_: merge, sign-off

**Apply when ready**:
An approval given by a reviewer when submitting a change from the UI: the server applies the change as soon as its checks make it ready, provided the reviewer still has access and four-eyes permits it. A blocked or failed change still waits for a decision.
_Avoid_: auto-approve, auto-merge

**Rejection**:
An admin's decision that a change will not apply, with a reason. The author may submit a new change.
_Avoid_: close, decline

**Audit log**:
The admin-only history of security and configuration events: tokens, sessions, types, keys, checks, settings, backups, reviews.
_Avoid_: changelog (that is the client-visible history of applied changes)

**Changelog**:
The client-visible list of applied changes, served by `knowledgebase log`.
_Avoid_: audit log, history (entry history is `knowledgebase entry history`)

## Lifecycle lookups

**Lifecycle record**:
What the lifecycle source says about one hardware product: the dates its vendor published for the end of its sale and support, a status worked out from them, and a link to where they come from. A `kb-lifecycle` record. Its `match` is `exact` for the product asked for, or `similar` for another one the source's search found. It is reference data, not an entry: it is never reviewed, synced or exported.
_Avoid_: EOL entry, finding, product (alone)

**Lifecycle source**:
eol.network for hardware or endoflife.date for software and operating systems, each independently enabled by the operator. The vendor's own notice is the authority.
_Avoid_: vendor, provider (that is AI drafting's), feed

**Lifecycle cache**:
The hardware answers and the complete software dataset knowledgebase-server has had from lifecycle sources, kept in its database and shared by every client. Data is fresh for seven days. Older data is served, marked stale, only when the source cannot be asked.
_Avoid_: cache (alone: that is the client's)

**Lifecycle query**:
An opt-in `kb-lifecycle-query` record containing a local correlation ID and only a hardware model or software product identifier and installed version.
_Avoid_: scan record, asset

**Lifecycle answer**:
A `kb-lifecycle-answer` record, correlated locally to one lifecycle query, with a matched, ambiguous, not-found or error outcome. It is reference data, not an entry.
_Avoid_: support verdict, finding

## Client and operations

**Cache**:
The client's local SQLite copy of one server's types, keys and published entries, plus its pending changes. It is always present; sync and read-through fill it, and the first write binds it to the server's URL. `knowledgebase cache verify` prints it as a `kb-cache` record.
_Avoid_: mirror, replica, offline database

**Read-through**:
An online read writing what the server answered into the cache, best-effort, so the same read works later with `--offline`. It never moves the sync cursor.
_Avoid_: write-back, caching (alone), prefetch

**Tombstone**:
What stays of a deleted entry: its ID, slug and deletion sequence, kept by the server for sync and history and by the cache so a stale read cannot bring the entry back.
_Avoid_: deleted row, soft delete

**Sync cursor**:
The opaque position in the server's change sequence up to which the cache is current.
_Avoid_: sequence number, watermark

**Live invalidation**:
A signal on a live stream that prompts a client to read authoritative state
again after it may have changed. It carries no entry content and is not a
source of truth.
_Avoid_: sync event (sync uses its own cursor), change record

**Live stream**:
The bounded Server-Sent Events connection that carries live invalidations: one
per browser, shared between its tabs, or one per `knowledgebase sync --watch`.
_Avoid_: event log (it is not durable), subscription (a notification is not one)

**Match**:
`knowledgebase match`'s job: extract a key from a stream of records or values, group them, look up entries by that key and emit the chosen projection.
_Avoid_: lookup (one exact query), correlate (the general idea)

**Token**:
A bearer credential for the API, with a name, a role and scopes. A service token is an independent principal; a personal token acts for an account and is bounded by its current grants. The server stores only a hash.
_Avoid_: password, API key, secret (a secret is content the secrets check finds)

**Proxy cookie**:
An optional Cookie request-header credential that knowledgebase sends to an authenticating
proxy, such as Pangolin, in addition to its knowledgebase token. It is not a knowledgebase session
or a substitute for the token.
_Avoid_: knowledgebase token, admin UI session

**Scope**:
A permission a principal or token carries: `read`, `propose`, `review`, `admin`, `force`.
_Avoid_: role (a role bundles scopes), permission (the general idea)

**Client**:
A token with read and propose scopes, or the person or program using one.
_Avoid_: consumer

**Admin**:
A principal with the `admin` scope, or the person using it. An account's `force` grant is separate from its admin role.
_Avoid_: operator, root

**Account**:
A person identified by a verified GitHub identity. Only an admin-approved, active account may use the knowledge base; its role controls access. Service tokens are not accounts.
_Avoid_: token, tenant

**Principal**:
The account or service-token identity on whose authority an action is performed.
_Avoid_: credential (a credential authenticates a principal)

**Backup**:
A SQLite snapshot written with `VACUUM INTO`, verified with `PRAGMA integrity_check`, hashed into a SHA-256 sidecar and kept under a retention policy.
_Avoid_: dump, export (an export is records, a backup is the database)

**Pre-migration backup**:
The backup knowledgebase-server takes before a schema migration changes an existing database. Retention never deletes it.
_Avoid_: upgrade backup, snapshot (alone)

**Restore**:
Putting a backup in place as a data directory's database with `knowledgebase-server restore`, while no server runs.
_Avoid_: rollback, revert (a revert is a change), recovery (that is the whole disaster procedure)

**Export**:
A JSON Lines file of a knowledge base's types, key definitions and published entries, opened by a `kb-export` header. It is for portability and review, not a backup.
_Avoid_: dump, backup (a backup is the database), emit (an emit is a projection of one entry)

**Import**:
Adding an export's types, key definitions and entries to a knowledge base, all or nothing, as changes approved by the importing admin.
_Avoid_: restore (that is a backup), load, sync (sync fills a client cache)

**Application setting**:
A setting stored in the database and edited in the admin UI, such as the backup schedule or a check default. It lies over the configuration file's value.
_Avoid_: preference, option, config (alone)

**Process setting**:
A setting from the configuration file, the environment or a flag, such as the listen address. It is read at start and read-only in the admin UI.
_Avoid_: config (alone), environment (that is one layer)

**Client setting**:
A setting of knowledgebase, the client, such as the server URL or the cache path: a built-in default, a value from the settings file (`$XDG_CONFIG_HOME/knowledgebase/config.yaml`) or `--config`, a `KNOWLEDGEBASE_*` variable or a flag, the later winning. `knowledgebase config` prints and edits them as `kb-config` records. A token is never one.
_Avoid_: config (alone), preference, option, process setting (that is knowledgebase-server's)

**Data directory lock**:
The lock `knowledgebase-server serve` holds on `knowledgebase.lock` in its data directory. It keeps a second server and the offline writers (`init`, `restore`, `import`) away, and serialises migrations.
_Avoid_: PID file, mutex

**Extension**:
A `kb-<name>` executable on `PATH` that the client runs as `knowledgebase <name>`.
_Avoid_: plugin (that is report's word), add-on

**Slim image**:
The container built with `WITH_CHECKS=0`. It has no prosecheck or backends and starts with policy checks disabled.
_Avoid_: minimal image, lite image

**Checks-disabled deployment**:
A server with `checks.disabled` set, through the file or `KNOWLEDGEBASE_CHECKS_DISABLED`. Structural validation still runs; each change records one skipped check and goes ready.
_Avoid_: checks off (ambiguous between a deployment and one disabled check), unchecked mode

**Release version**:
The numeric version in `internal/version.Value`, archive names and image tags, such as `0.1.0`. The git tag adds a `v`.
_Avoid_: build number, tag (the tag is `v0.1.0`)

**Completion script**:
The shell script printed by `knowledgebase completion bash|zsh|fish`, which calls `knowledgebase __complete` on each tab.
_Avoid_: completion, plugin

**Entry picker**:
The interactive `knowledgebase entry pick` menu, which chooses one entry from the server
or the cache and prints its record or emit.
_Avoid_: selector (alone), fzf (the picker has no fzf dependency)

**Widget**:
A titled panel of the admin UI: an upper-case title, with an optional count, link or tabs, above a bordered box, as on a Glance dashboard. Pages are columns of widgets.
_Avoid_: card, box, panel (in prose about the admin UI)

## Collaboration terms

**AI-assisted proposal**:
A change marked through knowledgebase's generation feature or a client's declaration of agent assistance. Generated content is untrusted and remains subject to structural validation and the deployment's configured policy checks.
_Avoid_: AI-approved change, generated entry (generation alone publishes nothing)

**Draft receipt**:
A short-lived server-issued proof binding kb-generated assistance to its originating account session and new-entry editor. The server retains minimal provenance and requires the receipt when the associated change is submitted.
_Avoid_: approval, API token

**MCP server**:
`knowledgebase mcp`: a local process an MCP client starts, which offers knowledgebase's tools over stdin and stdout using the configured server and token. It is read-only unless started with `--enable-proposals`, and then submits only AI-assisted proposals. It holds no data and no authority of its own.
_Avoid_: MCP endpoint, hosted MCP (a network endpoint is later, separate work), agent (the client and its model are the agent)

**Tool** (MCP tool):
One named operation an MCP server offers a client, with an input schema and an output schema, such as `search_entries` or `propose_new_entry`.
_Avoid_: command (a `knowledgebase` command line), check

The following collaboration terms describe planned work:

**Wanted entry**:
An explicitly submitted, minimal key definition and key value that had no matching published entry when reported, recorded for a team to consider creating.
_Avoid_: scanner result, finding, missing entry (which may simply be a lookup result)

**Saved view**:
An account-owned set of entry filters and sort settings that can be reopened; it is not an entry or a published search result.
_Avoid_: saved entry, shared view

**Notification**:
An account-specific notice of an event relevant to that account, stored separately from the audit log and live invalidations.
_Avoid_: audit record, event stream
