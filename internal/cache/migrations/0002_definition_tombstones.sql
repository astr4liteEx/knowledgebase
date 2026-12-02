-- Keep definition tombstones separate from published definitions, so stale
-- read-throughs cannot revive names removed by a newer sync.
CREATE TABLE definition_tombstones (
    kind TEXT NOT NULL CHECK (kind IN ('type', 'key')),
    name TEXT NOT NULL,
    seq  INTEGER NOT NULL,
    PRIMARY KEY (kind, name)
) STRICT;

-- Older clients could have advanced past deletions without removing cached
-- definitions. Require one explicit full sync before incremental sync resumes.
INSERT INTO meta (key, value)
SELECT 'definitions_need_full_sync', '1'
WHERE EXISTS (SELECT 1 FROM types) OR EXISTS (SELECT 1 FROM keys)
ON CONFLICT(key) DO UPDATE SET value = excluded.value;
