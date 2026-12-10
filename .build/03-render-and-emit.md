# 03 — Render and emit

Status: done
Depends on: 02
Owner: agent

## Goal

The sandboxed template engine that turns entries into Markdown, text, custom
formats and record projections, with defaults and the seeded types proving
the report and command use cases.

## Work

- [x] `internal/render`:
  - parse and cache templates per type/format;
  - template data for renderers and emits;
  - the fixed function set (`toJSON`, `join`, `quote`, `default`, `indent`,
    `upper`, `lower`, `trim`, `replace`, `slug`, `heading`, `code`);
  - a fixed clock for `.now` in tests;
  - 2 s deadline, 4 MiB output cap, error results as problems.
- [x] Default `markdown` and `text` renderers from field order and labels.
- [x] Entry-scope vs selection-scope rendering; deterministic concatenation.
- [x] Emit validation: one JSON object, `kind` matches, size cap, errors.
- [x] Type YAML parse/encode for `seed/types/*.yaml` (the store format is
      JSON; YAML is the authoring form).
- [x] Seed type definitions:
  - `report-finding` with severity, description, remediation, poc,
    references, cvss; keys; `related`; markdown/text; `finding` emit;
  - `report-page` with body; `page` emit;
  - `command` with command, description, shell, examples; markdown/text,
    `navi` and `arsenal` formats;
  - `note` with body.
- [x] Seed key definitions: `nessus.plugin_id`, `nuclei.template_id`, `cve`,
      `cwe`, `mitre.attack_id`.
- [x] Golden tests for every seeded format and emit; fixed clock.
- [x] Validate the seeded `finding` emit against report's finding schema in a
      test fixture (copy the needed schema into `testdata/` with attribution,
      or run `report validate -` when report is installed and skip locally with a
      clear note; CI must not silently skip).
- [x] Fuzz the default renderer and finding emit with arbitrary content;
      no panic, bounded output.

## Acceptance

- [x] A sample `report-finding` entry renders Markdown and text that match
      their goldens byte for byte.
- [x] The `finding` emit produces a valid report `finding` record, with `targets`
      built from one or more input records.
- [x] A `command` selection renders a valid navi cheat file and Arsenal YAML.
- [x] A template that misses a field, produces invalid JSON, the wrong
      `kind`, too much output or runs too long returns a `render` problem,
      never a partial record.
- [x] No template can access environment, files, network or processes;
      tests assert the function map.
- [x] Rendering twice is identical except `.now`.
- [x] `go test -race ./internal/render ./...` and `scripts/check.sh` pass.

## Notes

- The emit owns the whole record. knowledgebase never merges extra members into it; the
  template decides.
- `x-kb` on the finding emit is deliberate: report preserves it and a later tool
  can trace a report finding to its template.
- Keep the function set small. Add a named function only with a test and a
  design note; do not expose `env`, `readFile` or `exec`.

### Implementation notes

- Template data is exposed as maps with the record's lower-case JSON names.
  Go struct field names are exported and case-sensitive, so `.entry.title`
  cannot address a `Title` field directly.
- The seeded `finding` emit prefers `host.fqdn`, then `host.ip`, then
  `host.name`, and guards non-object inputs with `printf "%T"`, so bare
  values and `knowledgebase entry get` produce an empty `targets` array.
- `seed/` is a package plus embedded authoring YAML. `seed.Types` validates
  every definition against the same domain rules as an admin write.
- The `json` format is built in and returns `kb-entry` records; `Emit` returns
  compact JSON without a trailing newline so the caller writes one record per
  line.
- The report `finding` and `scope` schemas are copied into
  `internal/render/testdata/report` with a README attribution; CI always runs
  the schema validation.

## References

- `.design/05-rendering-and-projections.md`
- `.design/04-type-system.md`
- `.design/06-correlation-and-matching.md`
- `docs/adr/0009-templates-not-code.md`
