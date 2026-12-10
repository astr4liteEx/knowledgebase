-- The first client cache schema (.design/11-client-cache-and-sync.md). The
-- cache is derived from one server except for the pending tables, which hold
-- the client's own open changes. data columns hold canonical records.

CREATE TABLE meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
) STRICT;

-- updated_seq is the server's sync sequence for the row, or 0 when the row
-- came from an online read and no sync has seen it yet.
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

-- A deleted entry stays as a tombstone (status deleted, deleted_seq set), so
-- a read that started before the deletion cannot bring it back.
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

CREATE INDEX entries_type_slug ON entries(type, slug);
CREATE INDEX entries_slug ON entries(slug);

CREATE TABLE entry_tags (
    tag      TEXT NOT NULL,
    entry_id TEXT NOT NULL,
    PRIMARY KEY (tag, entry_id)
) STRICT;

CREATE INDEX entry_tags_entry ON entry_tags(entry_id);

CREATE TABLE entry_keys (
    key_name TEXT NOT NULL,
    value    TEXT NOT NULL,
    entry_id TEXT NOT NULL,
    PRIMARY KEY (key_name, value, entry_id)
) STRICT;

CREATE INDEX entry_keys_entry ON entry_keys(entry_id);

CREATE TABLE entry_links (
    from_id  TEXT NOT NULL,
    relation TEXT NOT NULL,
    to_id    TEXT NOT NULL,
    PRIMARY KEY (from_id, relation, to_id)
) STRICT;

CREATE INDEX entry_links_target ON entry_links(to_id);

-- Revisions kept from online `knowledgebase entry history` reads; sync does not fetch
-- history.
CREATE TABLE revisions (
    entry_id TEXT NOT NULL,
    sequence INTEGER NOT NULL,
    rev      TEXT NOT NULL,
    data     TEXT NOT NULL,
    PRIMARY KEY (entry_id, sequence, rev)
) STRICT;

-- The client's own submitted changes and their ops (build step 11).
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
