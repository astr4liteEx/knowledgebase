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
