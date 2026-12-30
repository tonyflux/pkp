import { randomHex, sha256Hex } from "./crypto";

/** Competing first devices send only the digest of the PikPak user and .pkp folder IDs. */
export async function claimIdentityCreation(db: D1Database, scope: string, nowMs: number) {
	const [claim] = await db.batch([
		db.prepare(`INSERT INTO identity_claims (scope, expires_at_ms) VALUES (?, ?)
			ON CONFLICT (scope) DO UPDATE SET expires_at_ms = excluded.expires_at_ms
			WHERE identity_claims.expires_at_ms <= ?
			RETURNING 1`)
			.bind(scope, nowMs + 90_000, nowMs),
	]);
	return { claimed: claim.results.length === 1 };
}

/** Only proves possession of the roaming credential, not PikPak ownership or entitlement. */
export async function loginIdentity(db: D1Database, id: string, credential: string, nowMs: number) {
	// Before any write, bind the ID to SHA-256 of the lowercase hex text, not decoded bytes.
	const credentialHash = await sha256Hex(credential);
	if (id !== `pkp_${credentialHash.slice(0, 32)}`) return null;

	const sessionToken = randomHex(32);
	const tokenHash = await sha256Hex(sessionToken);
	const expiresAt = Math.floor(nowMs / 1000) + 86400;

	// One D1 transaction: never rebind an existing ID, even on a prefix collision.
	const [, session] = await db.batch([
		db.prepare("INSERT INTO identities (id, credential_hash) VALUES (?, ?) ON CONFLICT (id) DO NOTHING")
			.bind(id, credentialHash),
		db.prepare(`INSERT INTO identity_sessions (token_hash, identity_id, expires_at)
			SELECT ?, id, ? FROM identities WHERE id = ? AND credential_hash = ?
			RETURNING identity_id`)
			.bind(tokenHash, expiresAt, id, credentialHash),
	]);
	return session.results.length ? { id, sessionToken, expiresAt } : null;
}

export async function authenticatedIdentity(db: D1Database, request: Request, nowMs: number) {
	const match = /^Bearer ([0-9a-f]{64})$/.exec(request.headers.get("Authorization") ?? "");
	if (!match) return null;
	const [session] = await db.batch<{ id: string }>([
		db.prepare("SELECT identity_id AS id FROM identity_sessions WHERE token_hash = ? AND expires_at > ?")
			.bind(await sha256Hex(match[1]), Math.floor(nowMs / 1000)),
	]);
	return session.results[0] ?? null;
}
