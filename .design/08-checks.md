# 08 — Checks

The review pipeline has two layers with different jobs:

- **Structural validation** makes the data coherent. It is built in, always
  runs, and force cannot skip it (ADR 0007).
- **Policy checks** judge content and process: spelling, style, secrets,
  required tags, an organisation's rules. They are configured per server and
  per type, run in stages, and gate approval unless the change is forced.

This document defines policy checks, their configuration, the checker
protocol, the seeded prosecheck checks and the failure semantics.

## Check definitions

A check is a named configuration:

```yaml
name: prose
title: Prose checks
kind: command
enabled: true
required: true
timeout: 120s
config:
  command: prosecheck
  args: ["all", "--input", "markdown"]
  format: markdown
  env: {}
```

| Member | Meaning |
| --- | --- |
| `name` | Lower-case slug, unique, immutable. |
| `title`, `description` | Display text. |
| `kind` | `builtin`, `command` or `http`. |
| `enabled` | Disabled checks do not run; their runs are shown as `skipped`. |
| `required` | A failure blocks approval. Optional failures are shown but do not. |
| `timeout` | Per-run deadline, default 120 s. |
| `config` | Kind-specific settings. |

Admins create and edit checks in the UI. Changes are audited; a check in use
cannot be deleted until it is removed from every check set.

### Builtin checks

| Name | Kind | Purpose |
| --- | --- | --- |
| `required-tags` | `builtin` | Entries of a type must carry at least one tag from a configured list or any tag. |
| `required-links` | `builtin` | Entries must have links under a configured relation. |
| `key-collisions` | `builtin` | Warn when a key value is carried by more than one entry of the type. |
| `title-unique` | `builtin` | Warn on duplicate titles within a type. |
| `render` | `builtin` | Every configured renderer and emit renders for every changed entry, with sample inputs. |

Structural rules (schema, key format, link targets, slug uniqueness) are not
builtin checks; they are structural validation and cannot be configured off.

### Command checks

A command check runs a program against a staged directory. This is the
general extension point.

### HTTP checks

An HTTP check POSTs a change document to a configured URL and reads a
response. Use it for an organisation's central policy service; it is not
needed for local checks.

## Check sets and stages

A check set is an ordered list of stages:

```yaml
name: full
title: Full report treatment
stop_on_error: true
strict: false
stages:
  - [spell, style]
  - [lint]
  - [secrets]
```

- Checks in one stage run in parallel.
- Later stages wait when `stop_on_error` is true and the previous stage had an
  error-level problem; otherwise all stages run and the results are combined.
- `strict: true` makes warnings block approval too.
- A set is global or referenced by a type.

Running a change:

1. Structural validation.
2. The global check set (if configured).
3. The type's set, unless the type sets `inherit: false`.
4. Each check's problems are tagged with the stage and check; duplicates are
   collapsed; results are sorted by stage, check and position.

The seeded sets are examples, not fixed policy:

| Set | Checks | Use |
| --- | --- | --- |
| `baseline` | `secrets`, `key-collisions` | Global: every change. |
| `full` | `spell`, `style`, `lint`, `required-tags` | Report findings and pages. |
| `commands` | `spell`, `secrets`, `required-tags` | Command cheatsheets. |
| `minimal` | (empty) | Notes that only need structure and the global set. |

The admin can edit them, create new ones and bind them to types. A missing set
blocks approval with a configuration problem.

## The command protocol

The server creates a temporary directory per check run:

```text
<tmp>/
├── change.json              the change manifest (see below)
├── entries/
│   ├── kb_01j....json       every changed entry as a kb-entry record
│   ├── kb_01j....md         its markdown render
│   └── kb_01j....txt        its text render
└── README                   a short copy of this contract
```

The checker is started with `exec.CommandContext`, no shell, `Dir` set to the
temp directory, and the configured args. The selected `format` decides which
paths are passed as arguments:

- `format: markdown` → every `entries/*.md`, sorted by ID;
- `format: text` → every `entries/*.txt`;
- `format: records` → every `entries/*.json`;
- `format: none` → no arguments; the checker reads `change.json`.

`change.json`:

```json
{
  "kind": "kb-check-input",
  "schema_version": 1,
  "change": {"id": "chg_...", "message": "...", "author": "..."},
  "types": [<kb-type>, ...],
  "entries": [<kb-entry>, ...],
  "removed": [<kb-entry>, ...]
}
```

Environment is scrubbed and set to:

