# 09 — Client foundation

Status: in-progress
Depends on: 05
Owner: agent

## Goal

The `kb` binary skeleton that every client command shares: command table,
flags, config, token handling, HTTP client, records, diagnostics, terminal
tables, `--describe`, help, version, `table`, extension dispatch and
completion. Read/write commands come in steps 10–12.

## Work

- [ ] `internal/cli`:
  - command table: name, summary, usage, flags, input/output, roles, run;
  - generated help, `--describe` and the `help` listing from the table;
  - GNU flags (`--flag value`, `--flag=value`), `--`, `-h`;
  - usage errors exit 2; bare tool and bare noun;
  - `--json`, `--strict`, `--offline`, `--config`, `--server`,
    `--token-file` globals;
  - `shell` completion (`__complete`) skeleton.
- [ ] Config:
  - `$XDG_CONFIG_HOME/kb/config.yaml`; defaults/file/env/flags precedence;
  - unknown keys are errors; `x-*` allowed;
  - token from file or `KB_TOKEN`, never argv; file mode check;
  - path expansion, server URL validation, timeouts;
  - `kb config get/set/unset` with dotted paths; rewrite through `yaml.Node`
    so comments and `x-*` keys survive.
- [ ] `internal/client`:
  - HTTP client with bearer auth, user agent, timeouts, request IDs;
  - error envelope decoding to `domain.Problem`/CLI messages;
  - no retries on writes; one retry on idempotent reads only if configured.
- [ ] Records and diagnostics:
  - JSON Lines reader (16 MiB lines, CRLF, blank lines, malformed line);
  - writer with deterministic order, LF, EPIPE quiet;
  - `problem` records and stderr lines; compiler-style terminal view;
  - JSONL on pipe/`--json`, tables on TTY.
- [ ] Terminal:
  - 16-colour palette, `NO_COLOR`/`TERM=dumb`, 80-column wrap, width;
  - table renderer: borders, headers, alignment, truncation, severity colour;
  - detail view primitives for entries and changes (used later).
- [ ] `kb table`, `kb help`, `kb version`, `kb --describe`.
- [ ] Extension dispatch: `kb-<name>` lookup, builtins win, arg passthrough,
      `KB_BIN`, `--describe`/`--help`, table wrapping for `output:records`.
- [ ] Tests: in-process `run`, config precedence, malformed input, EPIPE,
      table vs JSON, describe timeout, unknown extension, version.
- [ ] Conformance portion of `.design/10-cli.md` for the implemented commands.

## Acceptance

- [ ] `kb help`, `kb version`, `kb table`, `kb --describe` work; bare names
      exit 2.
- [ ] Piped output is JSON Lines; a TTY shows tables (manual/pty test).
- [ ] A malformed line reports its line number and exits 1; other records
      still come out.
- [ ] `kb ... | head -1` exits quietly.
- [ ] Config precedence and unknown-key errors match the design.
- [ ] A fake `kb-echo` extension is dispatched and its exit code passes
      through; `KB_BIN` is set.
- [ ] No token appears in output, errors or test goldens.
- [ ] `scripts/check.sh` green.

## Notes

- Keep `main` thin; `run(ctx, args, stdin, stdout, stderr) int` is testable.
- The command table is the single source for help/describe/completion; do not
  hand-write a second usage string.
- Tables use the terminal's own 16 colours, not a fixed palette.

## References

- `.design/10-cli.md`
- `../../conventions/cli-tools.md`
- `../../conventions/chainable-tools.md`
- `.design/02-architecture.md`
