# 10 — The store deletes search rows by an unindexed column

Type: bug
Status: done
Found in: 10

`writeEntry` (`internal/store/apply.go`) replaces an entry's search row with
`DELETE FROM entries_fts WHERE entry_id = ?`. `entry_id` is an `UNINDEXED`
FTS5 column, so each delete scans the whole search index, and writing n
entries costs O(n²). `BenchmarkStore20k`'s setup, 20,000 adds in changes of
500, takes about 115 s on the development host; the store's step 04 numbers
measured the reads after it, not the writes. A 500-op change into a large
knowledge base is slow for the same reason.

Step 10 hit the same pattern in the client cache, where a full sync of 20,000
entries took 107 s; keying each search row by its entry row's `rowid` (insert
`rowid` with the row, delete `WHERE rowid = (SELECT rowid FROM entries WHERE
id = ?)`) brought it to 2.6 s. The store needs the same change and a
migration that rebuilds `entries_fts` with those rowids, since existing rows
carry unrelated ones. Fix in step 14 (hardening) with a write benchmark
beside the read ones.

## Resolution

Step 14 replaces FTS rows by a mapped integer primary key. A migration
allocates stable search IDs and marks the index for a transactional rebuild;
when FTS is unavailable or a rebuild is interrupted, the marker remains and
read-only opens use the LIKE fallback. Explicit primary keys are used instead
of entries' implicit rowids because `VACUUM INTO` can renumber the latter.
Tests cover legacy databases with and without an index, tombstones,
pre-migration backup, a restored snapshot, rowid changes and interrupted
rebuild/retry. ADR 0006 records the choice.

On this host (Linux amd64, Xeon E5-2690 v4, two CPUs), one
`BenchmarkStore20k/apply-500` sample went from 5.762 s to 0.729 s after the
change. This is a single sample, not a statistical comparison; the second
run shared the machine with race tests. It is below the 2 s apply guardrail
on this host. Reproduce with `go test ./internal/store -run '^$' -bench
'^BenchmarkStore20k/apply-500$' -benchtime=1x -count=1`.

## Comments
