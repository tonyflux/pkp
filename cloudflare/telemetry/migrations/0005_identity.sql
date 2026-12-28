-- Roaming PKP identities are independent of usage reports and licenses.
CREATE TABLE identities (
	id TEXT PRIMARY KEY NOT NULL,
	credential_hash TEXT NOT NULL
) WITHOUT ROWID;

CREATE TABLE identity_sessions (
	token_hash TEXT PRIMARY KEY NOT NULL,
	identity_id TEXT NOT NULL REFERENCES identities(id),
	expires_at INTEGER NOT NULL
) WITHOUT ROWID;

CREATE INDEX identity_sessions_by_expiry ON identity_sessions (expires_at);
