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

CREATE TABLE accounts (
    id           TEXT PRIMARY KEY,
    github_id    INTEGER NOT NULL UNIQUE CHECK (github_id > 0),
    github_login TEXT NOT NULL,
    name         TEXT NOT NULL,
    state        TEXT NOT NULL CHECK (state IN ('pending', 'active', 'denied', 'disabled')),
    role         TEXT NOT NULL DEFAULT '' CHECK (role IN ('', 'viewer', 'contributor', 'reviewer', 'admin')),
    force        INTEGER NOT NULL DEFAULT 0 CHECK (force IN (0, 1)),
    access_version INTEGER NOT NULL DEFAULT 0 CHECK (access_version >= 0),
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL,
    CHECK ((state = 'active' AND role <> '') OR state <> 'active'),
    CHECK ((state IN ('pending', 'denied') AND role = '' AND force = 0) OR state NOT IN ('pending', 'denied'))
) STRICT;

ALTER TABLE tokens ADD COLUMN account_id TEXT REFERENCES accounts(id);
CREATE INDEX tokens_account ON tokens(account_id);
ALTER TABLE audit ADD COLUMN credential_id TEXT NOT NULL DEFAULT '';

CREATE TABLE account_sessions (
    id           TEXT PRIMARY KEY,
    account_id   TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    kind         TEXT NOT NULL CHECK (kind IN ('pending', 'active')),
    session_hash TEXT NOT NULL UNIQUE,
    csrf_hash    TEXT NOT NULL,
    created_at   TEXT NOT NULL,
    last_seen_at TEXT NOT NULL,
    expires_at   TEXT NOT NULL
) STRICT;

CREATE INDEX account_sessions_account ON account_sessions(account_id);

-- Provenance and receipt hashes only. Prompts and generated text are not
-- stored here. An unused draft reserves its entry ID until it is submitted.
CREATE TABLE assisted_drafts (
    entry_id       TEXT PRIMARY KEY,
    principal_id   TEXT NOT NULL,
    session_id     TEXT NOT NULL,
    receipt_hash   TEXT NOT NULL,
    provider       TEXT NOT NULL,
    model          TEXT NOT NULL,
    generated_at   TEXT NOT NULL,
    expires_at     TEXT NOT NULL,
    change_id      TEXT NOT NULL DEFAULT ''
) STRICT;

-- Issuing a draft must check that its entry ID has never appeared in a
-- change without scanning the indefinitely retained change history.
CREATE INDEX change_ops_entry_id ON change_ops(entry_id);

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

-- One validated source dataset, shared by all software lifecycle lookups.
-- It contains no inventory queries or client correlation IDs.
CREATE TABLE lifecycle_dataset (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    data BLOB NOT NULL,
    fetched_at TEXT NOT NULL
);

-- Local names for software lifecycle identifiers. This is reference data,
-- like lifecycle_dataset: it has no revisions and is never synced or
-- exported. A product alias resolves a scanner's product name to a canonical
-- endoflife.date product ID, and a CPE alias resolves a CPE key the source
-- does not list to one it does.
CREATE TABLE lifecycle_aliases (
    kind   TEXT NOT NULL CHECK (kind IN ('product', 'cpe')),
    alias  TEXT NOT NULL,
    target TEXT NOT NULL,
    PRIMARY KEY (kind, alias)
) STRICT;

-- Fixture data from an older solo database. The entry predates the x-kb-used
-- extension and the oplog table; Open must keep it while migrating to 10.
INSERT INTO types (name, rev, updated_seq, updated_at, data) VALUES
    ('note', 't-rev', 1, '2026-11-28T12:00:00Z',
     '{"kind":"kb-type","schema_version":1,"name":"note","title":"Note","fields":[{"name":"body","label":"Body","type":"markdown","required":true}],"checks":{}}');
INSERT INTO entries (id, type, slug, status, rev, updated_seq, data, title, summary, search_body, created_at, updated_at) VALUES
    ('kb_01jd0000000000000000000001', 'note', 'canary-entry', 'published', 'e-rev', 1,
     '{"kind":"kb-entry","schema_version":1,"id":"kb_01jd0000000000000000000001","type":"note","slug":"canary-entry","title":"Canary original","summary":"A migration fixture.","content":{"body":"The canary survives migration."},"tags":["avifauna"],"keys":{},"links":[],"created_at":"2026-11-28T12:00:00Z","updated_at":"2026-11-28T12:00:00Z","status":"published"}',
     'Canary original', 'A migration fixture.', 'Canary original A migration fixture. avifauna body The canary survives migration.',
     '2026-11-28T12:00:00Z', '2026-11-28T12:00:00Z');
INSERT INTO entry_search_ids (entry_id) SELECT id FROM entries ORDER BY rowid;
UPDATE meta SET value = '1' WHERE key = 'cursor';
PRAGMA user_version = 8;
