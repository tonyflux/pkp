-- Short-lived creation gate, not a mapping to a PKP identity.
CREATE TABLE identity_claims (
	scope TEXT PRIMARY KEY NOT NULL,
	expires_at_ms INTEGER NOT NULL
) WITHOUT ROWID;

CREATE INDEX identity_claims_by_expiry ON identity_claims (expires_at_ms);
