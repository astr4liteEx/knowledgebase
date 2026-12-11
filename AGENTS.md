## Agent notes

### Status

The solo rehaul is complete through local backup, restore, export, import and
search: one local `knowledgebase` binary, one SQLite database, CLI authoring,
validation/undo, extras, optional fields, multi-select and a task front door.
There is no server, account, token, HTTP API, admin UI, client cache, sync,
lifecycle, AI drafting, MCP or demo in the default product. Read, in this order:

1. `README.md` — the product shape, install and command surface.
2. `GLOSSARY.md` — the vocabulary used in code, docs, records and tests.
3. `docs/adr/` — the decisions that are expensive to reverse; ADRs 0028–0031
   describe the solo core, its local review and extras.
4. `docs/` — the working guides (types, checks, backup, pipeline, report-tui,
   migration and dependencies).

`.design/` and `.build/` are the historical pre-rehaul design and build plan.
They describe the removed client/server product; do not treat them as current
behaviour or a current work plan. Current edits follow the reviewed plan in the
coordinator repository, not `.build/`.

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

- Structural validation is never skipped; there is no force flag.
- Every entry mutation goes through a change; never write entries directly in
  a handler or a CLI path.
- Never commit real scans, reports, captures or client content. Fixtures use
  documentation addresses and `example.test` names.
- knowledgebase makes no network request. A command check may use the network;
  configure only trusted checkers.
- A local write holds `<data.dir>/knowledgebase.lock`; do not add a second
  process that writes the SQLite database.
- Reads open the database read-only: no lock, no migration and no write.
- A missing Go audit tool in `scripts/check.sh` fails the run; it does not
  skip.
