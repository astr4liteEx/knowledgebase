# 07 — Review pipeline

Every entry mutation is a **change**. This document defines its shape, its
states, how checks run, how an admin decides, what force does, and how apply,
history and revert work.

Configuration writes — types, key definitions, check definitions/sets,
settings, tokens, backups — are admin-only and audited, but they are not
changes and do not enter the review queue. See
[04 — Type system](04-type-system.md) and [08 — Checks](08-checks.md).

## Anatomy

```json
{
  "kind": "kb-change",
  "schema_version": 1,
  "id": "chg_01j...",
  "author": {"id": "tok_...", "name": "laptop"},
  "message": "Fix the remediation wording",
  "status": "checking",
  "ops": [
    {
      "op": "set",
      "entry_id": "kb_01j...",
      "base_rev": "sha256:...",
      "before": {"kind": "kb-entry", "...": "..."},
      "after":  {"kind": "kb-entry", "...": "..."}
    }
  ],
  "checks": [{"name": "prose", "stage": 1, "status": "running"}],
  "created_at": "2026-11-28T12:00:00Z",
  "updated_at": "2026-11-28T12:00:02Z"
}
```

### Ops

- `add`: the entry does not exist; `after` has a client-generated ID.
- `set`: the entry exists at `base_rev`; `after` is the complete new entry.
- `remove`: the entry exists at `base_rev`; `before` is the complete entry.
  Incoming links must already be removed (see cleanup).

Full before/after snapshots make the diff, checks and revert independent of
the client. The server does not accept JSON Patch: a patch can hide an
unintended change and complicates offline edits.

A change is limited to 500 ops and 16 MiB. All ops apply atomically, in order.
A change cannot both add and remove the same entry; a set may follow an add
only if it is the same final entry (the server normalises to one add).

### Base revisions

`base_rev` is required for `set` and `remove`. It is the revision the author
read. The server checks it at creation and again at apply:

- mismatch at creation → 409 with a `rev` problem; nothing stored;
- mismatch at apply → the change becomes `stale`; nothing applied; the author
  syncs and resubmits.

There is no automatic rebase in v1. Merging two edits to prose is a decision
for the author, not a machine.

### Idempotency

The client supplies the change ID (`chg_` + ULID). `POST /changes` with an ID
the same author already used returns the existing change, not a duplicate.
This makes a retry after a network failure safe. A different author cannot
reuse the ID; the server refuses it.

## States

```text
                submit
                  │
                  ▼
               pending ──► checking ──► ready ──► approved ──► applied
                  │            │           │
                  │            ├──► blocked ──► rejected
                  │            └──► failed
                  │
                  ├──► withdrawn (author, before a decision)
                  └──► forced (force scope + reason)
                             │
                             ▼
                          applied
                             │
                             └──► policy checks finish and attach
```

| Status | Meaning | Who acts |
| --- | --- | --- |
| `pending` | Stored, structurally valid, queued. | worker |
| `checking` | Policy checks running. | worker |
| `ready` | Required policy checks passed. | admin |
| `blocked` | A required policy check failed. | author edits/withdraws, or admin rejects/forces |
| `failed` | Check infrastructure failed (missing checker, timeout). | admin fixes config and rechecks, or rejects |
| `approved` | Admin approved; commit pending. | server |
| `rejected` | Admin declined, with a reason. | author may resubmit |
| `withdrawn` | Author stopped before a decision. | — |
| `stale` | A base revision moved at apply. | author resyncs and resubmits |
| `applied` | Committed; entries published. | — |

A change that is `blocked` or `failed` cannot be approved without `force`. A
`rejected` or `withdrawn` change is final. A forced change goes from its
current state directly to `applied`; its policy checks run afterwards (see
below).

When `review.four_eyes` is enabled, the reviewer must be a different
principal from the author. An account and all of its personal tokens share
one principal; service tokens are independent principals. The setting is off
by default. Apply-when-ready is unavailable while it is enabled. A deferred
approval is cancelled if the reviewer loses review permission, its token is
revoked, or the setting requires another reviewer before apply; the change
remains ready for a fresh decision. The existing admin import is an audited
exception, not independent review.

### Assisted changes

An AI-assisted proposal records `assistance`: either a client's `agent`
declaration or `provider` provenance from knowledgebase's drafting action. A provider
receipt binds the new-entry editor and principal to an account session.
Assistance is immutable once stored, including on idempotent retries.
Approval or rejection requires an explicit decision by an approved account
web session with `review`; the store rechecks that session and its grant in
the decision transaction. API and token-session decisions, force and
apply-when-ready are unavailable. Four-eyes, when enabled, also applies.
Structural validation and configured policy checks remain unchanged.
Manually pasted or externally generated material cannot be detected, and
the privileged import path remains a separate audited exception.

