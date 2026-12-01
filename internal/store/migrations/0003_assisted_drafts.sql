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