- `PATH` (the server's `PATH`, so a pinned checker is found);
- `HOME` and `TMPDIR` in the temp directory;
- `LANG=C.UTF-8`, `LC_ALL=C.UTF-8`;
- `NO_COLOR=1`, `TERM=dumb`;
- variables named in `config.env_from`, copied from the server's environment
  (never from the database, so secrets do not live in the KNOWLEDGEBASE);
- `KNOWLEDGEBASE_CHECK=1`.

The checker writes report `problem` records to stdout, one JSON object per line.
It may write human logs to stderr. The server:

- accepts `problem` records and ignores other records with a warning in the
  log;
- maps `path` (one of the staged file names, or `-`) back to the entry ID;
- accepts optional `x-kb-entry` and `x-kb-field` members on a problem to
  point inside an entry; they are copied to the UI, not trusted for logic;
- caps stdout and stderr at 4 MiB each, truncating with a marker;
- records exit code, duration and the first error.

Exit codes:

| Code | Meaning |
| --- | --- |
| 0 | Ran; problems, if any, determine the result. |
| 1 | Ran; the checker found error-level problems. The problems are authoritative; the run is not a failure. |
| 3 | The check could not run (missing backend, configuration error); the run is `failed`. |
| other | Treated like 3, with the exit code in the log. |

A timeout or signal kills the whole process group and marks the run `failed`.

### Writing a checker

Any language works. A minimal bash checker:

```sh
#!/usr/bin/env bash
set -uo pipefail
for f in "$@"; do
  if grep -q 'TODO' "$f"; then
    printf '{"kind":"problem","path":"%s","line":1,"rule":"todo","level":"error","message":"TODO left in entry","command":"check-todo"}\n' "$(basename "$f")"
  fi
done
exit 0
```

Checkers must be deterministic, offline unless configured otherwise, and must
not modify the staged files. They are configured by an admin and run with the
server's privileges; the temp directory and scrubbed environment are
containment, not a security boundary. See
[14 — Security](14-security.md).

## HTTP protocol

`POST` to the configured URL with `Content-Type: application/json` and the
same `change.json` body. Optional headers come from `config.headers_from`
(environment variable names) and a static `Authorization` scheme configured
by the admin. The response:

```json
{"problems": [<problem records>]}
```

- 2xx: read `problems`; an absent/empty list means pass.
- 4xx/5xx: the run is `failed` with the status and a truncated body in the
  log.
- TLS verification is on; a custom CA can be configured per server.
- Timeout and 4 MiB response cap.

The URL is admin-configured. The server never follows a redirect to a
different host by default; redirects are disabled.

## The prosecheck preset

prosecheck is the first real checker. The image includes a pinned `prosecheck` binary
and its backends (`~/.local/share/prosecheck/backends` or `PROSECHECK_BACKENDS`). The
seed creates checks:

| Check | Command | Set |
| --- | --- | --- |
| `spell` | `prosecheck spell --input markdown <files>` | `full`, `commands` |
| `style` | `prosecheck style --input markdown <files>` | `full` |
| `lint` | `prosecheck lint --input markdown <files>` | `full` |
| `secrets` | `prosecheck secrets --input markdown <files>` | `baseline` |

Why split them instead of `prosecheck all`: a type can take spelling and secrets
but not house style, or lint without grammar. Each check's problems use
prosecheck's own rule names (`spell/SpellCheck`, `secrets/github-pat`), which the
UI shows verbatim.

The staged Markdown is the type's `markdown` renderer, so checks see what a
reader would see, including titles and field headings. Secrets are checked on
that rendered text, so a secret in a command field is still found.

If a backend is missing, prosecheck exits 3 and the run is `failed` with its
stderr; it is not silently skipped. The admin UI says which backend and the
install step.

The seeded command checks pass `PROSECHECK_BACKENDS` through `config.env_from`,
so the container's backend directory reaches prosecheck after the checker
environment is scrubbed.

## A deployment without policy checks

The slim container has no prosecheck. Rather than let every change fail on a
missing checker, the deployment turns policy checks off deliberately:
`checks.disabled: true` in the configuration or `KNOWLEDGEBASE_CHECKS_DISABLED=1` in the
environment. Structural validation is unchanged. Each change records one
`checks` run with status `skipped` and the message `policy checks are
disabled in this deployment`, then goes `ready`; a forced change records
`skipped-after-force` and applies. The server logs a warning, the UI shows a
banner, settings report the value and `/api/v1/info` adds the
`checks-disabled` capability.

This is not a fallback for a broken checker. With checks enabled, a missing
binary is still a `failed` run. The entrypoint sets the variable only when
the image has no `/usr/local/bin/prosecheck`; mounting a binary or setting
`KNOWLEDGEBASE_CHECKS_DISABLED=0` turns policy checks back on.

## Sandbox and limits

- Direct `exec`, never a shell; args are a list.
- Temp directory per run, removed afterwards; `HOME`/`TMPDIR` inside it.
- Environment allow-list; no server tokens, database paths or unrelated
  secrets.
- Timeout, process-group kill, stdout/stderr caps, problem count cap (10,000).
- The checker runs as the server user. It can read what that user can read;
  do not run untrusted checkers. Admin-only configuration is the trust
  boundary.
- Network is not blocked in v1; a checker may call an internal service. The
  HTTP kind is explicit about it.

## Admin UI

- **Checks**: list, create, edit, enable/disable, test against a chosen entry
  or the current change, view recent runs.
- **Check sets**: stage editor with drag/reorder, add checks, strict and
  stop-on-error toggles, a preview of the order.
- **Bindings**: the global set, and each type's inheritance and set.
- **Runs**: per change and a global recent-runs view with status, duration,
  problems and truncated logs. Logs are escaped; secrets are not re-rendered.

The UI cannot execute a checker against arbitrary files outside a change; the
test action stages a synthetic change from a selected entry.

## Failure semantics

| Situation | Check run | Change |
| --- | --- | --- |
| Exit 0, warnings | `warned` | `ready` unless strict |
| Exit 0, errors | `failed` | `blocked` |
| Exit 1 with problems | `failed` (content) | `blocked` |
| Exit 3 / missing binary | `failed` (infra) | `failed` |
| Timeout / signal | `failed` | `failed` |
| Disabled check | `skipped` | not counted |
| Deployment checks disabled | one `skipped` run named `checks` | `ready`; force records `skipped-after-force` and applies |
| Force | `queued-after-force` | `applied`, problems attach later |

A `failed` infrastructure run is not a content verdict; the admin sees the
difference and can fix and recheck.

## Testing

- A fake checker script for pass, warning, error, exit 3, timeout, malformed
  line, oversized output and wrong kind.
- Staged directory layout and env scrub snapshot tests.
- Problem mapping from filenames to entry IDs; unmapped paths stay
  change-level.
- Stage ordering, stop-on-error, strict, optional checks, disabled checks.
- prosecheck preset smoke test with a hand-written entry (no client data).
- HTTP checker with `httptest`: pass, problems, 500, timeout, redirect.
- Worker restart mid-check; no duplicate apply.