## Structural validation

The server runs structural validation at three points: on creation, before
the policy checks, and immediately before the commit. It is built in and
cannot be disabled.

It checks:

- each `after` entry validates against its type (fields, required, kinds,
  constraints, tags, limits);
- every key name is registered and allowed by the type; every value matches
  its normalisation and pattern;
- every link names a relation the source type declares, targets a live entry
  in the resulting state, allows the target type, and respects cardinality;
- slugs and IDs are unique in the resulting state;
- a removed entry has no incoming links in the resulting state;
- every base revision matches the current entry;
- the change limits are respected.

A structural failure is a `problem` with rule `schema`, `key`, `link`, `slug`,
`rev`, `limit` or `input`. The change is refused with those problems and
nothing to review. Only policy failures produce a stored `blocked` change.

## Policy checks

Policy checks are configured by admins in check sets and stages
([08 — Checks](08-checks.md)). The worker:

1. Moves the change to `checking` and persists a check run for every check.
2. Runs stages in order. Checks in a stage run in parallel, with a per-check
   timeout (default 2 minutes) and a per-change cap (default 10 minutes).
3. Stops later stages when the set's `stop_on_error` is true and a stage has
   an error; otherwise runs all.
4. Records `problems` (report schema), exit code, a truncated stdout/stderr log,
   start/finish times.
5. Sets the change to `ready` when no required check has an error-level
   problem (warnings pass unless the set is `strict`), else `blocked`.
6. On a missing checker, timeout or exit 3, marks the run `failed` and the
   change `failed`.

Checks are advisory in content but authoritative as gates: a failing required
check blocks approval. A check can be marked optional; its problems are shown
but do not block. The type's check set is resolved at run time; if it is
missing, the change is `failed` with a configuration problem.

### Rechecks

An admin can re-run checks for a change (`knowledgebase change recheck` or the UI
button). This is useful after fixing a checker or adding a missing binary.
Rechecks replace the previous runs of the same checks and recompute the
status. A change whose type changed since submission revalidates against the
new type first.

### Restart recovery

Check jobs are rows, not only in-memory work. On start the server marks
`running` runs as `interrupted`, re-queues changes in `pending`/`checking` and
runs them again. A forced change whose post-apply checks were interrupted is
marked `failed-after-force`; the problems are not silently lost.

## Review

An admin with `review` scope sees `ready` and `blocked` changes in the review
queue. The detail page shows:

- the author and message;
- the diff per entry and field, with Markdown previews;
- the structural result;
- every check run, its problems, logs and timings;
- the decision buttons.

### Approve

Allowed when the change is `ready`, or when the only failures are warnings
and the check set is not strict. Approval records the reviewer, note and time,
sets `approved`, and immediately (or in the next commit tick) applies the
change.

### Reject

Requires a reason. Sets `rejected`; nothing is written. The author sees the
reason in `knowledgebase change get` and may submit a new change. Rejected changes stay
in the audit/changelog for traceability.

### Withdraw

The author may withdraw a `pending`, `checking` or `blocked` change before a
decision. The worker stops when it can; late check results are ignored.

## Force

Force is an admin-only escape hatch in v1 (`force` scope) with a mandatory
reason. It does **not** bypass structural validation. It applies the change
after the structural check, and policy checks run afterwards so their
problems are visible and audited.

Flow:

1. The admin submits `force` with a reason from the UI or CLI.
2. The server re-runs structural validation. A failure refuses the force.
3. The change is applied in one transaction. It is marked `forced`, with the
   reviewer, reason and time.
4. Policy check runs are created with status `queued-after-force`; the worker
   runs them against the applied snapshot and attaches problems when done.
5. The UI shows a red "forced" badge, the reason, and any problems found
   afterwards. The audit log records the force and a link to the change.
6. The admin can revert the change through a normal revert change.

Secrets are policy checks, so a forced change can publish content the secrets
check flags. This is a deliberate, documented risk (ADR 0007). The force
dialog must say so, show any already-known problems, and require the reason.

## Apply

Applying is one SQLite `BEGIN IMMEDIATE` transaction:

1. Re-read the current entries and verify every base revision and structural
   invariant against the live state.
