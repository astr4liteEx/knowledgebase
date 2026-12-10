# 12 — Match, render and pipeline integration

Status: done
Depends on: 03, 10, 11
Owner: agent

## Goal

The correlation and rendering commands that make the KNOWLEDGEBASE useful in pipelines:
`knowledgebase match`, `knowledgebase render`, navi/Arsenal output, the starter extension and an
end-to-end Nessus-to-report test using fixtures.

## Work

- [x] `knowledgebase match`:
  - input detection (JSONL records vs values; JSON scalar lines);
  - key extraction (`input` path, `--input-field`), normalisation, pattern
    errors; a non-scalar (array/object) is a `key` problem;
  - grouping and first-seen order; `--dedupe`;
  - batch lookup online / indexed cache offline; chunks over 10k values;
  - type filter, pending inclusion/marking, published-only;
  - emit selection, `.entry`/`.inputs`/`.input`, output validation;
  - missing policy: summary, `--report-missing`, `--require-all`, `--quiet`;
  - problems and exit codes; deterministic output.
- [x] `knowledgebase render`:
  - selections like `entry get`; `--format`, defaults, `json`;
  - entry-scope concatenation and selection-scope documents;
  - `--out` atomic write; `--json` `kb-render` records;
  - unknown/missing format problems; size cap.
- [x] Seeded outputs:
  - `command` → `navi` and `arsenal` in the seed type;
  - verify with a selection of hand-written entries.
- [x] Starter extension `extensions/knowledgebase-stats` (bash + jq 1.7):
  - `--describe`, `--help`, terminal-stdin refusal, jq version check;
  - counts entries by type/tag using `knowledgebase entry get --json`;
  - tested in `scripts/check.sh`.
- [x] End-to-end fixtures:
  - hand-written `nessus-result` JSONL (documentation hosts, generic plugins);
  - `knowledgebase match --emit finding` output;
  - validate against report's finding schema; when `report` is on `PATH`, run
    `report validate -` or a temp report import;
  - bare-value variant produces no targets and a clear note.
- [x] Goldens for match, render, navi, arsenal, missing-key modes.
- [x] A performance check: 10,000 values, one batch, under the guardrail.

## Acceptance

- [x] The fixture pipeline `cat results.jsonl | knowledgebase match --key
      nessus.plugin_id --type report-finding --emit finding` emits valid
      finding records with the expected targets and sections.
- [x] Grouping works: one entry with two key values gets both inputs; two
      entries for one value are both emitted once.
- [x] A missing entry is quiet by default with a summary; `--report-missing`
      emits warnings; `--require-all` exits 1.
- [x] `knowledgebase render --type command --format navi` and `--format arsenal` match
      their goldens; `--out` writes atomically.
- [x] `knowledgebase match --offline` after sync produces the same output as online.
- [x] `knowledgebase-stats` is dispatched, works standalone, and lists in `knowledgebase help`.
- [x] No scanner-specific code is added to the core; only the starter
      extension and fixtures know Nessie.
- [x] `scripts/check.sh` green, including the end-to-end test when the pinned
      report is available.

## Notes

- The seeded finding emit is written for `nessie results` (one host per
  record). A grouped `items` stream needs a template that ranges over hosts;
  keep that in an extension unless it becomes common.
- Missing keys are warnings, not failures, by default; a pipeline should not
  break because the KNOWLEDGEBASE is incomplete.
- The end-to-end test must not commit a real scan. Use JSON records, not XML.

### Implementation

