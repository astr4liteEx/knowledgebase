# 03 — /api/v1/info does not show the monitoring fields the design lists

Type: design
Status: done
Found in: 08

`.design/13-operations.md` (Monitoring) says the dashboard and
`/api/v1/info` show the database size, the last backup, pending and blocked
changes and failed checks. Step 08 put the backup state on the dashboard,
the settings page and `GET /api/v1/backups` (admin). `/api/v1/info` is
unauthenticated, so exposing operational state there needs a decision: a
separate admin endpoint, fields only for an admin bearer token, or none.
Resolve in step 14 (hardening) and update the info golden.

## Resolution

ADR 0019 keeps `/api/v1/info` public and unchanged rather than disclosing
operational state or varying its shape by credential. Admins use the existing
backup endpoint and authenticated dashboard; no consolidated monitoring
endpoint is added in v0.1. The operations, UI, deployment and API documents
now describe the actual permissions and the dashboard's 500-change bound.
The existing info golden remains correct; a regression test checks the public
field set both anonymously and with an admin token.

## Comments
