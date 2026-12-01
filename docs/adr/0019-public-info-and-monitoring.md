# 0019 — Public server information and monitoring

Status: accepted (2026-12-01)

## Context

`/api/v1/info` is unauthenticated: clients use it to check compatibility and
find the sync cursor before signing in. The operations design also listed
backup state, database size and review/check counts there, which would expose
operational information to anyone who can reach the server. The implemented
endpoint already returns only compatibility and capability information.

## Decision

Keep `/api/v1/info` public and unchanged: its record contains the server name,
version, API and record schema versions, sync cursor and capabilities. Do not
add operational counts or backup details to it, even conditionally on a
bearer token. The authenticated dashboard presents the information it
already has, limited by the viewer's permissions; backup details are admin
only. The existing admin-only `/api/v1/backups` endpoint reports backup
state. Reviewers can query the existing changes API. No consolidated
monitoring endpoint is added in v0.1.

## Alternatives and consequences

- Adding counts to the public response would reveal operational state to an
  unauthenticated caller.
- Adding fields only for admins would give the same endpoint two different
  shapes and complicate caching and client expectations. A dedicated,
  authenticated monitoring endpoint can be designed later if needed.
- Dashboard change counts cover only the latest 500 visible changes and are
  not authoritative totals. Database size is the main SQLite file's size,
  excluding WAL; `/api/v1/backups` and logs remain the sources for backup
  state. The public information endpoint remains usable for login and
  compatibility checks without a credential.
