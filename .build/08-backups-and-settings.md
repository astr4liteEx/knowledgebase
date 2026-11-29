# 08 — Backups, export, import and settings

Status: in-progress
Depends on: 06, 07
Owner: agent

## Goal

Operational completeness: scheduled and manual SQLite backups with retention,
integrity and restore, JSONL export/import, application settings, and the UI
for them.

## Work

- [ ] `internal/backup`:
  - `VACUUM INTO` a temp file, `PRAGMA integrity_check`, SHA-256 sidecar,
    atomic rename, retention, manifest/list;
  - scheduler from DB settings (enabled, dir, every, keep, on_start);
  - manual trigger with a lock; last status/error/size stored;
  - optional `backup.after` command with the path, timeout 10 min, output
    logged; failure does not delete the backup;
  - download handler with `Content-Disposition`, admin only.
- [ ] `kb-server backup now|list|verify`, `kb-server restore --from <file>
      --data <dir>` (offline; refuses a running DB), `kb-server verify`.
- [ ] Pre-migration backup and a migration lock; refuse start if the
      integrity check fails.
- [ ] Export:
  - JSONL header, types, keys, live entries (records);
  - `GET /api/v1/export`, `kb-server export`;
  - deterministic order, no secrets/tokens.
- [ ] Import:
  - parse/validate header and records, dry-run report, conflict policy
    (refuse IDs/slugs), atomic apply or no-op, admin audit;
  - `POST /api/v1/import`, `kb-server import`.
- [ ] Settings:
  - DB-backed settings with defaults/validation: backup fields, check
    workers/timeouts/budget, site name (fixed "kb" in v1), limits read-only;
  - process settings remain file/env; the API marks their source;
  - audit before/after.
- [ ] Admin UI: settings page, backup list/create/download, export page,
      import dry-run + confirm, last backup warnings on dashboard.
- [ ] Tests:
  - backup while serving, verify sidecar and content;
  - restore into a fresh data dir and compare counts/a sample;
  - retention pruning;
  - hook success/failure;
  - export/import round trip preserving IDs/links;
  - conflict dry-run;
  - settings precedence and audit;
  - download authorization.

## Acceptance

- [ ] "Back up now" produces a verified snapshot, listed with size/time and
      downloadable by an admin only.
- [ ] The scheduler runs at the configured interval and prunes to `keep`.
- [ ] A restore drill into a temporary data dir produces the same record
      counts, types, keys and a sample of entries, and the server starts.
- [ ] A failed hook or a corrupt snapshot is reported, and the previous good
      backups remain.
- [ ] Export → import into an empty server round-trips current entries,
      types and keys with links intact.
- [ ] Non-admin tokens cannot reach backup/export/import/settings routes.
- [ ] `scripts/check.sh` green; backup/export goldens stable.

## Notes

- A backup is not an export and an export is not a backup. Keep both.
- The restore command is offline by design; a live restore is v1.1+.
- The backup directory must be writable by the server user; document volume
  ownership.

## References

- `.design/13-operations.md`
- `.design/09-api.md`
- `.design/03-domain-model.md`
- `docs/adr/0006-sqlite.md`
