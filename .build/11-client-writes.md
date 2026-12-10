# 11 — Client writes and pending changes

Status: done
Depends on: 06, 10
Owner: agent

## Goal

The client's proposal path: add/set/unset/remove/revert, the pending overlay,
change status and review commands, dry-run, base revisions, force and wait.
No `match`/`render` yet.

## Work

- [x] `entry add`:
  - records from files/stdin or flags (`--type`, `--title`, `--slug`,
    `--summary`, `--tag`, `--key`, `--field`, `--field-file`);
  - generate `kb_`/`chg_` ULIDs; one atomic change for multiple entries;
  - local validation against the cached type; `--dry-run` record + diff.
- [x] `entry set` / `unset`:
  - path grammar (`title`, `summary`, `tags`, `keys.<name>`,
    `content.<field>`, `links.<relation>`); values from args/stdin;
  - `--link`/`--unlink`/`--links`; `--if-rev`;
  - local validation and diff; base rev from the read.
- [x] `entry remove`:
  - TTY confirmation; `--yes` off a TTY; `--cleanup`; `--dry-run`;
    referenced-entry refusal message;
  - `--cleanup` reads `?incoming=1`, builds the link-removal `set` ops with
    each referrer's base rev, and shows them in the dry-run diff.
- [x] `entry revert` (admin).
- [x] Change commands:
  - `change get` (own/review/all, detail, diff, checks, `--wait`);
  - `withdraw`, `recheck`, `approve`, `reject --reason`, `force --reason`;
  - status rendering and terminal detail.
- [x] Pending overlay:
  - store submitted changes in cache; apply add/set/remove overlays to reads
    and `entry get`; mark `status: pending` and `pending_change`;
  - include by default, `--published-only` excludes, warnings name them;
  - status updates on `change get`/`sync`; applied removes overlay, rejected/
    withdrawn/stale keeps the record and removes the view;
  - no rebase in v1; stale message with sync hint.
- [x] Idempotent resubmission by change ID; network failure retry.
- [x] Completion candidates for open change IDs and status filters.
- [x] `--force --reason <text>` on add/set/unset/remove/revert: scope errors,
      missing reason, forced record display.
- [x] Tests:
  - full proposal → checking → ready → approve → sync flow;
  - blocked/rejected/withdrawn/stale/forced;
  - dry-run changes nothing; a write never happens offline;
  - stale base 409 message; two local pending edits;
  - pending overlay visibility and removal;
  - unknown path/field/tag/key/link errors;
  - `--wait` exit codes.
- [x] CLI goldens for change detail, pending table and errors.

## Acceptance

- [x] `knowledgebase entry set` on a real entry creates a change; `knowledgebase change get`
      shows its checks and status; approval publishes it and `sync` removes
      the overlay.
- [x] `knowledgebase entry set --dry-run` prints the record/diff and sends nothing.
- [x] `knowledgebase entry add` with three piped records creates one atomic change.
- [x] A stale edit is refused with a `rev` problem and a sync hint; the
      published entry is unchanged.
- [x] Pending entries appear in `entry get` marked, and disappear after
      rejection or approval.
- [x] `knowledgebase entry remove` asks on a TTY, needs `--yes` otherwise, and refuses a
      referenced entry without `--cleanup`.
- [x] `--force` without the scope or without `--reason` fails; with both, the
      forced change and its reason are visible.
- [x] No write path exists without a change ID and base rev where required.
- [x] `scripts/check.sh` green; goldens stable.

## Notes

- The client sends full before/after snapshots, not patches.
- The pending overlay is a view; never let it change the base revision.
- Do not auto-rebase; a conflict is the author's decision.

### Implementation

- `internal/cache/pending.go` stores the client's own changes and builds the
  overlay. `pending_changes`/`pending_ops` were created in step 10; this step
  fills them. Only open states overlay a read; applied rows are deleted,
  rejected/withdrawn/stale keep their record and reason, and a local open
  change the server no longer has is marked `unknown`. The overlay applies
  ops in updated order, keeps the published `rev`, hides a pending remove and
  filters pending adds through the same `cache.Filter` (and the search text,
  for `--query`). A touched entry the published selection left out is read
  and filtered too, so a pending set that adds a matching tag or key, or
  matching text, appears under that filter. `PendingCount` is open changes;
  `LocalChangeCount` is every local row and is what `cache clear` asks about.
- `internal/cli/write.go` is the one write path: open the server (or a cache
  for a dry run), build a `chg_` change, validate locally, submit, keep the
  answer, force, wait and print. Local validation builds a `domain.MapWorld`
  from the cached or fetched types and keys, the ops' before snapshots and
  the link targets, normalises the after entries as the store will, and calls
  `domain.ValidateChange`. `--dry-run` prints that change and its diff (the
  terminal detail) and sends nothing. A submission whose answer is lost is
  retried once with the same change ID; the server returns the stored change.
