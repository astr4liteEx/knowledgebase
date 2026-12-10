# Checks

![Review queue, checks and approval](demo/admin.gif)

The review pipeline has two layers. **Structural validation** makes the data
coherent: schemas, field types, key formats, link targets, slug uniqueness and
required values. It always runs, and force cannot skip it. **Policy checks**
judge content and process: spelling, house style, secrets, required tags and
an organisation's own rules. Admins configure them per server and per type.

The full model is in [`.design/08-checks.md`](../.design/08-checks.md).

## A check definition

```yaml
name: prose
title: Prose checks
kind: command
enabled: true
required: true
timeout: 120s
config:
  command: prosecheck
  args: ["lint", "--input", "markdown"]
  format: markdown
  env: {}
  env_from: [PROSECHECK_BACKENDS]
```

| Member | Meaning |
| --- | --- |
| `name` | Lower-case slug, unique and immutable |
| `title`, `description` | Display text |
| `kind` | `builtin`, `command` or `http` |
| `enabled` | A disabled check records one `skipped` run |
| `required` | A failure blocks approval; an optional failure is shown but does not |
| `timeout` | Per-run deadline, default 120s |
| `config` | Kind-specific settings |

Built-ins:

| Name | Purpose |
| --- | --- |
| `required-tags` | At least one tag from a configured list, or any tag |
| `required-links` | Links under a configured relation |
| `key-collisions` | Warn when a key value is carried by more than one entry of the type |
| `title-unique` | Warn on duplicate titles within a type |
| `render` | Every renderer and emit renders for every changed entry |

Command checks run a program against staged files. HTTP checks POST the
change document to an internal policy service. Admins create and edit checks
in **Admin → Checks**; a check in use cannot be deleted until every set drops
it.

## Check sets and stages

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

- Checks in one stage run in parallel, up to `checks.workers`.
- With `stop_on_error: true`, later stages do not run after an error-level
  problem; otherwise every stage runs and the results combine.
- `strict: true` makes warnings block approval too.
- A set is global or named by a type.

A change runs structural validation, then the global set, then the type's set
unless the type sets `inherit: false`. Problems carry their stage and check
name; duplicates collapse and results sort by stage, check and position.

The seeded sets are examples, not policy:

| Set | Checks | Use |
| --- | --- | --- |
| `baseline` | `secrets`, `key-collisions` | Every change |
| `full` | `spell`, `style`, `lint`, `required-tags` | Report findings and pages |
| `commands` | `spell`, `secrets`, `required-tags` | Command cheatsheets |
| `minimal` | (empty) | Notes that need only structure and the global set |

## The seeded prosecheck preset

The full image bundles the pinned `prosecheck` release and its backends. The
schema and names are prosecheck's; `knowledgebase` only runs them:

| Check | Command | Set |
| --- | --- | --- |
| `spell` | `prosecheck spell --input markdown <files>` | `full`, `commands` |
| `style` | `prosecheck style --input markdown <files>` | `full` |
| `lint` | `prosecheck lint --input markdown <files>` | `full` |
| `secrets` | `prosecheck secrets --input markdown <files>` | `baseline` |

The staged Markdown is the type's `markdown` renderer, so a secret in a
command field is still found. The checks pass `PROSECHECK_BACKENDS` through
`config.env_from`, because the checker environment is otherwise scrubbed. A
missing backend makes prosecheck exit 3 and the run `failed`; it is never silently
skipped. `prosecheck setup` installs the pinned backends, and the image runs it at
build time.

## The command protocol

For each run the server creates a temporary directory and stages every
changed entry:

```text
<tmp>/
├── change.json              the change manifest
├── entries/
│   ├── kb_01j....json       each changed entry as a kb-entry record
│   ├── kb_01j....md         its Markdown render
│   └── kb_01j....txt        its text render
└── README                   the contract, in short
```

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

The checker runs directly, never through a shell, with `Dir` set to the
temporary directory. `config.format` selects the paths passed as arguments:

| Format | Arguments |
| --- | --- |
| `markdown` | every `entries/*.md`, sorted by ID |
| `text` | every `entries/*.txt` |
| `records` | every `entries/*.json` |
| `none` | no arguments; the checker reads `change.json` |

The environment is limited to `PATH`, `HOME` and `TMPDIR` inside the
temporary directory, `LANG`/`LC_ALL=C.UTF-8`, `NO_COLOR=1`, `TERM=dumb`,
`KNOWLEDGEBASE_CHECK=1`, the literal values in `config.env`, and variables named in
`config.env_from` copied from the server's environment. `env_from` is the
only way to pass a secret to a checker; do not store secrets in the database.

