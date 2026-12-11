# knowledgebase glossary

The vocabulary this repository uses in code, docs, records and tests. Words
shared with other tools are in the
[shared glossary](../chainkit/docs/glossary.md). Where a word belongs to
another tool, it is qualified.

## The product

**knowledgebase**:
The one local executable. It reads and writes a local SQLite database and has
no server, account, token or network step.
_Avoid_: knowledge base (that is the stored content), client, server

**Knowledge base**:
The entries, types, keys, changes and history in
`<data.dir>/knowledgebase.sqlite`.
_Avoid_: KNOWLEDGEBASE (in prose), database (that is the implementation)

**Entry**:
One published unit of knowledge: a report finding, a command cheat, a note and
so on. It has an ID, a type, a slug, content, keys, tags and links.
_Avoid_: item, object, record (a record is the wire form of an entry),
document, article, node

**Type**:
A named definition of an entry's schema: its fields, keys, relations,
renderers, emits and check set. Types are data, not code.
_Avoid_: schema (a JSON Schema is a generated description of a type),
category, model, template (a renderer contains templates)

**Field**:
One named value inside a type, with a kind and constraints.
_Avoid_: property, attribute, column

**Content**:
The field values of one entry, as an object keyed by field name.
_Avoid_: body (only a `body` field is a body), payload, data

**Extra**:
A top-level or `content` member whose name starts with `x-`. Extras carry
data the type does not declare and survive records, changes and export/import.
_Avoid_: metadata, extension member (an extension is a command), custom field

**Optional field**:
A type field that is not required. An entry records the optional fields it
uses in the `x-kb-used` extra, so unused fields stay hidden.
_Avoid_: nullable field, unused field

**Used field**:
An optional field the entry explicitly uses. `entry fields` lists used fields;
`--all` includes the unused ones. Required fields are always used.
_Avoid_: present field (a value can be empty), active field

## Identity and linking

**Revision**:
A content hash that identifies one state of an entry, type or key. A change
names the revision it started from.
_Avoid_: version (the product has a version), etag

**Key definition**:
A local name for an external identifier, such as `nessus.plugin_id` or `cve`,
with the input path that extracts it from scanner records, its normalisation
and its pattern.
_Avoid_: key (alone), matcher, correlation rule

**Key value**:
One value an entry carries for a key definition. An entry may have several
values for one key.
_Avoid_: key, tag, identifier

**Slug**:
The human-readable, globally unique and immutable name of an entry, such as
`reflected-xss`.
_Avoid_: name (the title is the name people read), permalink

**Relation**:
A named kind of link a source type allows, such as `related` or `supersedes`.
_Avoid_: edge, association

**Link**:
One stored reference from an entry, under a relation, to another entry's ID.
_Avoid_: reference (a field may hold a reference in future), edge

**Tag**:
A freeform, normalised label on an entry, used for filtering. Tags are not
types.
_Avoid_: category, label, keyword

**Group**:
The display grouping of a type. It has no effect on validation or records.
_Avoid_: category, section, folder

## Output

knowledgebase represents entries, types and changes as records. When writing
records, it emits its own problems as records on stdout and diagnostics on
stderr.

**Renderer**:
A named output format a type defines with a template, such as `markdown`,
`text`, `navi` or `arsenal`.
_Avoid_: formatter, view, template (the template is the implementation)

**Format**:
The name chosen for a renderer, or the built-in `json` output of entry records.
_Avoid_: output type, encoding

**Emit** (projection):
A named transformation of an entry, plus the inputs matched for it, into a
record of another kind. `finding` and `page` are seeded emits.
_Avoid_: export, converter, mapping, transform

## Changes and review

**Change**:
One atomic proposal to add, set or remove entries: a batch of ops with a
message, a diff, checks and a result. Every entry mutation is a change.
_Avoid_: commit, pull request, patch, edit, draft

**Op**:
One add, set or remove inside a change.
_Avoid_: action, operation, mutation

**Base revision**:
The revision of an entry when a change was built from it. A stale base refuses
the change; it is never overwritten.
_Avoid_: etag, parent, old rev

**Published entry**:
An entry an applied change has written. Only published entries are read by
`entry get`, `search`, `render` and `match`.
_Avoid_: live entry, committed entry

**Structural validation**:
The checks that make an entry or change coherent: schema, field constraints,
key format, link targets, relation rules, slug and ID uniqueness, base
revisions. It always runs and no flag skips it.
_Avoid_: schema check (a policy check can also inspect a schema), validation
(alone)

