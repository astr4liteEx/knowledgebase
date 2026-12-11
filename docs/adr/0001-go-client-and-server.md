# 0001 — knowledgebase is written in Go

Status: superseded by ADR 0028 and ADR 0029 (2026-12-11); original accepted 2026-11-28.

> Historical decision. The default product no longer has two binaries or a
> server. ADR 0028 made the solo core one binary and ADR 0029 removed the
> server surface. The Go-module part of this record still holds.

## Context

The project is a client/server pair. The client must be a small Linux binary
that follows the house record protocol and ships in a release archive. The
server must serve an API and an admin UI, store data, run checks and back
itself up on a small self-hosted machine or in one container.

The client, caches, type validation, renderers and emit projections must
behave identically whether they run on the server (previews, checks) or in
the client (offline reads). That code is the hardest part of the project.

The owner was explicit that Go is not mandatory; scanparse (Rust) and report
(Go) show both paths.

## Decision

Both binaries are Go 1.27, in one module. The domain, rendering, validation
and record types are shared packages. `modernc.org/sqlite` keeps the server
CGO-free. The admin UI is served by the same process.

## Alternatives

- **Rust client, Go server.** scanparse chose Rust for a 400 MB XML stream,
  where its parser was several times faster. knowledgebase's client handles small JSON
  records and text; it has no such bottleneck. The shared domain and render
  code would be written twice or exposed over another protocol.
- **TypeScript server.** A React/Django-style admin is quicker to make
  pretty, but adds Node, a second type system and a build chain, and still
  leaves the client without the shared code.
- **Python server.** Good for rapid admin work, but adds a runtime,
  packaging and a second implementation of validation and rendering.

## Consequences

- The release archive contains two static Linux binaries built with
  `CGO_ENABLED=0`.
- There is one `go.mod`; client and server dependency versions cannot drift.
- Static analysis, race tests and vulnerability checks run once.
- Rust's performance advantage is forgone where it does not matter. If a
  future component becomes parser-bound, it can be a separate tool, following
  scanparse's precedent.
