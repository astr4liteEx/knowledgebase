-- The hand-written old client cache schema this build rescues from. It is
-- cache migration 1 (removed with the cache) plus the pending tables; the
-- rescue only reads pending_changes and its data column.

CREATE TABLE meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
) STRICT;

CREATE TABLE types (
    name        TEXT PRIMARY KEY,
    rev         TEXT NOT NULL,
    updated_seq INTEGER NOT NULL DEFAULT 0,
    updated_at  TEXT NOT NULL DEFAULT '',
    data        TEXT NOT NULL
) STRICT;

CREATE TABLE keys (
    name        TEXT PRIMARY KEY,
    rev         TEXT NOT NULL,
    updated_seq INTEGER NOT NULL DEFAULT 0,
    data        TEXT NOT NULL
) STRICT;

CREATE TABLE entries (
    id          TEXT PRIMARY KEY,
    type        TEXT NOT NULL,
    slug        TEXT NOT NULL,
    status      TEXT NOT NULL CHECK (status IN ('published', 'deleted')),
    rev         TEXT NOT NULL,
    updated_seq INTEGER NOT NULL DEFAULT 0,
    deleted_seq INTEGER,
    title       TEXT NOT NULL,
    summary     TEXT NOT NULL,
    search_body TEXT NOT NULL,
    updated_at  TEXT NOT NULL,
    data        TEXT NOT NULL
) STRICT;

CREATE TABLE pending_changes (
    id         TEXT PRIMARY KEY,
    status     TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    data       TEXT NOT NULL
) STRICT;

CREATE TABLE pending_ops (
    change_id TEXT NOT NULL REFERENCES pending_changes(id) ON DELETE CASCADE,
    ordinal   INTEGER NOT NULL,
    op        TEXT NOT NULL,
    entry_id  TEXT NOT NULL,
    data      TEXT NOT NULL,
    PRIMARY KEY (change_id, ordinal)
) STRICT;

CREATE INDEX pending_ops_entry ON pending_ops(entry_id);
