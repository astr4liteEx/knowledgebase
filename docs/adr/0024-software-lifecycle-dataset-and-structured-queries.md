# 0024 — Software lifecycle dataset and structured queries

Status: accepted (2026-12-08)

## Context

Inventory tools need reusable software and operating-system lifecycle
evidence, but should retain scan details and asset associations themselves.
eol.network's API covers hardware, not software. endoflife.date offers a
complete API v1 dataset including product identifiers, release cycles,
lifecycle phases and labels.

## Decision

Add a separately enabled endoflife.date source, fetched by knowledgebase-server as a
complete dataset. Validate its supported major schema and the fields used
before atomically replacing one persistent shared cache. Fetch on demand,
no more often than every seven days after success; serve the old dataset as
stale when refresh fails. Bound requests and response size, serialize refresh,
honour Retry-After and back off. The provider receives no inventory queries.

Add opt-in `kb-lifecycle-query` and `kb-lifecycle-answer` JSON Lines records.
The client retains opaque query IDs and sends only allowlisted identifiers to
the authenticated server. It gives each query its own answer, even duplicates
and failures. Existing `kb-lifecycle` records and the plain-model command
remain unchanged.

Products match by canonical source ID or an unambiguous exact source CPE
mapping. Literal CPE version conflicts are errors; qualifiers that the source's
generic mapping cannot establish are ambiguous. Releases match by exact cycle,
exact latest version or a delimited cycle prefix. Competing or overly broad
cycles are ambiguous; candidates are not lifecycle evidence for the asset.
Dates, source phase labels and null/false/absent values are kept distinct.
Nothing infers support or vulnerability from missing data or a newer version.

These records are reference data, not entries. They do not change the
review pipeline, entry store or single-writer rule. See
[`docs/lifecycle.md`](../lifecycle.md) for the full contract and limits.
