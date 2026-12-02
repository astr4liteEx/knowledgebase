-- Definition deletions did not previously advance the sync cursor. Recover
-- still-deleted names from the append-only audit log at new cursor positions.
CREATE TABLE definition_tombstones (
    kind TEXT NOT NULL CHECK (kind IN ('type', 'key')),
    name TEXT NOT NULL,
    seq  INTEGER NOT NULL,
    PRIMARY KEY (kind, name)
) STRICT;

CREATE INDEX definition_tombstones_seq ON definition_tombstones(seq);

INSERT INTO definition_tombstones (kind, name, seq)
SELECT kind, name,
       CAST((SELECT value FROM meta WHERE key = 'cursor') AS INTEGER)
       + ROW_NUMBER() OVER (ORDER BY kind, name)
FROM (
    SELECT 'type' AS kind, a.target AS name FROM audit a
    WHERE a.action = 'type.delete' AND a.target <> ''
      AND NOT EXISTS (SELECT 1 FROM types t WHERE t.name = a.target)
    GROUP BY a.target
    UNION ALL
    SELECT 'key' AS kind, a.target AS name FROM audit a
    WHERE a.action = 'key.delete' AND a.target <> ''
      AND NOT EXISTS (SELECT 1 FROM key_defs k WHERE k.name = a.target)
    GROUP BY a.target
);

UPDATE meta SET value = CAST(COALESCE((SELECT MAX(seq) FROM definition_tombstones), CAST(value AS INTEGER)) AS TEXT)
WHERE key = 'cursor';
