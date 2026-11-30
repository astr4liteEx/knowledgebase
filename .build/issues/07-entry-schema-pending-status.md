# 07 — The kb-entry schema refuses the pending overlay's marks

Type: design
Status: todo
Found in: 09

`.design/11-client-cache-and-sync.md` (Pending overlay) and
`.design/06-correlation-and-matching.md` mark an entry from the client's own
open change with `"status":"pending"` and a `pending_change` member, and step
09's entry table and entry detail view show both. `schema/kb-entry.schema.json`
allows `status` to be only `published` or `deleted`, so every pending entry kb
prints would fail its own schema. Step 09's golden test found it: it validates
the records kb prints against `schema/`.

Decide in step 10 or 11, which build the overlay: add `pending` to the enum
and describe `pending_change` (and the cache's `unknown` state for a change
the server no longer has), or mark pending entries with an `x-kb-` member and
leave `status` to the server. Change the schema, the domain golden and the
design together.

## Comments
