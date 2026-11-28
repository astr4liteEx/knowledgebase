# 0002 — Entries are typed by declarative, admin-editable types

Status: accepted (2026-11-28)

## Context

The knowledge base holds report finding text, report pages, command
cheatsheets, scanner correlations and future kinds nobody has thought of.
The brief asks for custom data schemas and output formats, and for
extensibility without a rewrite.

A fixed table per kind makes every new kind a code change. A free-form JSON
blob makes validation, admin forms, search and output weak. A full JSON
Schema implementation gives validation but not forms, rendering or
projections, and can express shapes the rest of the system cannot handle.

## Decision

An entry has a **type**. A type is a stored declaration:

- fields with a small set of kinds (`string`, `text`, `markdown`, `number`,
  `bool`, `enum`, `list<string>`) and constraints;
- key definitions it may carry;
- relations it allows, with target types;
- named renderers for human/document formats, as Go templates;
- named emits for record projections, as Go templates;
- a check set.

Types are created and edited in the admin UI or imported as YAML. They are
stored in the database, versioned and audited. They are not Go code.

The field model is deliberately smaller than JSON Schema. A JSON Schema for
each type is generated for API consumers; it is not the source of truth.

## Alternatives

- **Fixed Go structs per type.** Strong typing, but new types require a
  deploy, and the brief's custom-schema goal is lost.
- **Full JSON Schema as the type definition.** Standard, but generating
  usable forms and renderers for arbitrary schemas is a large project, and
  many schemas cannot be rendered sensibly.
- **Free-form JSON plus tags.** Minimal code, no validation, no forms, no
  typed output; the admin panel becomes a JSON editor.
- **Files in a git repository as the store.** Good review story, but the
  server needs a queryable store, links and concurrent clients; see ADR 0006.

## Consequences

- Adding a knowledge kind is an admin action, not a release.
- The type editor, form generator, renderer and emit engine are core, not
  conveniences.
- A type change is revalidated against every existing entry. Breaking changes
  are refused until entries are migrated; type names and field semantics are
  effectively stable.
- Arbitrary behaviour is not allowed in types. Checks are the extension point
  for code (ADR 0004, ADR 0009).
