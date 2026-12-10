# 0025 — Match passes upstream problems

Status: accepted (2026-12-09)

## Context

`knowledgebase match` converts input records or values into entries and their projections.
Dropping an upstream error as a missing key hides it from a downstream writer,
which could then act on an incomplete input. The chain convention requires
converters to pass problems on while reporting their own result in their exit
status.

## Decision

Recognise JSON `problem` records before extracting keys, in records and values
mode. Pass each original line unchanged after the good output records, even
under `--dedupe` or `--quiet`. Problems do not determine a source's detected
input mode, become matched inputs, or count as knowledgebase's own errors or warnings.
An upstream error alone therefore does not change the exit status, even under
`--strict`; knowledgebase's own failures and strict warnings still do. A downstream writer
can inspect the passed-through error and refuse to change state.

All other input records remain data for matching, not pass-through output.
An upstream problem already read is retained even if a later lookup fails.
