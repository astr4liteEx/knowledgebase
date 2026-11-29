# 05 — serve creates and seeds a database before refusing for no admin token

Type: bug
Status: todo
Found in: 08

`kb-server serve` on an empty data directory without `KB_ADMIN_TOKEN` opens
(creating and migrating) the database and seeds the built-ins before
`ensureAdmin` refuses with exit 3. The refusal is right, but it leaves a new
`kb.sqlite` behind; a later `restore` then moves it aside as
`kb.sqlite.before-restore-*`. Check for an admin (or for a missing database
and a missing token) before creating anything, and extend
`TestServeRequiresAdmin` to assert the data directory stays empty.

## Comments
