-- The public key is the entire identity. Preference files stay in the user's drive.
CREATE TABLE users (
	public_key TEXT PRIMARY KEY NOT NULL,
	backup_id TEXT NOT NULL DEFAULT '',
	backed_up_at TEXT NOT NULL DEFAULT ''
) WITHOUT ROWID;

CREATE TABLE challenges (
	challenge TEXT PRIMARY KEY NOT NULL,
	expires_at INTEGER NOT NULL
) WITHOUT ROWID;
CREATE INDEX challenges_by_expiry ON challenges (expires_at);

CREATE TABLE sessions (
	token_hash TEXT PRIMARY KEY NOT NULL,
	public_key TEXT NOT NULL REFERENCES users (public_key),
	expires_at INTEGER NOT NULL
) WITHOUT ROWID;
CREATE INDEX sessions_by_expiry ON sessions (expires_at);
