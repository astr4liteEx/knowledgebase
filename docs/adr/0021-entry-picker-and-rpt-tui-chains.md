# 0021 — Pick entries in kb and ship rpt-tui chains

Status: accepted (2026-12-03)

## Context

A person working in a terminal or rpt-tui needs to find reusable entries and
choose one without copying its ID. rpt-tui runs chains as terminal processes
and reads tool-supplied chains from `chains.d`.

## Decision

Add `kb entry pick`, a built-in, line-oriented, filterable menu. It uses the
same server/cache selection, pending overlay and emits as `entry get`.
Interaction uses terminal stdin and stderr; the chosen record goes to stdout,
so it works in a pipeline or a rpt-tui chain. Cancellation is non-zero.

Ship opt-in rpt-tui chains alongside kb. The import chains stage each step,
use published entries and preserve the seeded emit's ID and slug as flat
`x-kb-id` and `x-kb-slug` fields, alongside the complete original object as
JSON text in `x-kb-json`. The conversion avoids an rpt v0.2.0 crash when it
imports nested `x-kb` objects.

## Alternatives and consequences

- An fzf integration would offer fuzzy matching but add an external runtime
  dependency and complicate terminal/pipe handling. The built-in menu works
  without it; `kb entry get --json` still supports custom external pickers.
- The picker loads the selected entries before prompting, as `entry get`
  does; it is not a streaming search interface.
- rpt-tui chains require jq for compatibility conversion. A conflicting
  flat provenance field is refused rather than overwritten. Installing the
  chains is opt-in and does not overwrite an existing file.
