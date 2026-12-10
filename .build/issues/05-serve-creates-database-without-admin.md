# 05 — serve creates and seeds a database before refusing for no admin token

Type: bug
Status: done
Found in: 08

`knowledgebase-server serve` on an empty data directory without `KNOWLEDGEBASE_ADMIN_TOKEN` opens
(creating and migrating) the database and seeds the built-ins before
`ensureAdmin` refuses with exit 3. The refusal is right, but it leaves a new
`knowledgebase.sqlite` behind; a later `restore` then moves it aside as
`knowledgebase.sqlite.before-restore-*`. Check for an admin (or for a missing database
and a missing token) before creating anything, and extend
`TestServeRequiresAdmin` to assert the data directory stays empty.

## Resolution

Step 14 checks and validates a bootstrap token before creating a missing data
directory or database, then rechecks for a missing database under the writer
lock. The checked token is reused if a token file changes in between.
`serve` also ensures an admin before seeding. A pre-existing recovery admin
remains independent of the bootstrap environment or file. Tests cover empty,
malformed and unreadable token inputs without filesystem side effects,
starting with a token file, an existing admin and lock release on failure.

## Comments
