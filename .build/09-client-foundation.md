# 09 — Client foundation

Status: done
Depends on: 05
Owner: agent

## Goal

The `knowledgebase` binary skeleton that every client command shares: command table,
flags, config, token handling, HTTP client, records, diagnostics, terminal
tables, `--describe`, help, version, `table`, extension dispatch and
completion. Read/write commands come in steps 10–12.

## Work

- [x] `internal/cli`:
  - command table: name, summary, usage, flags, input/output, roles, run;
  - generated help, `--describe` and the `help` listing from the table;
  - GNU flags (`--flag value`, `--flag=value`), `--`, `-h`;
  - usage errors exit 2; bare tool and bare noun;
  - `--json`, `--strict`, `--offline`, `--config`, `--server`,
    `--token-file` globals;
  - `shell` completion (`__complete`) skeleton.
- [x] Config:
  - `$XDG_CONFIG_HOME/knowledgebase/config.yaml`; defaults/file/env/flags precedence;
  - unknown keys are errors; `x-*` allowed;
  - token from file or `KNOWLEDGEBASE_TOKEN`, never argv; file mode check;
  - path expansion, server URL validation, timeouts;
  - `knowledgebase config get/set/unset` with dotted paths; rewrite through `yaml.Node`
    so comments and `x-*` keys survive.
- [x] `internal/client`:
  - HTTP client with bearer auth, user agent, timeouts, request IDs;
  - error envelope decoding to `domain.Problem`/CLI messages;
  - no retries on writes; one retry on idempotent reads only if configured.
- [x] Records and diagnostics:
  - JSON Lines reader (16 MiB lines, CRLF, blank lines, malformed line);
  - writer with deterministic order, LF, EPIPE quiet;
  - `problem` records and stderr lines; compiler-style terminal view;
  - JSONL on pipe/`--json`, tables on TTY.
- [x] Terminal:
  - 16-colour palette, `NO_COLOR`/`TERM=dumb`, 80-column wrap, width;
  - table renderer: borders, headers, alignment, truncation, severity colour;
  - detail view primitives for entries and changes (used later).
- [x] `knowledgebase table`, `knowledgebase help`, `knowledgebase version`, `knowledgebase --describe`.
- [x] Extension dispatch: `kb-<name>` lookup, builtins win, arg passthrough,
      `KNOWLEDGEBASE_BIN`, `--describe`/`--help`, table wrapping for `output:records`.
- [x] Tests: in-process `run`, config precedence, malformed input, EPIPE,
      table vs JSON, describe timeout, unknown extension, version.
- [x] Conformance portion of `.design/10-cli.md` for the implemented commands.

## Acceptance

- [x] `knowledgebase help`, `knowledgebase version`, `knowledgebase table`, `knowledgebase --describe` work; bare names
      exit 2.
- [x] Piped output is JSON Lines; a TTY shows tables (manual/pty test).
- [x] A malformed line reports its line number and exits 1; other records
      still come out.
- [x] `knowledgebase ... | head -1` exits quietly.
- [x] Config precedence and unknown-key errors match the design.
- [x] A fake `kb-echo` extension is dispatched and its exit code passes
      through; `KNOWLEDGEBASE_BIN` is set.
- [x] No token appears in output, errors or test goldens.
- [x] `scripts/check.sh` green.

## Notes

- Packages: `internal/cli` (command table, flags, settings, output,
  diagnostics, tables, detail views, extensions, completion),
  `internal/client` (the `/api/v1` client), `internal/jsonl` (the record
  reader and writer, now also used by `internal/transfer`) and
  `internal/term` (terminal and width detection through the terminal
  driver, so `/dev/null` is not a terminal). `cmd/knowledgebase` only calls
  `cli.Main`; `cli.Run(ctx, env, args)` is the testable entry point, with an
  `Env` holding the streams, their TTY flags, the width and the environment.
- Conformance of the implemented commands (`help`, `version`, `table`,
  `config get|set|unset`): every `--describe` is one line, under 2 s, with no
  side effects (golden `describe.jsonl`); `--help` on stdout and bare usage
  on stderr exit 0 and 2; records when piped, tables only on a terminal
  (`cmd/knowledgebase/pty_linux_test.go` draws on a real pseudo-terminal); unknown
  commands exit 2 and unknown data 1; a terminal stdin exits 2; `| head -1`
  is quiet (a test and `check.sh`); malformed lines are reported with their
  numbers; two runs give the same bytes; no token in output or goldens; no
  `KNOWLEDGEBASE_*` variable is needed.
- New record kind `kb-config` (`knowledgebase config` output): schema, domain golden,
  `.design/10-cli.md`, `.design/02-architecture.md` and the glossary's
  **Client setting**. CLI goldens live in `internal/cli/testdata/golden`;
  `TestGoldenRecordsValidate` checks the records knowledgebase prints against
  `schema/` and against report's `problem` and `version` schemas, copied into
  `internal/cli/testdata/report` as `internal/render` copies `finding`.
- `knowledgebase help` lists extensions with `source: extension`, outside report's
  `command` enum, as nessie decided on 2026-11-23 (nessie issue 07); report's
  `command` schema is therefore not copied, and command records are checked
  for the members it requires.
- House-style alignments found while finishing: terminal problems print as
  report and prosecheck print them (`error[rule] message`, a blue `-->`, a blank
  line, bold totals); `Clean` writes control characters, bidirectional
  controls and invalid UTF-8 as visible escapes, as report's does; a forwarded
  problem keeps its `command`; a settings problem names the settings file,
  as report's name `report.yaml`; extension `--help` and completion answers have
  the `--describe` time limit and stdin from `/dev/null`, and a bad
  completion answer falls back to file names, as report's plugin protocol says;
  tables shrink prose columns, then the widest, to fit the terminal; a
  settings file linked in from a dotfiles folder stays a link.
- A 400 answer with code `usage` maps to exit 2, as `.design/09-api.md`
  says; the server sends none yet.
- Issue 06 (a triggered backup was busy before it was running, which made
  `TestBackupAPIBusy` and so `check.sh` flaky) was fixed here because this
  step's acceptance needs `check.sh` green. Found and left open: issue 07
  (the `kb-entry` schema refuses the pending overlay's `status: pending`,
  for steps 10–11) and issue 08 (no shell script calls `knowledgebase __complete`,
  for step 13).

## References

- `.design/10-cli.md`
- `../../conventions/cli-tools.md`
- `../../conventions/chainable-tools.md`
- `.design/02-architecture.md`
