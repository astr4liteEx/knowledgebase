# 11 — Client writes and pending changes

Status: in-progress
Depends on: 06, 10
Owner: agent

## Goal

The client's proposal path: add/set/unset/remove/revert, the pending overlay,
change status and review commands, dry-run, base revisions, force and wait.
No `match`/`render` yet.

## Work

- [ ] `entry add`:
  - records from files/stdin or flags (`--type`, `--title`, `--slug`,
    `--summary`, `--tag`, `--key`, `--field`, `--field-file`);
  - generate `kb_`/`chg_` ULIDs; one atomic change for multiple entries;
  - local validation against the cached type; `--dry-run` record + diff.
- [ ] `entry set` / `unset`:
  - path grammar (`title`, `summary`, `tags`, `keys.<name>`,
    `content.<field>`, `links.<relation>`); values from args/stdin;
  - `--link`/`--unlink`/`--links`; `--if-rev`;
  - local validation and diff; base rev from the read.
- [ ] `entry remove`:
  - TTY confirmation; `--yes` off a TTY; `--cleanup`; `--dry-run`;
    referenced-entry refusal message;
  - `--cleanup` reads `?incoming=1`, builds the link-removal `set` ops with
    each referrer's base rev, and shows them in the dry-run diff.
- [ ] `entry revert` (admin).
- [ ] Change commands:
  - `change get` (own/review/all, detail, diff, checks, `--wait`);
  - `withdraw`, `recheck`, `approve`, `reject --reason`, `force --reason`;
  - status rendering and terminal detail.
- [ ] Pending overlay:
  - store submitted changes in cache; apply add/set/remove overlays to reads
    and `entry get`; mark `status: pending` and `pending_change`;
  - include by default, `--published-only` excludes, warnings name them;
  - status updates on `change get`/`sync`; applied removes overlay, rejected/
    withdrawn/stale keeps the record and removes the view;
  - no rebase in v1; stale message with sync hint.
- [ ] Idempotent resubmission by change ID; network failure retry.
- [ ] Completion candidates for open change IDs and status filters.
- [ ] `--force --reason <text>` on add/set/unset/remove/revert: scope errors,
      missing reason, forced record display.
- [ ] Tests:
  - full proposal → checking → ready → approve → sync flow;
  - blocked/rejected/withdrawn/stale/forced;
  - dry-run changes nothing; a write never happens offline;
  - stale base 409 message; two local pending edits;
  - pending overlay visibility and removal;
  - unknown path/field/tag/key/link errors;
  - `--wait` exit codes.
- [ ] CLI goldens for change detail, pending table and errors.

## Acceptance

- [ ] `kb entry set` on a real entry creates a change; `kb change get`
      shows its checks and status; approval publishes it and `sync` removes
      the overlay.
- [ ] `kb entry set --dry-run` prints the record/diff and sends nothing.
- [ ] `kb entry add` with three piped records creates one atomic change.
- [ ] A stale edit is refused with a `rev` problem and a sync hint; the
      published entry is unchanged.
- [ ] Pending entries appear in `entry get` marked, and disappear after
      rejection or approval.
- [ ] `kb entry remove` asks on a TTY, needs `--yes` otherwise, and refuses a
      referenced entry without `--cleanup`.
- [ ] `--force` without the scope or without `--reason` fails; with both, the
      forced change and its reason are visible.
- [ ] No write path exists without a change ID and base rev where required.
- [ ] `scripts/check.sh` green; goldens stable.

## Notes

- The client sends full before/after snapshots, not patches.
- The pending overlay is a view; never let it change the base revision.
- Do not auto-rebase; a conflict is the author's decision.

## References

- `.design/07-review-pipeline.md`
- `.design/10-cli.md`
- `.design/11-client-cache-and-sync.md`
- `docs/adr/0003-entry-writes-are-changes.md`
- `docs/adr/0007-force-never-bypasses-structure.md`
