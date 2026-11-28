# 03 — Render and emit

Status: in-progress
Depends on: 02
Owner: agent

## Goal

The sandboxed template engine that turns entries into Markdown, text, custom
formats and record projections, with defaults and the seeded types proving
the report and command use cases.

## Work

- [ ] `internal/render`:
  - parse and cache templates per type/format;
  - template data for renderers and emits;
  - the fixed function set (`toJSON`, `join`, `quote`, `default`, `indent`,
    `upper`, `lower`, `trim`, `replace`, `slug`, `heading`, `code`);
  - a fixed clock for `.now` in tests;
  - 2 s deadline, 4 MiB output cap, error results as problems.
- [ ] Default `markdown` and `text` renderers from field order and labels.
- [ ] Entry-scope vs selection-scope rendering; deterministic concatenation.
- [ ] Emit validation: one JSON object, `kind` matches, size cap, errors.
- [ ] Type YAML parse/encode for `seed/types/*.yaml` (the store format is
      JSON; YAML is the authoring form).
- [ ] Seed type definitions:
  - `report-finding` with severity, description, remediation, poc,
    references, cvss; keys; `related`; markdown/text; `finding` emit;
  - `report-page` with body; `page` emit;
  - `command` with command, description, shell, examples; markdown/text,
    `navi` and `arsenal` formats;
  - `note` with body.
- [ ] Seed key definitions: `nessus.plugin_id`, `nuclei.template_id`, `cve`,
      `cwe`, `mitre.attack_id`.
- [ ] Golden tests for every seeded format and emit; fixed clock.
- [ ] Validate the seeded `finding` emit against rpt's finding schema in a
      test fixture (copy the needed schema into `testdata/` with attribution,
      or run `rpt validate -` when rpt is installed and skip locally with a
      clear note; CI must not silently skip).
- [ ] Fuzz the default renderer and finding emit with arbitrary content;
      no panic, bounded output.

## Acceptance

- [ ] A sample `report-finding` entry renders Markdown and text that match
      their goldens byte for byte.
- [ ] The `finding` emit produces a valid rpt `finding` record, with `targets`
      built from one or more input records.
- [ ] A `command` selection renders a valid navi cheat file and Arsenal YAML.
- [ ] A template that misses a field, produces invalid JSON, the wrong
      `kind`, too much output or runs too long returns a `render` problem,
      never a partial record.
- [ ] No template can access environment, files, network or processes;
      tests assert the function map.
- [ ] Rendering twice is identical except `.now`.
- [ ] `go test -race ./internal/render ./...` and `scripts/check.sh` pass.

## Notes

- The emit owns the whole record. kb never merges extra members into it; the
  template decides.
- `x-kb` on the finding emit is deliberate: rpt preserves it and a later tool
  can trace a report finding to its template.
- Keep the function set small. Add a named function only with a test and a
  design note; do not expose `env`, `readFile` or `exec`.

## References

- `.design/05-rendering-and-projections.md`
- `.design/04-type-system.md`
- `.design/06-correlation-and-matching.md`
- `docs/adr/0009-templates-not-code.md`
