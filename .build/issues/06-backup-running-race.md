# 06 — A triggered backup is busy before it is running

Type: bug
Status: done
Found in: 09

`backup.Manager.Trigger` took the backup lock and returned, but the
goroutine it started set the running state only once it was scheduled. In
that window a second `POST /api/v1/backups` was refused as `busy` while
`GET /api/v1/backups` reported nothing running. `TestBackupAPIBusy` failed
about one run in twenty on that race, which made `scripts/check.sh` flaky.

## Comments

- Fixed in step 09, because step 09's acceptance needs `scripts/check.sh`
  green: `Run` and `Trigger` now mark the backup running as soon as they
  hold the lock, before `Trigger` returns. `TestBackupAPIBusy` passed 200
  runs under `-race` after the fix.
