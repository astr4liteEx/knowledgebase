## Agent notes

### Status

Steps 01–13 and 15–18 are implemented: the server, client, admin UI,
containers, release scripts, CI, v0.1 docs, GitHub accounts, live updates,
AI-assisted drafting and the local MCP server (`knowledgebase mcp`). Step 14, the
hardening and release gate, is next, and steps 19–24 follow it. See
`.build/README.md` for dependencies. Read, in this order:

1. `.design/README.md` — the decision register and reading order.
2. `.design/02-architecture.md` — components, flows and boundaries.
3. `.design/03-domain-model.md` and `.design/04-type-system.md` — the core model.
4. `.design/07-review-pipeline.md` and `.design/08-checks.md` — how changes and checks work.
5. `.build/README.md` — the implementation steps and which one is next.
6. `.design/19-collaboration-and-assistance.md` — the planned additions,
   their proposed ADRs, and their distinction from current behaviour.

### Issue tracker

Development steps live in `.build/`, one numbered file per step. This is this
repository's deliberate replacement for the siblings' `.scratch/`: the
design is meant to be reviewed and kept, not hidden. See
`docs/agents/issue-tracker.md`.

### Conventions

`knowledgebase` follows the house tool conventions:
[`../../conventions/chainable-tools.md`](../../conventions/chainable-tools.md)
and [`../../conventions/cli-tools.md`](../../conventions/cli-tools.md). The
records it exchanges are JSON Lines, its problems are report's `problem` kind,
and every command answers `--describe`.

### Domain docs

`GLOSSARY.md` and `docs/adr/` at the repository root. Use the glossary's
terms everywhere; if a term is missing, add it before inventing a synonym.

### Hard rules

- Structural validation is never skipped, including under `--force`.
- Every entry mutation goes through a change; never write entries directly in
  a handler or a CLI path.
- Never commit real scans, reports, captures or client content. Fixtures use
  documentation addresses and `example.test` names.
- Never print or log a token. Show a prefix and a length at most.
- Renderers and emits are Go templates; they get no environment, file or
  process functions. Custom checks are the extension point for arbitrary code.
- The server is a single writer. Do not add a second process that writes the
  SQLite database.
- A missing Go audit tool in `scripts/check.sh` fails the run; it does not
  skip.
