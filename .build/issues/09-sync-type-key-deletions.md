# 09 — Sync never tells a client that a type or key definition was deleted

Type: design
Status: todo
Found in: 10

`DELETE /api/v1/types/{name}` and `DELETE /api/v1/keys/{name}` remove the
row (`internal/store/types.go`), and `GET /api/v1/sync` only carries rows
with `updated_seq > since` plus entry tombstones. A client that synced a type
or key definition keeps it after the server deletes it, until `kb sync
--full` or `kb cache clear`: `kb type get --offline` still lists it, and
completion still offers it. Both deletions need the definition unused, so no
cached entry refers to it, but the stale definition is still wrong.

Options: give deletions a sequence and send `deleted_types` and
`deleted_keys` tombstones in the sync response (additive to `/api/v1`, with
the store keeping a small tombstone table); or have `kb sync` compare the
full type and key lists, which are small, after the delta. Decide with step
14 (hardening), update `.design/09-api.md` and `.design/11-client-cache-and-sync.md`,
and add a sync test that deletes a type.

## Comments
