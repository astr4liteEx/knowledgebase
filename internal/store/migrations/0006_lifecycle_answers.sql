-- What the lifecycle source answered, kept so that a repeated query does not
-- ask it again. This is a cache of public reference data, not content of the
-- knowledge base: it has no revisions and is never synced or exported, and
-- losing a row only means asking again.
CREATE TABLE lifecycle_answers (
    query        TEXT NOT NULL,
    vendor       TEXT NOT NULL,
    records_json TEXT NOT NULL,
    total        INTEGER NOT NULL CHECK (total >= 0),
    fetched_at   TEXT NOT NULL,
    PRIMARY KEY (query, vendor)
) STRICT;

CREATE INDEX lifecycle_answers_fetched ON lifecycle_answers(fetched_at);