- `internal/cli/match.go` reads each source and detects records or values on
  its first non-blank byte (`--input` overrides; `--input-field` replaces the
  key's input path). It keeps raw input lines, decodes JSON with `UseNumber`,
  decodes JSON scalar value lines, normalises and checks every value against
  the key's pattern, and groups by normalised value in first-seen order.
  `--dedupe` drops byte-identical lines. The 16 MiB line and 100,000-value
  caps abort with a `limit` problem.
- Lookup is one `POST /lookup` per 10,000 values online (tests lower the
  batch), or the cache's new `Lookup` over `entry_keys`, also in batches of
  10,000. `mergeMatchOverlay` applies the client's own open changes: a pending
  set replaces or re-keys an entry, a pending add joins its values, a pending
  remove drops the published entry, and a pending set that adds a requested
  value is found even when the published entry did not carry it. The matched
  pending views are named in one warning, and `--published-only` skips the
  overlay.
- `buildEntryMatches` emits each entry once, in the first group it appears in
  then slug, with every matching group's inputs in first-seen order. An entry
  with two key values gets both inputs. `--emit kb-entry` adds `matched` (and
  `pending` for a pending view); a type emit gets `.inputs` of raw objects or
  value strings. Output is validated by the render engine's emit check.
- `internal/cli/render.go` selects like `entry get` (shared `readSelection`),
  resolves the type's default format, and refuses a mixed-type selection
  whose defaults differ or whose format is selection-scoped in one type. A
  single type is rendered by the engine (entry-scope concatenation or one
  selection document); mixed types render per entry with each type's
  template. `--json` emits `kb-render` records, one per entry or one for a
  selection document named by its first entry. `--out` goes through a new
  atomic writer (`internal/cli/atomic.go`): a temp file in the target
  directory, the old mode kept, then rename. Render is all or nothing: any
  missing entry/type/format or template error leaves stdout with only the
  problem records and writes no file.
- `knowledgebase match` is a pipeline source, so `internal/cli/command.go` gained
  `NoTables`: its records stay JSON Lines on a terminal. `CompleteKey` and
  `Cache.KeyCandidates` complete key names for `match --key` and `key get`.
- The starter extension `extensions/knowledgebase-stats` (bash + jq 1.7) reads records
  from files or stdin, refuses a terminal stdin with exit 2, checks jq's
  version (exit 3 when missing or old), counts `kb-entry` records by type and
  tag, and prints one `knowledgebase-stats` record with `--json`. It is dispatched as
  `knowledgebase stats` and listed by `knowledgebase help`; `scripts/check.sh` and
  `cmd/knowledgebase/stats_linux_test.go` (with a pseudo-terminal) cover it.
- The end-to-end fixture is `internal/cli/testdata/nessus-results.jsonl`:
  documentation addresses, `example.test` names, two hosts for one plugin, a
  missing plugin and a repeated record. `TestMatchFindingPipeline` validates
  the three findings against the copied report finding schema, then, when `report`
  is on `PATH`, creates a temporary report, runs `report scope match` and
  `report finding add`, and `report validate`. The test imports the nested `x-kb`
  member unchanged; this requires an report version that accepts nested extras.
- Goldens: match finding, entry, dedupe, the three missing modes, bare
  values, a non-scalar and a malformed line; render navi, arsenal, default
  markdown, json, the `kb-render` records for navi and arsenal, a mixed-type
  markdown, and the missing entry, bad format and mixed arsenal errors. The
  match goldens validate against the copied finding schema. The fixture
  server's write goldens and the read goldens are unchanged.
- The 10,000-value check is `TestMatchTenThousandValuesOneLookup`: one
  `/lookup` request and about 0.14 s on the development host, under the
  batch guardrail. The grouping test covers one entry with two key values and
  two entries for one value.
- `scripts/check.sh` is green, including the starter extension checks and the
  end-to-end test when report is installed. A live run of the built binaries
  against a real `knowledgebase-server` passed: admin-forced command and finding entries,
  navi, Arsenal and json renders, a match finding with its target, offline
  match and render equal to online, and `knowledgebase stats` dispatched with the
  extension on PATH.

## References

- `.design/06-correlation-and-matching.md`
- `.design/05-rendering-and-projections.md`
- `.design/10-cli.md`
- `docs/adr/0009-templates-not-code.md`
