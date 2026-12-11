CREATE TABLE oplog (
	id TEXT PRIMARY KEY,
	time TEXT NOT NULL,
	actor_id TEXT NOT NULL,
	actor_name TEXT NOT NULL,
	actor_kind TEXT NOT NULL,
	action TEXT NOT NULL,
	target TEXT NOT NULL,
	change_id TEXT,
	ordinal INTEGER NOT NULL DEFAULT 0,
	before_rev TEXT,
	after_rev TEXT,
	before TEXT,
	after TEXT,
	result TEXT NOT NULL,
	schema_version INTEGER NOT NULL,
	source TEXT,
	request_id TEXT
);
CREATE INDEX oplog_change ON oplog(change_id, ordinal);
CREATE INDEX oplog_target ON oplog(target, action);
