<div align="center">

# kb

**A typed, reviewable knowledge base for report content, scanner correlations and command cheatsheets**

[![License: MIT](https://img.shields.io/badge/license-MIT-yellow.svg)](LICENSE)
![Go 1.27](https://img.shields.io/badge/go-1.27-00ADD8?logo=go&logoColor=white)
![Status: design + scaffold](https://img.shields.io/badge/status-design%20%2B%20scaffold-orange)

[Design](.design/README.md) • [Build plan](.build/README.md) • [Glossary](GLOSSARY.md) • [Decisions](docs/adr/)

</div>

> [!IMPORTANT]
> This repository is at the design and scaffold stage. The design is locked in [`.design/`](.design/README.md), the implementation is broken into steps in [`.build/`](.build/README.md), and `kb-server` now serves the read, change and check API and the admin UI, while `kb` remains a usage-only stub. Nothing is released yet.

`kb` is a central store for knowledge that other tools reuse: report finding and page text, scanner-to-report correlations, and command cheatsheets for tools such as [navi](https://github.com/denisidoro/navi) and [Arsenal](https://github.com/Orange-Cyberdefense/arsenal). A server holds the data, its admin UI and its review pipeline. A CLI queries it, caches it and proposes changes, and emits records that chain with [rpt](https://github.com/astr4liteEx/rpt), [nessie](https://github.com/astr4liteEx/nessie) and [themis](https://github.com/astr4liteEx/themis).

## What it will be

- **Typed entries, not fixed tables.** An entry's type declares its fields, lookup keys, links, output templates and record projections. A new kind of knowledge is a type definition, not a code change.
- **Scanner-agnostic correlation.** Global keys such as `nessus.plugin_id` and `cve` map scanner output to entries. `kb match` groups a stream of scanner records and emits report findings, with hosts and ports carried into targets.
- **Review before publication.** Every entry change is an atomic proposal with a diff, staged checks (schema, links, spelling, secrets and custom commands), approval and a full audit history. Force exists, but structural validity never bends.
- **A CLI that behaves in pipelines.** JSON Lines when piped, tables on a terminal, rpt `problem` records on stdout, exit codes that distinguish usage from failure, `--describe` for every command, and `kb-<name>` extensions.
- **Offline reads when asked.** A local SQLite cache, an explicit `kb sync`, and pending proposals that stay visible in your own store until they are approved, rejected or superseded.

## Repository map

```text
cmd/kb/             the client
cmd/kb-server/      the server
internal/           domain, rendering, storage, checks, API, cache, CLI
web/                embedded admin UI
schema/             JSON Schemas for the records the tools exchange
seed/               built-in types, keys and demo entries
extensions/         starter kb-<name> extensions
.design/            the locked design
.build/             the implementation plan and status
docs/adr/           hard-to-reverse decisions
```

## Development

The toolchain is Go 1.27. From the repository root:

```sh
scripts/check.sh
```

At this stage the script checks formatting, module and tools tidiness, vet, staticcheck, govulncheck, race tests, the domain schema and golden tests, the render goldens and seeded types, the SQLite store tests, the HTTP API and OpenAPI route tests, the change pipeline, the check runner, the admin UI pages, permissions, CSRF and page goldens, and a static build of both binaries. Later steps add client and integration tests and the container smoke test.

## Status

The next work is build step 08 in [`.build/README.md`](.build/README.md). The design is the source of truth for behaviour; the build plan is the source of truth for order and acceptance.
