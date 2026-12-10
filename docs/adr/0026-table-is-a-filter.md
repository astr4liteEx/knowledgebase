# 0026 — Table is a filter

Status: accepted (2026-12-09)

## Context

`knowledgebase table` makes a record stream readable on a terminal and passes it on
unchanged otherwise. Treating an upstream error as knowledgebase's own error makes an
otherwise successful pass-through return 1. Terminal problem diagnostics also
count toward the command's exit status, so changing only the pipe path would
make the result depend on the output device.

## Decision

Describe `knowledgebase table` as a filter. It passes input records, including problems,
unchanged in order when output is piped or `--json` is given. On a terminal it
draws records and shows upstream problems on stderr, including them in the
displayed totals. Upstream problems are not knowledgebase's own findings and do not
affect its exit status, including with `--strict`. Malformed lines and other
failures found by the command still affect its exit status.

The same role is recommended for `report table`. Use `pipefail` or inspect the
problem records when the pipeline must also report its producer's failure:
a filter cannot know its predecessor's exit status.

## Alternatives

Calling the command a renderer could justify exiting 1 on an upstream error,
but it hides which stage failed and treats an unchanged record stream as a
sink. Assigning a different role on a terminal makes the description and
failure status depend on presentation. Neither is chosen.