- `internal/cli/entry_write.go` holds `entry add|set|unset|remove|revert`.
  `entry set` takes one path and its values (from stdin when none), like
  report's set; `--link`/`--unlink`/`--links` change links by ID or slug. An
  edit of a pending view sends the published `before` and revision as the
  base. A pending add is withdrawn, not amended (v1 has no in-place
  amendment). `entry remove` asks on a terminal, needs `--yes` elsewhere, and
  refuses a referenced entry; `--cleanup` reads `?incoming=1` (or the cache's
  link table offline), fetches each referrer and adds its link-removal set
  before the removes. `entry revert` reads the revision snapshot from the new
  `GET /entries/{idOrSlug}/history/{rev}` and re-adds a removed entry.
- `internal/cli/change.go` holds `change get|withdraw|recheck|approve|reject|force`.
  `change get` lists own changes by default, the review queue with
  `--review` and every author's with `--all`; the scope is checked through
  `/me` so a client gets a clear refusal instead of the server silently
  returning its own list. `--diff`/`--checks` restrict the terminal detail.
  A local draft the server no longer has is printed as `unknown`, exit 1.
  `--wait` polls until the checks finish.
- New API, additive: `GET /api/v1/entries/{idOrSlug}/history/{rev}` returns
  one revision's entry snapshot. The revision list has no content, so the
  client could not build a revert op without it. `.design/09`,
  `docs/api/openapi.yaml` and the route/OpenAPI test carry it.
- Issue 07 is resolved: `kb-entry` allows `status: pending` and describes
  `pending_change`; `kb-change` allows the client-only `unknown`. The domain
  has `StatusPending`, `ValidateChange` refuses a change carrying it, and the
  domain golden holds a pending view. `.design/03` and `11` say the server
  stores published or deleted entries only; the overlay's published revision
  is the op's `before` (the `data.published` wording in `11` was corrected).
- `--wait` returns 0 for `ready` and `applied`, 1 for `blocked`, `failed`,
  `rejected`, `withdrawn` and `stale`, and 3 when the wait runs out. This
  resolves an inconsistency in `.design/10-cli.md`: its `entry add` bullet
  says `--wait` waits for checks and exits 1 if blocked, while its exit table
  said 0 only if the change applies. A client cannot approve, so a ready
  change is the successful end of a client's wait; the exit table now says
  so. The change is a clarification recorded here, not a new ADR.
- `knowledgebase sync` and `knowledgebase change get` refresh the local statuses: applied rows go,
  terminal ones keep their reason, and a missing one is `unknown`. `knowledgebase sync`
  refreshes before its entry batches, so an applied change's row goes before
  the batch that brings its published entry, and a change that applies during
  the sync stays pending until the next one. A read-only token's 403 on its
  own changes is ignored.
- The fixture server in `internal/cli` now seeds checks, sets
  `checks.global_set=none` and runs the real change service, so the CLI tests
  exercise the pipeline. The write goldens seed one ready change and one
  blocked add with fixed IDs and mask the fixture's random token and request
  IDs. New goldens: change detail and list, the pending entry record and
  detail, `--published-only`, and the usage/`exists`/`link` errors.
- Tests (`internal/cli/writes_test.go`): the full propose → ready → approve →
  sync flow; dry run with no change and no entry write, online and offline;
  three piped records in one change; flags and `--field-file`; a stale
  `--if-rev` and two pending edits where the second goes stale at apply; the
  pending warning and `--published-only`; rejected and withdrawn overlays;
  remove confirmation, refusal, cleanup and offline cleanup; force scope,
  reason and the forced record; blocked checks and wait exit codes; revert of
  a set and of a removed entry; unknown paths, fields, keys, relations, tags,
  links and targets; a lost submission retried with the same ID; an unknown
  local draft; and completion of change IDs and statuses.
- `scripts/check.sh` is green: gofmt, tidy, vet, staticcheck, the race tests,
  the static build, govulncheck and the conformance basics. A live run of the
  built binaries against a real `knowledgebase-server` (`serve`, init, a client token)
  passed the acceptance: add → ready → approve → sync; a pending view and
  `--published-only`; reject and sync; two pending edits where the second went
  stale; force with and without the scope/reason; three piped records in one
  change; remove refused and `--cleanup`; revert; a dry run that stored
  nothing; and offline reads and drafts with writes refused.

## References

- `.design/07-review-pipeline.md`
- `.design/10-cli.md`
- `.design/11-client-cache-and-sync.md`
- `docs/adr/0003-entry-writes-are-changes.md`
- `docs/adr/0007-force-never-bypasses-structure.md`
