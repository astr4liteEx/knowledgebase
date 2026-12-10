# 0027 — Product aliases are software lifecycle reference data

Status: accepted (2026-12-09)

## Context

Scanners and inventories name products in their own vocabulary. The
cross-tool snapshot's checker carried two small tables that mapped those names
to the software dataset: one from a scanner product name to an endoflife.date
product ID, and one from a CPE product key to the one the source lists. The
same knowledge is useful to every tool that asks knowledgebase, and a copy in each tool
would drift.

## Decision

Keep product aliases in knowledgebase-server as reference data, alongside the cached
endoflife.date dataset. The built-in aliases are seeded from
`seed/lifecycle-aliases.yaml` into the `lifecycle_aliases` table when the
server is initialised or seeded. They are not entries, have no revisions, and
are never synced or exported, for the same reasons as the dataset itself.

The software lifecycle matcher resolves a product query against canonical
product IDs first, then local product aliases, case-insensitively after white
space is collapsed. It resolves a CPE query against source CPE identifiers and
local CPE aliases. An alias whose product or CPE target is absent from the
current source dataset is ignored rather than inventing a product. An answer
says `match.product: exact-alias` or `exact-cpe-alias` when an alias resolved
it; an unknown alias is `not-found`.

Structured queries accept product aliases in the `product` field. A query
still supplies exactly one of `product` or `cpe`, and the existing checks for
addresses, host names, control characters and length apply to aliases too.

## Alternatives

- **Keep the tables in assetcycle.** Rejected: the data is product knowledge,
  not checker policy, and another consumer would need another copy.
- **Copy the tables into every tool.** Rejected: the copies would drift and
  hide which one decided a verdict.
- **Put aliases only in the fetched source dataset.** Rejected: endoflife.date
  does not publish these local scanner names, so a refresh would lose them.
- **Fuzzy or vendor-stripping name matching.** Rejected: it guesses, can join
  different products and cannot explain why an answer was exact.
- **Accept aliases in the plain hardware model lookup.** Rejected: that path
  searches eol.network and has different matching semantics; this decision is
  only for the software dataset.

## Consequences

- assetcycle and other callers send the scanner's own product name or CPE and
  let knowledgebase resolve it; they carry no alias table.
- An operator can change a built-in alias only by changing the seed and
  reseeding; there is no admin editor in this version.
- The answer vocabulary grows by two exact match values; existing canonical
  answers do not change.
- The source dataset remains authoritative. Aliases are additive names and
  never supply lifecycle dates of their own.
