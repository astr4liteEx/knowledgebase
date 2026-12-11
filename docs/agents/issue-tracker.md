# Issue tracker: .build (historical)

> `.build/` records the pre-rehaul server/client build. It is kept as history;
> current work follows the reviewed plan in the coordinator repository. Do not
> claim or reopen these steps as current work.

Issues and implementation steps for the pre-rehaul repository lived as Markdown
files in `.build/`. This replaced the `.scratch/` convention used by the sibling
tools: the design and the plan were reviewed, shared and kept in git.

## Layout

- One step per file: `.build/NN-<slug>.md`, numbered from `01`.
- The index and status table: `.build/README.md`.
- Issues found while building: `.build/issues/NN-<slug>.md`, numbered in
  their own sequence.
- The design is in `.design/`; the steps link to it rather than restating it.

## Status

Each step starts with:

```text
Status: todo
Depends on: 03, 04
Owner: -
```

Status is one of:

- `todo` — not started, or waiting on a dependency.
- `in-progress` — claimed by an agent or person.
- `blocked` — waiting on a decision or another step; say why in `## Notes`.
- `done` — acceptance criteria met and committed.

## Claiming and completing

1. Set `Status: in-progress`, put a name in `Owner`, and commit that alone.
2. Only claim a step whose `Depends on` steps are `done`.
3. Work through the checklist. Add notes rather than rewriting the design in
   the step file; if the design is wrong, change `.design` and its ADR.
4. Run the acceptance commands. They are the definition of done.
5. Set `Status: done`, tick the acceptance boxes, update the table in
   `.build/README.md`, and commit the implementation with the step update.

## Issues

An issue is a discovered problem that is not part of the current step:

```text
# 03 — A short title
Type: bug | design | task
Status: todo
Found in: 07
```

Append comments under `## Comments`, like the sibling trackers. Resolve by
making the fix part of a step or a new numbered step, not by silently widening
the current one.
