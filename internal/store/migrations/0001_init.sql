-- The first store schema. Timestamps are UTC RFC 3339, JSON columns hold the
-- canonical domain records. SQLite is the single writer's store (ADR 0006).

CREATE TABLE meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
) STRICT;

INSERT INTO meta (key, value) VALUES
    ('cursor', '0'),
    ('schema', '1');

CREATE TABLE types (
    name        TEXT PRIMARY KEY,
    rev         TEXT NOT NULL,
    updated_seq INTEGER NOT NULL DEFAULT 0,
    updated_at  TEXT NOT NULL,
    data        TEXT NOT NULL
) STRICT;

CREATE TABLE key_defs (
    name        TEXT PRIMARY KEY,
    rev         TEXT NOT NULL,
    updated_seq INTEGER NOT NULL DEFAULT 0,
    data        TEXT NOT NULL
) STRICT;

CREATE TABLE type_keys (
    type_name TEXT NOT NULL REFERENCES types(name) ON DELETE CASCADE,
    key_name  TEXT NOT NULL REFERENCES key_defs(name) ON DELETE RESTRICT,
    PRIMARY KEY (type_name, key_name)
) STRICT;

CREATE TABLE entries (
    id          TEXT PRIMARY KEY,
    type        TEXT NOT NULL,
    slug        TEXT NOT NULL UNIQUE,
    status      TEXT NOT NULL CHECK (status IN ('published', 'deleted')),
    rev         TEXT NOT NULL,
    updated_seq INTEGER NOT NULL DEFAULT 0,
    deleted_seq INTEGER,
    data        TEXT NOT NULL,
    title       TEXT NOT NULL,
    summary     TEXT NOT NULL,
    search_body TEXT NOT NULL,
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL
) STRICT;

CREATE INDEX entries_type_slug ON entries(type, slug);
CREATE INDEX entries_status_seq ON entries(status, updated_seq);

CREATE TABLE entry_tags (
    tag      TEXT NOT NULL,
    entry_id TEXT NOT NULL REFERENCES entries(id) ON DELETE CASCADE,
    PRIMARY KEY (tag, entry_id)
) STRICT;

CREATE INDEX entry_tags_entry ON entry_tags(entry_id);

CREATE TABLE entry_keys (
    key_name TEXT NOT NULL,
    value    TEXT NOT NULL,
    entry_id TEXT NOT NULL REFERENCES entries(id) ON DELETE CASCADE,
    PRIMARY KEY (key_name, value, entry_id)
) STRICT;

CREATE INDEX entry_keys_entry ON entry_keys(entry_id);
CREATE INDEX entry_keys_lookup ON entry_keys(key_name, value);

CREATE TABLE entry_links (
    from_id  TEXT NOT NULL REFERENCES entries(id) ON DELETE CASCADE,
    relation TEXT NOT NULL,
    to_id    TEXT NOT NULL REFERENCES entries(id) ON DELETE CASCADE,
    PRIMARY KEY (from_id, relation, to_id)
) STRICT;

CREATE INDEX entry_links_target ON entry_links(to_id);

CREATE TABLE entry_versions (
    entry_id   TEXT NOT NULL REFERENCES entries(id) ON DELETE CASCADE,
    rev        TEXT NOT NULL,
    change_id  TEXT,
    status     TEXT NOT NULL CHECK (status IN ('published', 'deleted')),
    sequence   INTEGER NOT NULL DEFAULT 0,
    data       TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (entry_id, sequence)
) STRICT;

CREATE INDEX entry_versions_history ON entry_versions(entry_id, sequence);

CREATE TABLE changes (
    id            TEXT PRIMARY KEY,
    author_id     TEXT NOT NULL,
    author_name   TEXT NOT NULL,
    message       TEXT NOT NULL,
    status        TEXT NOT NULL,
    forced        INTEGER NOT NULL DEFAULT 0,
    force_reason  TEXT NOT NULL DEFAULT '',
    reviewer_id   TEXT NOT NULL DEFAULT '',
    reviewer_name TEXT NOT NULL DEFAULT '',
    review_note   TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL,
    applied_at    TEXT NOT NULL DEFAULT '',
    sequence      INTEGER NOT NULL DEFAULT 0,
    data          TEXT NOT NULL
) STRICT;

