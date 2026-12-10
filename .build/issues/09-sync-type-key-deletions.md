# 09 — Sync never tells a client that a type or key definition was deleted

Type: design
Status: done
Found in: 10

`DELETE /api/v1/types/{name}` and `DELETE /api/v1/keys/{name}` remove the
row (`internal/store/types.go`), and `GET /api/v1/sync` only carries rows
with `updated_seq > since` plus entry tombstones. A client that synced a type
or key definition keeps it after the server deletes it, until `knowledgebase sync
--full` or `knowledgebase cache clear`: `knowledgebase type get --offline` still lists it, and
completion still offers it. Both deletions need the definition unused, so no
cached entry refers to it, but the stale definition is still wrong.

Options: give deletions a sequence and send `deleted_types` and
`deleted_keys` tombstones in the sync response (additive to `/api/v1`, with
the store keeping a small tombstone table); or have `knowledgebase sync` compare the
full type and key lists, which are small, after the delta. Decide with step
14 (hardening), update `.design/09-api.md` and `.design/11-client-cache-and-sync.md`,
and add a sync test that deletes a type.

## Resolution

Step 14 adds sequenced type/key deletion tombstones to the sync API and
cache. Deletions advance the cursor and emit live invalidations; recreated
names replace the tombstone with a newer definition. Full sync includes
current definition tombstones too, protecting caches that only had an online
read-through. Client tombstones reject stale concurrent batches and reads.

The server migration backfills still-deleted names from the audit log at new
sequences. A cache migrated from an older client with definitions requires
one `knowledgebase sync --full` to remove previously missed deletions; pending changes
survive and a failed first batch does not clear the requirement. Stop older
knowledgebase processes sharing a cache before migrating it. A new client warns when a
server does not advertise `sync-definition-tombstones`; older clients must be
upgraded. ADR 0008 and the sync/API/CLI documents record these choices.

Tests cover server migration, pagination, API compatibility, live events,
read-through, recreation, stale batches, invalid input, cache migration,
interrupted reset, old servers and two concurrent sync watchers.

## Comments
