# 04 — kb-server token commands write beside a running server

Type: task
Status: todo
Found in: 08

Step 08 added the data directory lock: `init`, `restore` and `import` refuse
to run beside a server. `token create` and `token revoke` still write the
database without the lock (SQLite's own locking keeps that safe), because
operators may create a token with `docker exec` while the server runs. They
refuse a schema that needs a migration. Decide whether they should take the
lock (and point at the API and UI instead) to honour the single-writer rule
fully, and document the answer in `.design/13-operations.md`.

## Comments
