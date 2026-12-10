# 0005 — The admin UI is server-rendered

Status: accepted (2026-11-28)

## Context

The admin UI needs search, forms for dynamic types, diffs, check status and
review actions. It is used by one or a few admins on a tailnet, not by the
public. The project already has a Go binary and a JSON API.

## Decision

The admin UI is `html/template` rendered by `knowledgebase-server`, with vendored htmx
for partial updates and a hand-written stylesheet. There is no Node toolchain,
no SPA and no external asset fetch. The JSON API remains the only interface
the CLI uses; UI handlers can call the same service layer directly.

## Alternatives

- **React/TypeScript SPA.** A richer editor is easier with a component
  ecosystem, but adds Node, a second type system, a build pipeline and a
  larger supply chain. The brief's UI is forms, tables, diffs and filters.
- **A third-party admin framework.** Fast to start, but its assumptions about
  models, auth and custom fields fight the typed-entry model.
- **Plain forms with no JavaScript.** Workable and the baseline, but search
  and check polling become full page reloads and feel slow.

## Consequences

- The whole product ships as one binary plus static assets embedded with
  `embed`.
- UI templates are tested with `httptest`; there is no browser test suite in
  v1. A manual checklist covers the flows.
- htmx is vendored with its licence and version recorded.
- The API is not shaped by UI convenience; UI handlers use the internal
  service layer, so both paths share validation and permissions.