2. Allocate one sync sequence number.
3. For each op in order:
   - `add`/`set`: upsert the entry, compute its `rev`, write the version row,
     update key/tag/link indexes and FTS, set `updated_seq`;
   - `remove`: mark the row deleted, write a tombstone version, remove it from
     indexes/FTS, set `deleted_seq`, and verify no incoming links remain.
4. Write a changelog row and an audit row.
5. Set the change `applied`, its result sequence, timestamps.
6. Commit.

If any step fails, the transaction rolls back; the change is marked `stale`
(for a revision conflict) or `failed` (for an infrastructure error), and
nothing is published.

## Imports

An import (`knowledgebase-server import`, `POST /api/v1/import`, the admin UI) is an
admin operation, like a type import, and does not enter the review queue. Its
entries still go through changes: add ops in changes of at most 500, applied
in one transaction, each with the importing admin as author and reviewer and
an `x-kb-import` member naming the import. Structural validation runs on
every change against the import's final state; policy checks do not run,
because the records come from an admin and usually from another knowledgebase-server
whose checks passed. A conflict or an invalid record refuses the whole import.
See [13 — Operations](13-operations.md) and ADR 0003.

## History, revert and cleanup

### Entry history

Every applied revision is stored. `knowledgebase entry history <id>` lists revisions with
their change, author, time and a summary. The admin UI shows the diff between
any two revisions.

### Revert

A revert is a new change whose ops set each entry back to a chosen revision.
It is authored by the admin, has a message "Revert <change>", is checked and
reviewed like any other change, and can be forced only under the same rules.
Reverting does not rewrite history.

A revert of a change that removed an entry re-adds it, including its outgoing
links. Links from other entries that were removed in the original cleanup are
not automatically restored; the revert change includes those ops when the
admin chooses "revert this change" in the UI, because the change snapshots
every op. If only one entry is reverted, links are not restored; the UI warns.

### Removing a referenced entry

Removing an entry that other entries link to is refused with a `links`
problem listing the referrers. `--cleanup` (or the UI's "remove links too")
adds the link removals to the same change, so the whole operation is atomic
and revertible. `--force` does not bypass this; structural validation always
runs.

`GET /api/v1/entries/{id}?incoming=1` returns each referrer with its current
revision and the relation. The client uses that to build the `set` ops that
remove the incoming links, so `--dry-run` can show the whole cleanup diff
without guessing. The server still verifies the resulting state at apply.

### Slug/type changes

Slugs and type names are immutable in v1. A retitle does not rename a slug.
This avoids redirects and broken links. Renaming is a v1.1 design.

## Diffs

The server computes a deterministic diff from the before/after snapshots:

- top-level members (`title`, `summary`, `tags`, `keys`, `links`) with
  list-aware changes;
- content fields one by one, with a line diff for Markdown/text values;
- added and removed entries with their full record;
- link and key additions/removals separately, so a relation change is legible.

The change record carries a structured diff; the API also returns a rendered
unified diff for terminals and the UI. The client can print both. `knowledgebase entry
set --dry-run` computes the same diff locally for the preview.

## Audit and changelog

- **Changelog**: applied changes, visible to clients with `knowledgebase log`. Each row
  has sequence, time, author, action, entry ID/slug/title and message.
- **Audit**: admin-only security/configuration events, including reviews,
  force reasons, token and session events, type/key/check/settings changes,
  backups and restores. The change's own record is linked.

Both are append-only. Deleting a change is not supported; revert is.

## Limits and retention

| Thing | Value |
| --- | --- |
| Ops per change | 500 |
| Change body | 16 MiB |
| Message | 2,000 chars |
| Check timeout | 120 s default, per check |
| Change check budget | 10 min default |
| Stored check log | 4 MiB per stream, truncated with a marker |
| Change retention | indefinite (small text; prune is a future tool) |
| Entry revisions | indefinite |

## Testing

- Every transition in the state machine, including illegal ones.
- A stale change at creation and at apply; nothing written.
- A structural failure on each rule; force still refused.
- A required check failing, warning-only, optional, missing, timeout, exit 3.
- Approval with warnings, strict set, rejection reason required.
- Force: scope missing, reason missing, structural failure, policy failure
  after apply, audit rows.
- Idempotent resubmission by change ID; ID reuse by another author.
- Apply atomicity: inject a failure mid-op and verify no partial state.
- Revert of add/set/remove and of a cleanup change.
- Remove referenced entry refused; `--cleanup` removes links atomically.
- Restart while checking; re-queue; no lost forced check results.
