# 01 — Vision and scope

## The problem

Reusable knowledge is scattered across the tools around a penetration test:

- report findings hold report prose, but every report starts by copying and
  re-editing the same findings;
- nessie knows scanner plugin IDs, but not what a finding for a plugin should
  say;
- command cheatsheets live in ad-hoc files for navi or Arsenal;
- an edit to a shared wording or a correlation is a message, not a proposal
  with a diff and a check.

The result is duplicated text, drifted corrections, and no record of who
changed what or whether it was reviewed.

## The product

`knowledgebase` is a central, typed knowledge base with a client/server split:

- **`knowledgebase-server`** owns the entries, types, keys, links, history, review
  pipeline and backups. It serves a JSON API and an admin web UI, and runs
  configured checks.
- **`knowledgebase`** queries the server, keeps a local cache, renders outputs and
  submits additions or edits as proposals. It emits records that chain with
  other tools.

The KNOWLEDGEBASE stores knowledge, not engagement data. A client name, a scan or a
report belongs to the tool that owns it.

## Users

| User | Needs |
| --- | --- |
| **Admin** | Host the server, define types and keys, review proposals, configure checks, back up and restore, audit changes. |
| **Client** | Read entries in a pipeline or by hand, propose fixes and additions, see whether a proposal passed and when it landed, work offline. |
| **Downstream tool** | Consume `kb-entry`, a type-specific emit such as `finding`, or rendered Markdown/text, with stable records and exit codes. |

v1 has two roles, admin and client, expressed as token scopes. It does not
have user accounts, teams or per-user force tags; the scope model leaves room
for them.

## Core use cases

### 1. Scanner output to report findings

A client turns Nessus results into report findings without copying prose:

```sh
set -o pipefail
nessie results --min-severity low scan.nessus \
  | knowledgebase match --key nessus.plugin_id --type report-finding --emit finding \
  | report scope match --drop-out-of-scope \
  | report finding add
```

`knowledgebase match` extracts the plugin ID from each record, groups the records by key,
looks up the entries the key points at, and runs the type's `finding` emit
with the entry and the matched records. The emit builds the finding's
`sections` from the entry's fields and its `targets` from the records' hosts
and ports. report attributes the targets to scope and writes the report.

The brief's shorter form also works:

```sh
nessie results --min-severity low scan.nessus | jq .plugin_id \
  | knowledgebase match --key nessus.plugin_id --type report-finding --emit finding \
  | report finding add
```

It emits the same finding text with no targets, because a bare ID carries no
host. That is a template, not a scan-specific finding; the full-record form
is the documented one.

### 2. Command cheatsheets for navi and Arsenal

A `command` entry holds one command, its description and tags. A selection of
entries renders as a navi cheat file or an Arsenal YAML list:

```sh
knowledgebase render --type command --tag git --format navi > ~/.local/share/navi/cheats/git.cheat
knowledgebase render --type command --format arsenal > arsenal.yml
```

### 3. A reviewed correction

A client fixes wording in a finding template:

```sh
knowledgebase entry set reflected-xss content.remediation "Validate and encode..."
knowledgebase change get            # pending, then checking, then ready
```

An admin reviews the diff and the check results and approves it. The entry is
published, the changelog records it, and every client sees it on the next
sync. If the client's base revision is stale, the server refuses rather than
overwriting someone else's edit.

### 4. A new kind of knowledge

An admin creates a type for, say, cloud misconfiguration templates: fields
for provider, service, severity and prose; keys for a provider check ID;
relations to related entries; a Markdown renderer; an emit to a future record
kind; and a check set. No code is deployed. The type is revalidated against
its entries whenever it changes.

## Design principles

- **One job, one data source.** The KNOWLEDGEBASE stores reusable knowledge. It does not
  parse scans, assemble reports, apply scope, render PDFs or store engagement
  data.
- **Records at the boundaries.** The CLI, API and checks exchange JSON Lines
  and report `problem` records. Other tools can chain without importing knowledgebase.
- **Typed, not fixed.** A new knowledge kind is a type definition, not a
  release. Types are constrained enough that forms, validation, search and
  output work generically.
- **No hidden state.** The server is the source of truth; the cache is
  derived and labelled; no process silently edits the store; no client reads
  another tool's files.
- **Review with evidence.** Every entry change has a diff, checks, an author
  and a decision. Structural validity is never negotiable.
- **Safe defaults, explicit escape hatches.** Online reads are fresh; offline
  is a flag. Checks block publication; force needs a scope, a reason and an
  audit record.
- **Extend without forking.** Custom types, keys, renderers, emits, checks and
  `kb-<name>` extensions cover the likely needs. Arbitrary code is confined
  to checks.

## Success criteria for v1

- A fresh server and client can complete the Nessus-to-report pipeline above
  using hand-written fixtures, with valid report finding records and no client
  data in the repository.
- An admin can create a type, an entry and a check set entirely in the admin
  UI, and a client can see and render them after sync.
- A client can propose a fix, watch it pass or fail checks, see it approved,
  and see the new revision locally.
- A forced change records that policy checks were skipped, why, and any
  problems found afterwards; a structurally invalid change is refused even
  with force.
- A backup taken while the server runs can be restored into an empty data
  directory and produce the same records.
- A client with no network can read its cache and shows pending proposals,
  clearly labelled; a client with an empty cache says what to run.
- `scripts/check.sh` is green from a clean clone, and `docker compose up`
  serves a healthy instance.

## What this is not

See [17 — Non-goals and roadmap](17-non-goals-and-roadmap.md) for the full
list. In one line: knowledgebase is not a report engine, scanner parser, document
manager, secrets store, wiki or multi-tenant SaaS.
