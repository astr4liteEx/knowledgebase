# 10 — The store deletes search rows by an unindexed column

Type: bug
Status: todo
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

## Comments
