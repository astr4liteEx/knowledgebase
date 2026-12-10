# 13 — A paged full sync can include entry tombstones

Type: design
Status: done
Found in: 14

`.design/09-api.md` and `.design/11-client-cache-and-sync.md` say a full
snapshot excludes deleted-entry tombstones. `store.Sync` detects a full
snapshot only when `since=0`; after the first page the client supplies the
returned cursor, and the next request includes deleted entries whose
sequence is greater than that cursor. Thus `knowledgebase sync --full` can populate
entry tombstones and count them as deletions, depending on the batch size.
Definition tombstones are deliberately included in full sync after issue 09;
this issue concerns entry tombstones only.

Reproduced with seeded types and keys, one entry added and removed, and
`store.Sync` paged from cursor 0 with a limit of 1: the continuation returned
the deleted entry.

## Resolution

ADR 0008 now records the existing, intentional continuation semantics. Each
batch is consistent, but a paged full sync is not a single point-in-time
snapshot. Only the initial `since=0` batch omits entry tombstones; later
delta batches may include them. Suppressing continuation tombstones could
lose a deletion committed after an earlier batch had cached that entry.

Store tests cover both historical tombstones and deletion between batches;
CLI tests exercise the same deletion in a running full sync and after an
interrupted full sync resumes. The final cursor prevents a no-change follow-up
from reporting the tombstone again. API, CLI and cache design documents and
help describe the contract; no API compatibility change was required.
