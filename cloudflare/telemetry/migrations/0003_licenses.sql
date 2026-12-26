-- Paid PKP licenses, one-time activation/rebind codes, and active devices.
CREATE TABLE licenses (
	id TEXT PRIMARY KEY NOT NULL,
	pikpak_user_id TEXT NOT NULL DEFAULT '',
	tier TEXT NOT NULL,
	features TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'active',
	roam_token_hash TEXT NOT NULL DEFAULT '',
	max_devices INTEGER NOT NULL DEFAULT 5,
	email TEXT NOT NULL DEFAULT '',
	note TEXT NOT NULL DEFAULT '',
	issued_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
) WITHOUT ROWID;

CREATE INDEX licenses_by_user ON licenses (pikpak_user_id);
CREATE INDEX licenses_by_status ON licenses (status, updated_at);

CREATE TABLE license_activation_codes (
	code_hash TEXT PRIMARY KEY NOT NULL,
	license_id TEXT NOT NULL,
	allow_rebind INTEGER NOT NULL DEFAULT 0,
	expires_at INTEGER NOT NULL,
	used_at INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL
) WITHOUT ROWID;

CREATE INDEX license_codes_by_license ON license_activation_codes (license_id);

CREATE TABLE license_devices (
	license_id TEXT NOT NULL,
	device_id TEXT NOT NULL,
	first_seen_at INTEGER NOT NULL,
	last_seen_at INTEGER NOT NULL,
	PRIMARY KEY (license_id, device_id)
) WITHOUT ROWID;
