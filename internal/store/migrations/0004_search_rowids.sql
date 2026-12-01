-- Stable FTS row IDs survive VACUUM INTO, which can renumber implicit entry
-- rowids. FTS itself is optional, so record the rebuild without touching its
-- virtual table here. The writer rebuilds it transactionally when available.
CREATE TABLE entry_search_ids (
    search_id INTEGER PRIMARY KEY,
    entry_id  TEXT NOT NULL UNIQUE REFERENCES entries(id) ON DELETE CASCADE
) STRICT;

INSERT INTO entry_search_ids (entry_id) SELECT id FROM entries ORDER BY rowid;

INSERT INTO meta (key, value) VALUES ('fts_rebuild_required', '1')
    ON CONFLICT(key) DO UPDATE SET value = excluded.value;