The checker writes report `problem` records to stdout, one JSON object per line,
and logs to stderr. The server maps a problem's `path` back to the staged
file and entry, accepts optional `x-kb-entry` and `x-kb-field`, caps each
stream at 4 MiB and 10,000 problems, and records exit code and duration.

| Exit | Meaning |
| --- | --- |
| 0 | Ran; problems decide the result |
| 1 | Ran and found error-level problems; the problems are authoritative |
| 3 | Could not run (missing backend, bad configuration); the run is `failed` |
| other | Treated like 3, with the code in the log |

A timeout or signal kills the process group and marks the run `failed`.

### A minimal checker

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

Checkers must be deterministic, must not modify the staged files and should
be offline unless their job needs the network. They run as the server user,
so they can read what that user can read; the temporary directory and
scrubbed environment are containment, not a security boundary. Configure only
checkers you trust.

## HTTP checks

An HTTP check sends the same `change.json` to a configured URL with
`Content-Type: application/json`. Optional headers come from
`config.headers_from` and a static `Authorization` scheme. The response is:

```json
{"problems": [<problem records>]}
```

A 2xx with no problems passes. A 4xx/5xx marks the run `failed` with the
status and a truncated body. TLS verification is on; redirects to another
host are not followed. Use HTTP checks for a central policy service, not for
a local script.

## Deployments with checks disabled

A deployment can turn policy checks off on purpose, for example the slim
image, which has no prosecheck. Set `checks.disabled: true` in the server
configuration, or `KNOWLEDGEBASE_CHECKS_DISABLED=1` in the environment. Structural
validation still runs. Every change records one `checks` run with status
`skipped` and the message `policy checks are disabled in this deployment`,
then goes `ready`; a forced change records `skipped-after-force` and applies.

The server logs a warning at startup, the admin UI shows a banner,
`GET /api/v1/settings` reports `checks.disabled` as `true`, and
`GET /api/v1/info` adds the `checks-disabled` capability. The client can use
that capability to explain why a change went ready without a real check.

This is a deliberate deployment setting, not a fallback. A missing checker in
a deployment with checks enabled is still a `failed` run. To re-enable checks
in a slim container, mount a compatible `prosecheck` and its backends, set
`KNOWLEDGEBASE_CHECKS_DISABLED=0`, and restart. See
[`deployment.md`](deployment.md).

## Failure semantics

| Situation | Run | Change |
| --- | --- | --- |
| Exit 0, warnings | `warned` | `ready`, unless strict |
| Exit 0, errors | `failed` | `blocked` |
| Exit 1 with problems | `failed` (content) | `blocked` |
| Exit 3 or a missing binary | `failed` (infrastructure) | `failed` |
| Timeout or signal | `failed` | `failed` |
| Disabled check | `skipped` | Not counted |
| Force | `queued-after-force` | `applied`; policy problems attach later |
| Deployment checks disabled | `skipped` | `ready` |

An infrastructure failure is not a content verdict. Fix the checker and run
`knowledgebase change recheck`.

## Limits and safety

- Direct `exec`, never a shell; arguments are a list.
- One temporary directory per run, removed afterwards.
- `HOME` and `TMPDIR` inside that directory.
- Environment allow-list; no server token, database path or unrelated secret.
- Timeout, process-group kill, 4 MiB stdout and stderr caps, problem cap.
- The checker runs as the server user. Network access is not blocked in v1;
  the HTTP kind is the explicit way to call another service.

## Admin tasks

- **Checks:** list, create, edit, enable or disable, and test against a chosen
  entry or the current change.
- **Check sets:** add, reorder and remove stages, set `strict` and
  `stop_on_error`, preview the order.
- **Bindings:** the global set and each type's inheritance and set.
- **Runs:** per change, and a recent-runs view with status, duration,
  problems and truncated logs. Logs are escaped; secrets are not re-rendered.

The test action stages a synthetic change from a selected entry. It cannot
point a checker at arbitrary files.

## Troubleshooting

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| `prosecheck: <backend> not found` | The backend is missing or `PROSECHECK_BACKENDS` is not passed | Run `prosecheck setup`; add `env_from: [PROSECHECK_BACKENDS]` to the check |
| `checker exited 3` | The checker could not start or a backend failed | Read the run's stderr in the admin UI; test the command by hand |
| A change is `blocked` with warnings | The set is `strict` | Fix the warning or change the set |
| Checks never run in a slim image | `checks.disabled` is on | Mount prosecheck and set `KNOWLEDGEBASE_CHECKS_DISABLED=0` |
| A custom checker sees no files | `format: none` or wrong `format` | Use `markdown`, `text` or `records` |
