-- One validated source dataset, shared by all software lifecycle lookups.
-- It contains no inventory queries or client correlation IDs.
CREATE TABLE lifecycle_dataset (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    data BLOB NOT NULL,
    fetched_at TEXT NOT NULL
);
