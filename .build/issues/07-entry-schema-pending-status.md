# 07 — The kb-entry schema refuses the pending overlay's marks

Type: design
Status: done
Found in: 09

`.design/11-client-cache-and-sync.md` (Pending overlay) and
`.design/06-correlation-and-matching.md` mark an entry from the client's own
open change with `"status":"pending"` and a `pending_change` member, and step
09's entry table and entry detail view show both. `schema/kb-entry.schema.json`
allows `status` to be only `published` or `deleted`, so every pending entry knowledgebase
prints would fail its own schema. Step 09's golden test found it: it validates
the records knowledgebase prints against `schema/`.

Decide in step 10 or 11, which build the overlay: add `pending` to the enum
and describe `pending_change` (and the cache's `unknown` state for a change
the server no longer has), or mark pending entries with an `x-kb-` member and
leave `status` to the server. Change the schema, the domain golden and the
design together.

## Comments

- Resolved in step 11: `schema/kb-entry.schema.json` adds `pending` to the
  status enum and describes `pending_change`; `internal/domain` has
  `StatusPending`, and `ValidateChange` refuses a change that carries it, so
  the server can never store an overlay mark. `schema/kb-change.schema.json`
  also allows the client-only `unknown` status. The domain golden holds a
  pending view, and `.design/03` and `11` say the server stores and accepts
  published entries only.
