# Domain docs

How agents should consume this repository's domain documentation.

## Before exploring

Read:

- `GLOSSARY.md` at the repository root.
- `docs/adr/` — the decisions that are expensive to reverse.
- `.design/README.md` — the decision register and reading order.
- The design document for the area being changed. The `.build/` step names
  the relevant documents.

## Vocabulary

Use the glossary's terms in code, docs, records, issue titles and test names.
If a concept is missing, either it is invented language (reconsider) or the
glossary needs a term. Add the term in the same change that introduces it.

## Conflicts

If a change contradicts an ADR, say so explicitly rather than silently
overriding it:

> _Contradicts ADR-0003 (entry writes are changes), but worth reopening
> because…_

A reversal marks the ADR `Status: superseded`, leaves its text in place and
adds a new ADR. An amendment is an `## Amended YYYY-MM-DD` section.
