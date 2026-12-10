# 0009 — Renderers and emits are templates, never code

Status: accepted (2026-11-28)

## Context

Types must produce custom text (Markdown, text, navi, Arsenal YAML) and custom
records (report findings and pages) without a code change. The obvious
extensions are scripts, a template language or a data-transformation
language.

## Decision

Renderers and emits are Go `text/template` templates. They receive entry,
type, link and (for emits) matched-input data, plus a small function set:
`toJSON`, `join`, `quote`, `default`, `indent`, `upper`, `lower`, `trim`,
`replace`, `slug`, `heading` and `code`. There are no environment, file,
network, process or reflection helpers. Output is capped and timed; an emit
must parse as one JSON object whose `kind` matches the declaration.

Custom code belongs in checks, which are isolated processes with a record
protocol.

## Alternatives

- **Arbitrary scripts per renderer.** Maximum power, but a security and
  portability nightmare: types would execute on every client that renders,
  including offline.
- **Embedded jq.** Familiar to the audience and expressive, but exposes
  `env`/`$ENV` and creates a second language to sandbox. Templates already
  cover the seeded output.
- **Structured mapping DSL only.** Safe, but cannot express a navi file or
  conditional Markdown cleanly.

## Consequences

- A malicious or careless type cannot read the client's environment or files
  through a template.
- Complex transformations are awkward; if a real need appears, add a named,
  audited template function rather than a scripting engine.
- Templates are validated when a type is saved and previewed against sample
  data. Type changes that make an existing entry fail to render are refused.
