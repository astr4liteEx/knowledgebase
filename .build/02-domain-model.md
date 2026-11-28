# 02 — Domain model and schemas

Status: in-progress
Depends on: 01
Owner: agent

## Goal

The shared Go model and the JSON Schemas that every other step uses:
entries, types, fields, keys, links, changes, revisions, records, problems,
canonical bytes and validation. No database, HTTP or rendering.

## Work

- [ ] `internal/domain` types:
  - `Entry`, `Type`, `Field`, `KeyDef`, `KeyValue`, `Relation`, `Link`,
    `Tag`, `Change`, `Op`, `Revision`, `Problem`, `LogEntry`, `ServerInfo`;
  - JSON tags matching the records and the design;
  - `schema_version` constants and a compatibility check helper.
- [ ] ID and slug helpers:
  - `kb_`/`chg_` ULID generation and validation (use a small ULID dependency
    or implement the 26-character encoding);
  - slug derivation and validation; global-uniqueness input.
- [ ] Entry validation:
  - required/unknown fields, each field kind, enum values, patterns,
    lengths, numeric bounds, list limits;
  - `x-*` content preservation;
  - title, summary, tags, keys, links and total-size limits.
- [ ] Key normalisation and pattern validation; key/type binding.
- [ ] Relation/link validation, cardinality, self-links, target rules.
- [ ] Canonical entry encoding and `rev`:
  - fixed top-level order, sorted objects, documented array order;
  - SHA-256; tests that map insertion order does not change the bytes.
- [ ] Change shape validation:
  - op kinds, before/after consistency, base revisions, limits,
    duplicate entry IDs, add/set/remove ordering.
- [ ] Local `Problem` struct and helpers matching rpt's `problem` record
      (fields and levels), with a note that rpt owns the kind. Do not depend
      on an unpublished module; if `rpt/sdk` is importable, use it behind a
      small adapter.
- [ ] `schema/` JSON Schemas (2020-12, `additionalProperties: true`):
  - `kb-entry`, `kb-type`, `kb-key`, `kb-change`, `kb-revision`, `kb-log`,
    `kb-status`, `kb-sync`, `kb-server-info`, `kb-render`, `kb-check-input`;
  - generate or hand-write; include the `kind`, `schema_version` and
    required members; link the design.
- [ ] Tests: table-driven validation, golden records, schema validation of
      the goldens, fuzz for field kinds and canonical bytes.
- [ ] Add staticcheck and govulncheck to `scripts/check.sh` via a pinned
      `tools` module (or install them in CI) once packages exist.

## Acceptance

- [ ] `go test -race ./internal/domain ./...` passes.
- [ ] Every golden record validates against its schema.
- [ ] Same entry built from differently ordered maps has the same `rev`.
- [ ] Invalid: unknown field, wrong kind, missing required, bad enum, bad
      pattern, over-limit tag/key/link, self-link, wrong relation, stale
      change shape. Each returns a specific problem rule.
- [ ] `x-*` fields survive a decode/encode round trip.
- [ ] No package in `internal/domain` imports SQLite, HTTP or templates.
- [ ] `scripts/check.sh` green with the new tests.

## Notes

- Problem rule names used here become part of the CLI/API contract:
  `schema`, `key`, `link`, `slug`, `rev`, `limit`, `input`, `exists`.
- The record field order in docs is not a JSON object-order promise; the
  canonical encoder is.
- `kb-check-input` is for the check runner in step 06, but its schema belongs
  here so step 06 does not invent a second shape.

## References

- `.design/03-domain-model.md`
- `.design/04-type-system.md`
- `.design/05-rendering-and-projections.md`
- `GLOSSARY.md`
- `docs/adr/0010-identifiers-and-slugs.md`