CREATE TABLE change_ops (
    change_id TEXT NOT NULL REFERENCES changes(id) ON DELETE CASCADE,
    ordinal   INTEGER NOT NULL,
    op        TEXT NOT NULL,
    entry_id  TEXT NOT NULL,
    base_rev  TEXT NOT NULL DEFAULT '',
    before    TEXT NOT NULL DEFAULT '',
    after     TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (change_id, ordinal)
) STRICT;

CREATE TABLE check_runs (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    change_id   TEXT NOT NULL REFERENCES changes(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    stage       INTEGER NOT NULL DEFAULT 0,
    status      TEXT NOT NULL,
    exit_code   INTEGER,
    problems    TEXT NOT NULL DEFAULT '[]',
    stdout      TEXT NOT NULL DEFAULT '',
    stderr      TEXT NOT NULL DEFAULT '',
    started_at  TEXT NOT NULL DEFAULT '',
    finished_at TEXT NOT NULL DEFAULT '',
    error       TEXT NOT NULL DEFAULT ''
) STRICT;

CREATE INDEX check_runs_change ON check_runs(change_id);

CREATE TABLE checks (
    name       TEXT PRIMARY KEY,
    updated_at TEXT NOT NULL,
    data       TEXT NOT NULL
) STRICT;

CREATE TABLE check_sets (
    name       TEXT PRIMARY KEY,
    updated_at TEXT NOT NULL,
    data       TEXT NOT NULL
) STRICT;

CREATE TABLE changelog (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    sequence    INTEGER NOT NULL,
    change_id   TEXT NOT NULL,
    entry_id    TEXT NOT NULL DEFAULT '',
    action      TEXT NOT NULL,
    slug        TEXT NOT NULL DEFAULT '',
    title       TEXT NOT NULL DEFAULT '',
    type        TEXT NOT NULL DEFAULT '',
    author_id   TEXT NOT NULL DEFAULT '',
    author_name TEXT NOT NULL DEFAULT '',
    message     TEXT NOT NULL DEFAULT '',
    forced      INTEGER NOT NULL DEFAULT 0,
    time        TEXT NOT NULL
) STRICT;

CREATE INDEX changelog_sequence ON changelog(sequence);
CREATE INDEX changelog_entry ON changelog(entry_id);

CREATE TABLE tokens (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    role         TEXT NOT NULL,
    scopes       TEXT NOT NULL,
    prefix       TEXT NOT NULL UNIQUE,
    hash         TEXT NOT NULL UNIQUE,
    created_at   TEXT NOT NULL,
    last_used_at TEXT NOT NULL DEFAULT '',
    disabled     INTEGER NOT NULL DEFAULT 0,
    revoked_at   TEXT NOT NULL DEFAULT ''
) STRICT;

CREATE TABLE sessions (
    id           TEXT PRIMARY KEY,
    token_id     TEXT NOT NULL REFERENCES tokens(id) ON DELETE CASCADE,
    session_hash TEXT NOT NULL UNIQUE,
    csrf_hash    TEXT NOT NULL,
    created_at   TEXT NOT NULL,
    last_seen_at TEXT NOT NULL,
    expires_at   TEXT NOT NULL,
    revoked      INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE INDEX sessions_token ON sessions(token_id);

CREATE TABLE audit (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    time       TEXT NOT NULL,
    actor_id   TEXT NOT NULL DEFAULT '',
    actor_name TEXT NOT NULL DEFAULT '',
    action     TEXT NOT NULL,
    target     TEXT NOT NULL DEFAULT '',
    detail     TEXT NOT NULL DEFAULT '',
    request_id TEXT NOT NULL DEFAULT ''
) STRICT;

CREATE INDEX audit_time ON audit(time);

CREATE TABLE settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at TEXT NOT NULL
) STRICT;
