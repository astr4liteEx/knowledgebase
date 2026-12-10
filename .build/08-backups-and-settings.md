# 08 — Backups, export, import and settings

Status: done
Depends on: 06, 07
Owner: agent

## Goal

Operational completeness: scheduled and manual SQLite backups with retention,
integrity and restore, JSONL export/import, application settings, and the UI
for them.

## Work

- [x] `internal/backup`:
  - `VACUUM INTO` a temp file, `PRAGMA integrity_check`, SHA-256 sidecar,
    atomic rename, retention, manifest/list;
  - scheduler from DB settings (enabled, dir, every, keep, on_start);
  - manual trigger with a lock; last status/error/size stored;
  - optional `backup.after` command with the path, timeout 10 min, output
    logged; failure does not delete the backup;
  - download handler with `Content-Disposition`, admin only.
- [x] `knowledgebase-server backup now|list|verify`, `knowledgebase-server restore --from <file>
      --data <dir>` (offline; refuses a running DB), `knowledgebase-server verify`.
- [x] Pre-migration backup and a migration lock; refuse start if the
      integrity check fails.
- [x] Export:
  - JSONL header, types, keys, live entries (records);
  - `GET /api/v1/export`, `knowledgebase-server export`;
  - deterministic order, no secrets/tokens.
- [x] Import:
  - parse/validate header and records, dry-run report, conflict policy
    (refuse IDs/slugs), atomic apply or no-op, admin audit;
  - `POST /api/v1/import`, `knowledgebase-server import`.
- [x] Settings:
  - DB-backed settings with defaults/validation: backup fields, check
    workers/timeouts/budget, site name (fixed "knowledgebase" in v1), limits read-only;
  - process settings remain file/env; the API marks their source;
  - audit before/after.
- [x] Admin UI: settings page, backup list/create/download, export page,
      import dry-run + confirm, last backup warnings on dashboard.
- [x] Tests:
  - backup while serving, verify sidecar and content;
  - restore into a fresh data dir and compare counts/a sample;
  - retention pruning;
  - hook success/failure;
  - export/import round trip preserving IDs/links;
  - conflict dry-run;
  - settings precedence and audit;
  - download authorization.

## Acceptance

- [x] "Back up now" produces a verified snapshot, listed with size/time and
      downloadable by an admin only. (`TestBackupAPIAndDownload`,
      `TestUIBackupNowStatusAndDownload`, `TestSnapshotWhileServing`,
      `TestMaintenanceRoutesNeedAdmin`)
- [x] The scheduler runs at the configured interval and prunes to `keep`.
      (`TestSchedulerRunsAtIntervalAndPrunes`, `TestPruneKeepsNewestAndPreMigration`)
- [x] A restore drill into a temporary data dir produces the same record
      counts, types, keys and a sample of entries, and the server starts.
      (`TestRestoreDrill`; also run by hand with the built binary on
      2026-11-29, relative paths included)
- [x] A failed hook or a corrupt snapshot is reported, and the previous good
      backups remain. (`TestHookFailureKeepsBackupAndWarns`,
      `TestVerifyFindsCorruptionAndMismatch`,
      `TestFailedBackupIsRecordedAndRetriedSooner`, `TestBackupFailureBanner`)
- [x] Export → import into an empty server round-trips current entries,
      types and keys with links intact. (`TestExportImportRoundTrip` compares
      the re-export byte for byte, revisions included; `TestExportImportAPI`,
      `TestExportImportCommands`, `TestImportChunksAndLinksAcrossChanges`)
- [x] Non-admin tokens cannot reach backup/export/import/settings routes.
      (`TestMaintenanceRoutesNeedAdmin`, `TestUIBackupNowStatusAndDownload`,
      `TestUIPermissions`)
- [x] `scripts/check.sh` green; backup/export goldens stable.
      (`internal/transfer/testdata/golden/export.jsonl`,
      `internal/server/testdata/golden/backups.json` and `settings.json`)

## Notes

- A backup is not an export and an export is not a backup. Keep both.
- The restore command is offline by design; a live restore is v1.1+.
- The backup directory must be writable by the server user; document volume
  ownership.

### Implementation notes

- Packages: `internal/backup` (names, snapshot, verify, list, prune, hook,
  scheduler), `internal/transfer` (export writer, import reader),
  `internal/settings` (layers, validation, sources), `internal/datalock`
  (the data directory flock). `internal/store` keeps every connection: open
  modes (`OpenWith` with `BeforeMigrate` or `NoMigrate`, `OpenReadOnly`),
  `VacuumInto`, `IntegrityCheck`, `CheckFile` (immutable open of a static
  file), `Counts`, the backup status, `Export` (one read transaction) and
  `Import` (one write transaction).
- Backup status (last attempt, last success) is JSON in `meta`, not a new
  table, so this step adds no migration. The pre-migration path is proven
  with a fake later migration through the store's `migrations` test seam.
- A backup file is `kb-<time>.sqlite` plus a `sha256sum`-format sidecar;
  pre-migration backups are `kb-<time>-pre-migration-<from>-to-<to>.sqlite`
  and retention never deletes them. Downloads only serve a regular file whose
  name matches, and set `X-KNOWLEDGEBASE-SHA256`.
- The scheduler's next run is one interval after the last attempt (or the
  server's start), an hour after a failure; settings changes wake it. UI and
  API backups run in the background (`?wait=1` waits) and the settings page
  polls. `knowledgebase-server backup now` writes nothing to the database, so it records
  no status or audit row; its stdout is the backup path.
- Import is changes of at most 500 add ops in one transaction, approved by
  the importing admin, marked `x-kb-import`, with structural validation and
  no policy checks. ADR 0003 has the amendment. Entries keep their
  timestamps, so revisions and re-exports match the source. Identical types
  and keys are left alone; differing ones, and existing IDs or slugs
  (tombstones included), refuse the import. The dry run validates without
  writing. The UI keeps an upload in memory for 30 minutes, for its uploader.
- Settings: application settings over the file layer, with sources reported
  by the API and the UI; the form saves only changed values and can reset a
  database value. `backup.after` stays file-only because it runs a command.
  The file's `backup` and `checks` values now obey the same ranges.
- The checks settings apply live. `checks.workers` is a gate shared by every
  change, replacing the per-stage constant: before, two change workers with
  two checks per stage could run four checks at once.
- The data directory lock (ADR 0006 amendment): `serve` holds it; `init`,
  `restore` and `import` refuse beside a server; read-only commands run
  beside it. `serve` refuses a database that fails `PRAGMA integrity_check`.
- Fixed on the way: a relative database path (the default `data_dir: ./data`)
  built a `file://data/...` URI that SQLite refused; the store now makes
  paths absolute. The import upload is the first multipart form, and
  `readForm` now parses it (ParseForm skips multipart bodies, so the CSRF
  field was lost).
- A headless Chromium pass over the new pages found no CSP violation; see
  `docs/admin-ui-checklist.md`.
- Out of scope and filed: `.build/issues/01`–`05` (request log IDs, the
  example configuration's limits, monitoring fields on `/info`, token
  commands beside a server, serve creating a database before refusing).

## References

- `.design/13-operations.md`
- `.design/09-api.md`
- `.design/03-domain-model.md`
- `docs/adr/0006-sqlite.md`
