# 0018 — Search options and explicit UI preferences

Status: proposed; not implemented.

## Context

The owner selected live updates when other people change entries, rather
than choosing a new type-ahead search as the real-time requirement. Saved
views, richer search, theme preferences and keyboard navigation are useful
subsequent additions. ADR 0013 chose dark by default with a light toggle.

## Proposed decision

Keep the existing query contract by default; add explicit, bounded options
for prefix/relevance search, safe snippets, filters and account-owned saved
views. Test online and offline semantics and make the non-FTS fallback
honest. Any global suggestion dropdown is optional and permission-filtered,
not a prerequisite for live updates.

After the first release, offer Auto/Dark/Light. Auto follows the operating
system, explicit existing saved dark/light choices remain unchanged, and
no-JavaScript behaviour is documented. Add accessible keyboard shortcuts
without taking keys from inputs or assistive technology. This would amend
ADR 0013 only when [step 20](../../.build/20-search-and-ui.md) ships.

## Alternatives and consequences

- Changing default search semantics now risks scripts and offline parity.
  Explicit new options permit a measured migration.
- Saved views may reveal queries, so they belong to an account and obey
  normal authorization. Search text and snippets must be escaped and bounded.
- Auto changes the first-visit appearance for users with a light system
  preference; it is deferred and must not overwrite an existing preference.
