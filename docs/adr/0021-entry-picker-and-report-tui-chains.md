# 0021 — Pick entries in knowledgebase and ship report-tui chains

Status: accepted (2026-12-03), amended 2026-12-09 and 2026-12-11

## Context

A person working in a terminal or report-tui needs to find reusable entries and
choose one without copying its ID. report-tui runs chains as terminal processes
and reads tool-supplied chains from `chains.d`.

## Decision

Add `knowledgebase entry pick`, a built-in, line-oriented, filterable menu. It uses the
same server/cache selection, pending overlay and emits as `entry get`.
Interaction uses terminal stdin and stderr; the chosen record goes to stdout,
so it works in a pipeline or a report-tui chain. Cancellation is non-zero.

Ship opt-in report-tui chains alongside knowledgebase. The import chains stage each step,
use published entries and pass the seeded emit's nested `x-kb` object through
unchanged. They require an report version that accepts nested extra members;
report v0.2.0 does not.

## Alternatives and consequences

- An fzf integration would offer fuzzy matching but add an external runtime
  dependency and complicate terminal/pipe handling. The built-in menu works
  without it; `knowledgebase entry get --json` still supports custom external pickers.
- The picker loads the selected entries before prompting, as `entry get`
  does; it is not a streaming search interface.
- The chains no longer need jq. Installing them is opt-in and does not
  overwrite an existing file.

## Amended 2026-12-11 (step 02.9)

The picker now sits behind a `Picker` seam. On a terminal it uses the embedded
`go-fuzzyfinder` UI with a preview; when that library cannot start it falls
back to the line menu. `entry pick --multi` selects several entries and
`--ids` prints the filtered IDs without a terminal. `KNOWLEDGEBASE_PICKER=line`
or `=fuzzy` forces one picker. The command reads the local database directly:
there is no server, cache or pending overlay. The chains use the same picker
and still treat a cancel as the end of the chain.
