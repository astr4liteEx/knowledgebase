# 02 — Domain model and schemas

Status: done
Depends on: 01
Owner: agent

## Goal

The shared Go model and the JSON Schemas that every other step uses:
entries, types, fields, keys, links, changes, revisions, records, problems,
canonical bytes and validation. No database, HTTP or rendering.

## Work

- [x] `internal/domain` types:
  - `Entry`, `Type`, `Field`, `KeyDef`, `KeyValue`, `Relation`, `Link`,
    `Tag`, `Change`, `Op`, `Revision`, `Problem`, `LogEntry`, `ServerInfo`;
  - JSON tags matching the records and the design;
  - `schema_version` constants and a compatibility check helper.
- [x] ID and slug helpers:
  - `kb_`/`chg_` ULID generation and validation (use a small ULID dependency
    or implement the 26-character encoding);
  - slug derivation and validation; global-uniqueness input.
- [x] Entry validation:
  - required/unknown fields, each field kind, enum values, patterns,
    lengths, numeric bounds, list limits;
  - `x-*` content preservation;
  - title, summary, tags, keys, links and total-size limits.
- [x] Key normalisation and pattern validation; key/type binding.
- [x] Relation/link validation, cardinality, self-links, target rules.
- [x] Canonical entry encoding and `rev`:
  - fixed top-level order, sorted objects, documented array order;
  - SHA-256; tests that map insertion order does not change the bytes.
- [x] Change shape validation:
  - op kinds, before/after consistency, base revisions, limits,
    duplicate entry IDs, add/set/remove ordering.
- [x] Local `Problem` struct and helpers matching report's `problem` record
      (fields and levels), with a note that report owns the kind. Do not depend
      on an unpublished module; if `report/sdk` is importable, use it behind a
      small adapter.
- [x] `schema/` JSON Schemas (2020-12, `additionalProperties: true`):
  - `kb-entry`, `kb-type`, `kb-key`, `kb-change`, `kb-revision`, `kb-log`,
    `kb-status`, `kb-sync`, `kb-server-info`, `kb-render`, `kb-check-input`;
  - generate or hand-write; include the `kind`, `schema_version` and
    required members; link the design.
- [x] Tests: table-driven validation, golden records, schema validation of
      the goldens, fuzz for field kinds and canonical bytes.
- [x] Add staticcheck and govulncheck to `scripts/check.sh` via a pinned
      `tools` module (or install them in CI) once packages exist.

## Acceptance

- [x] `go test -race ./internal/domain ./...` passes.
- [x] Every golden record validates against its schema.
- [x] Same entry built from differently ordered maps has the same `rev`.
- [x] Invalid: unknown field, wrong kind, missing required, bad enum, bad
      pattern, over-limit tag/key/link, self-link, wrong relation, stale
      change shape. Each returns a specific problem rule.
- [x] `x-*` fields survive a decode/encode round trip.
- [x] No package in `internal/domain` imports SQLite, HTTP or templates.
- [x] `scripts/check.sh` green with the new tests.

## Notes

- Problem rule names used here become part of the CLI/API contract:
  `schema`, `key`, `link`, `slug`, `rev`, `limit`, `input`, `exists`.
- The record field order in docs is not a JSON object-order promise; the
  canonical encoder is.
- `kb-check-input` is for the check runner in step 06, but its schema belongs
  here so step 06 does not invent a second shape.

### Implementation notes

- The `kb-type` record uses `renderers` plus `default_format`, and keeps the
  YAML authoring names (`render`, `emit`) as a step-03 translation. `checks`
  is `{inherit, set}` rather than a single string because design 04 needs both
  parts.
- Canonical entry bytes include the fixed members from design 03, then sorted
  `x-*` members. They exclude `rev` and `status`; a tombstone therefore keeps
  the revision of its last published content.
- `Problem` mirrors report's `problem` members and adds explicit `x-kb-entry`
  and `x-kb-field` pointers. report still owns the kind and schema.
- The `kb-status`, `kb-sync`, `kb-render` and `kb-server-info` shapes are
  pinned from the CLI and API documents so steps 09-12 have one target.
- `tools/go.mod` pins staticcheck 0.8.2 and govulncheck 1.10.0. govulncheck
  runs in binary mode: its source loader in 1.10.0 caps the Go language
  version, while the binary scan still audits the shipped code and standard
  library.

## References

- `.design/03-domain-model.md`
- `.design/04-type-system.md`
- `.design/05-rendering-and-projections.md`
- `GLOSSARY.md`
- `docs/adr/0010-identifiers-and-slugs.md`
