# 03 — /api/v1/info does not show the monitoring fields the design lists

Type: design
Status: todo
Found in: 08

`.design/13-operations.md` (Monitoring) says the dashboard and
`/api/v1/info` show the database size, the last backup, pending and blocked
changes and failed checks. Step 08 put the backup state on the dashboard,
the settings page and `GET /api/v1/backups` (admin). `/api/v1/info` is
unauthenticated, so exposing operational state there needs a decision: a
separate admin endpoint, fields only for an admin bearer token, or none.
Resolve in step 14 (hardening) and update the info golden.

## Comments
