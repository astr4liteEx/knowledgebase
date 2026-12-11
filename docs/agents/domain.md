# Domain docs

How agents should consume this repository's domain documentation.

## Before exploring

Read:

- `README.md` and `GLOSSARY.md` at the repository root.
- `docs/adr/` — the decisions that are expensive to reverse, especially ADRs
  0028–0031 for the solo core.
- The guide under `docs/` for the area being changed.
- `.design/` and `.build/` only as historical pre-rehaul records. They describe
  the removed server/client product, not current behaviour.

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
