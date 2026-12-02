# 13 — A paged full sync can include entry tombstones

Type: design
Status: todo
Found in: 14

`.design/09-api.md` and `.design/11-client-cache-and-sync.md` say a full
snapshot excludes deleted-entry tombstones. `store.Sync` detects a full
snapshot only when `since=0`; after the first page the client supplies the
returned cursor, and the next request includes deleted entries whose
sequence is greater than that cursor. Thus `kb sync --full` can populate
entry tombstones and count them as deletions, depending on the batch size.
Definition tombstones are deliberately included in full sync after issue 09;
this issue concerns entry tombstones only.

Reproduced with seeded types and keys, one entry added and removed, and
`store.Sync` paged from cursor 0 with a limit of 1: the continuation returned
the deleted entry. Decide whether full-sync continuations need an explicit
snapshot mode or whether the design should accept this behaviour. Preserve
resumption, backward compatibility and correctness when entries change or
are deleted while pages are being fetched; add store and CLI tests for both
paged and interrupted full syncs.
