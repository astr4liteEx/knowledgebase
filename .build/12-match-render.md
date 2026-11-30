# 12 — Match, render and pipeline integration

Status: in-progress
Depends on: 03, 10, 11
Owner: agent

## Goal

The correlation and rendering commands that make the KB useful in pipelines:
`kb match`, `kb render`, navi/Arsenal output, the starter extension and an
end-to-end Nessus-to-rpt test using fixtures.

## Work

- [ ] `kb match`:
  - input detection (JSONL records vs values; JSON scalar lines);
  - key extraction (`input` path, `--input-field`), normalisation, pattern
    errors; a non-scalar (array/object) is a `key` problem;
  - grouping and first-seen order; `--dedupe`;
  - batch lookup online / indexed cache offline; chunks over 10k values;
  - type filter, pending inclusion/marking, published-only;
  - emit selection, `.entry`/`.inputs`/`.input`, output validation;
  - missing policy: summary, `--report-missing`, `--require-all`, `--quiet`;
  - problems and exit codes; deterministic output.
- [ ] `kb render`:
  - selections like `entry get`; `--format`, defaults, `json`;
  - entry-scope concatenation and selection-scope documents;
  - `--out` atomic write; `--json` `kb-render` records;
  - unknown/missing format problems; size cap.
- [ ] Seeded outputs:
  - `command` → `navi` and `arsenal` in the seed type;
  - verify with a selection of hand-written entries.
- [ ] Starter extension `extensions/kb-stats` (bash + jq 1.7):
  - `--describe`, `--help`, terminal-stdin refusal, jq version check;
  - counts entries by type/tag using `kb entry get --json`;
  - tested in `scripts/check.sh`.
- [ ] End-to-end fixtures:
  - hand-written `nessus-result` JSONL (documentation hosts, generic plugins);
  - `kb match --emit finding` output;
  - validate against rpt's finding schema; when `rpt` is on `PATH`, run
    `rpt validate -` or a temp report import;
  - bare-value variant produces no targets and a clear note.
- [ ] Goldens for match, render, navi, arsenal, missing-key modes.
- [ ] A performance check: 10,000 values, one batch, under the guardrail.

## Acceptance

- [ ] The fixture pipeline `cat results.jsonl | kb match --key
      nessus.plugin_id --type report-finding --emit finding` emits valid
      finding records with the expected targets and sections.
- [ ] Grouping works: one entry with two key values gets both inputs; two
      entries for one value are both emitted once.
- [ ] A missing entry is quiet by default with a summary; `--report-missing`
      emits warnings; `--require-all` exits 1.
- [ ] `kb render --type command --format navi` and `--format arsenal` match
      their goldens; `--out` writes atomically.
- [ ] `kb match --offline` after sync produces the same output as online.
- [ ] `kb-stats` is dispatched, works standalone, and lists in `kb help`.
- [ ] No scanner-specific code is added to the core; only the starter
      extension and fixtures know Nessie.
- [ ] `scripts/check.sh` green, including the end-to-end test when the pinned
      rpt is available.

## Notes

- The seeded finding emit is written for `nessie results` (one host per
  record). A grouped `items` stream needs a template that ranges over hosts;
  keep that in an extension unless it becomes common.
- Missing keys are warnings, not failures, by default; a pipeline should not
  break because the KB is incomplete.
- The end-to-end test must not commit a real scan. Use JSON records, not XML.

## References

- `.design/06-correlation-and-matching.md`
- `.design/05-rendering-and-projections.md`
- `.design/10-cli.md`
- `docs/adr/0009-templates-not-code.md`