**Policy check**:
A check that judges content and process rather than structure: prose, spelling,
secrets, required tags, custom rules. A required failure blocks apply.
_Avoid_: lint (one kind), quality gate

**Check**:
One configured policy check: builtin or an external command.
_Avoid_: test (a test checks the code), linter, scanner

**Check set**:
An ordered list of checks and stages that a type or the global configuration
uses.
_Avoid_: pipeline (the whole workflow is the pipeline), suite

**Stage**:
One step of a check set. Checks in a stage run together; later stages wait
when the set stops on error.
_Avoid_: phase, step

**Apply**:
`change apply`: validate, run the required checks, then write every op in one
transaction or write nothing.
_Avoid_: approve, publish, merge

**Undo**:
`change undo`, `type undo` and `key undo`: build an inverse change from the
oplog and apply it. Undo is a new change and is itself reversible.
_Avoid_: revert (an entry revert restores an earlier revision), rollback

**Oplog**:
The append-only rows recording each applied op and definition write: actor,
time, action, target, change ID, before/after revision, before/after JSON and
result.
_Avoid_: audit log, journal

**Changelog**:
The list of applied changes, printed by `knowledgebase log`.
_Avoid_: audit log, history (entry history is `knowledgebase entry history`)

**Change rescue**:
`change rescue --from <cache.sqlite>`: read pending drafts out of an old client
cache without changing the cache or the local database.
_Avoid_: import, migration, restore

## Source platform

**Source platform**:
The separate inventory-facing tool that owns source packs, durable facts,
short-lived caches and matching. It answers lifecycle questions through
`sources query`; assetcheck asks it, not knowledgebase.
_Avoid_: lifecycle source, feed (in knowledgebase)

## Operations

**Data directory**:
The directory selected by `--data` or `data.dir`, default
`$XDG_DATA_HOME/knowledgebase`. It holds `knowledgebase.sqlite`, the lock and
the default backup directory.
_Avoid_: data folder, home, store

**One-writer lock**:
The advisory `flock` on `<data.dir>/knowledgebase.lock` that a local write
holds until the command exits. Reads are lockless and see a consistent
snapshot.
_Avoid_: mutex, PID file, server lock

**Backup**:
A SQLite snapshot written with `VACUUM INTO`, checked with
`PRAGMA integrity_check`, hashed into a SHA-256 sidecar and renamed into place.
_Avoid_: dump, export (an export is records, a backup is the database)

**Restore**:
Replacing the live database with a verified snapshot, keeping the previous
file beside it with a `.before-restore-` suffix.
_Avoid_: rollback, revert (a revert is a change), recovery (that is the whole
disaster procedure)

**Export**:
A JSON Lines file of a knowledge base's types, key definitions and published
entries, opened by a `kb-export` header. It is for portability and review, not
a backup.
_Avoid_: dump, backup (a backup is the database), emit (an emit is a projection
of one entry)

**Import**:
Adding an export's types, key definitions and entries to a knowledge base, all
or nothing, in one writer transaction.
_Avoid_: restore (that is a backup), load, sync (there is no sync)

**Setting**:
A value from a built-in default, the settings file
(`$XDG_CONFIG_HOME/knowledgebase/config.yaml`), a `KNOWLEDGEBASE_*`
environment variable or a flag, the later winning. `knowledgebase config`
prints and edits the file as `kb-config` records.
_Avoid_: preference, option, environment (that is one layer)

**Extension**:
A `kb-<name>` executable on `PATH` that knowledgebase runs as
`knowledgebase <name>`.
_Avoid_: plugin (that is report's word), add-on

**Release version**:
The numeric version in `internal/version.Value` and archive names, such as
`0.1.0`. The git tag adds a `v`.
_Avoid_: build number, tag (the tag is `v0.1.0`)

**Completion script**:
The shell script printed by `knowledgebase completion bash|zsh|fish`, which
calls `knowledgebase __complete` on each tab.
_Avoid_: completion, plugin

**Entry picker**:
The interactive `knowledgebase entry pick` UI: the embedded fuzzy finder on a
terminal, with a line menu when the terminal library cannot start. It prints
the selected record, or IDs with `--ids`.
_Avoid_: selector (alone), fzf (the finder is embedded; fzf is not required)

## Change provenance

**Agent-assisted proposal**:
A change whose client explicitly declared agent assistance with the
`agent_assisted` member. The mark is immutable and remains subject to
structural validation and the configured policy checks.
_Avoid_: agent-approved change, generated entry (a proposal alone publishes
nothing)
