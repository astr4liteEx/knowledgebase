# 04 — knowledgebase-server token commands write beside a running server

Type: task
Status: done
Found in: 08

Step 08 added the data directory lock: `init`, `restore` and `import` refuse
to run beside a server. `token create` and `token revoke` still write the
database without the lock (SQLite's own locking keeps that safe), because
operators may create a token with `docker exec` while the server runs. They
refuse a schema that needs a migration. Decide whether they should take the
lock (and point at the API and UI instead) to honour the single-writer rule
fully, and document the answer in `.design/13-operations.md`.

## Resolution

Step 14 requires `token create` and `token revoke` to hold the data
directory lock, and directs operators to the admin UI or API while the
server runs. `token list` uses a genuinely read-only connection. All token
commands require an existing, current-schema database. ADR 0006 and the
operations, API and security designs describe the decision. Tests cover a
held lock and a running server, no writes from listing, missing and old
schemas, lock release after errors, and successful offline operations.

## Comments
