/** Independent PKP identities: proof of key possession, not PikPak identity or entitlement. */
import { randomHex, sha256Hex } from "./license";

interface PersonalEnv {
	DB: D1Database;
	LIMITER: RateLimit;
}

const routes: Record<string, string[]> = {
	"/v1/challenge": ["POST"],
	"/v1/login": ["POST"],
	"/v1/preferences": ["GET", "PUT"],
	"/v1/session": ["DELETE"],
};
const NO_STORE = { "Cache-Control": "no-store" };
const JSON_CT = /^application\/json\s*(?:;\s*charset\s*=\s*(?:utf-8|"utf-8")\s*)?$/i;
const POINTER = "backup_id AS backupId, backed_up_at AS backedUpAt";
const ACTIVE_SESSION = "SELECT public_key FROM sessions WHERE token_hash = ? AND expires_at > unixepoch()";

function problem(status: number, error: string, headers?: Record<string, string>): Response {
	return Response.json({ error }, { status, headers: { ...NO_STORE, ...headers } });
}

function fields(body: unknown, count: number): body is Record<string, unknown> {
	return typeof body === "object" && body !== null && !Array.isArray(body) && Object.keys(body).length === count;
}

function hex(value: unknown, length: number): value is string {
	return typeof value === "string" && value.length === length && /^[0-9a-f]+$/.test(value);
}

function bytes(value: string) {
	const out = new Uint8Array(value.length / 2);
	for (let i = 0; i < out.length; i++) out[i] = parseInt(value.slice(i * 2, i * 2 + 2), 16);
	return out;
}

// Enforce the byte limit even with no Content-Length, including zero for bodyless requests.
async function readBody(request: Request, max: number): Promise<string | null> {
	if (Number(request.headers.get("content-length")) > max) return null;
	if (!request.body) return "";
	const reader = request.body.getReader();
	const decoder = new TextDecoder("utf-8", { fatal: true, ignoreBOM: false });
	let text = "";
	for (;;) {
		const { done, value } = await reader.read();
		if (done) return text + decoder.decode();
		max -= value.byteLength;
		if (max < 0) {
			await reader.cancel();
			return null;
		}
		text += decoder.decode(value, { stream: true });
	}
}

async function login(db: D1Database, body: unknown): Promise<Response> {
	if (!fields(body, 3)) return problem(400, "bad_request");
	const { publicKey, challenge, signature } = body;
	if (!hex(publicKey, 64) || !hex(challenge, 64) || !hex(signature, 128)) return problem(400, "bad_request");

	const message = new TextEncoder().encode(`pkp-personal-v1\n${challenge}`);
	try {
		const key = await crypto.subtle.importKey("raw", bytes(publicKey), "Ed25519", false, ["verify"]);
		if (!(await crypto.subtle.verify("Ed25519", key, bytes(signature), message))) return problem(401, "unauthorized");
	} catch {
		return problem(401, "unauthorized");
	}

	const token = randomHex(32);
	const hash = await sha256Hex(token);
	// One D1 transaction. A replay cannot create either a user or a session, even on a different key.
	const nonce = "FROM challenges WHERE challenge = ? AND expires_at > unixepoch()";
	const [, , , session] = await db.batch<{ expiresAt: number; backupId: string; backedUpAt: string }>([
		db.prepare(`INSERT INTO users (public_key) SELECT ? ${nonce} ON CONFLICT(public_key) DO NOTHING`).bind(publicKey, challenge),
		db.prepare(`INSERT INTO sessions (token_hash, public_key, expires_at) SELECT ?, ?, unixepoch() + 1800 ${nonce}`)
			.bind(hash, publicKey, challenge),
		db.prepare("DELETE FROM challenges WHERE challenge = ?").bind(challenge),
		db.prepare(`SELECT expires_at AS expiresAt, ${POINTER} FROM sessions JOIN users USING (public_key) WHERE token_hash = ?`).bind(hash),
	]);
	if (!session.results.length) return problem(401, "unauthorized");
	return Response.json({ token, ...session.results[0] }, { headers: NO_STORE });
}

async function preferences(db: D1Database, hash: string, body: unknown): Promise<Response> {
	if (body === undefined) {
		const [current] = await db.batch([db.prepare(`SELECT ${POINTER} FROM users WHERE public_key = (${ACTIVE_SESSION})`).bind(hash)]);
		if (!current.results.length) return problem(401, "unauthorized");
		return Response.json(current.results[0], { headers: NO_STORE });
	}
	if (!fields(body, 2) || !hex(body.id, 32) || (body.previous !== "" && !hex(body.previous, 32))) {
		return problem(400, "bad_request");
	}
	// Authorization and compare-and-set both happen at write time, not in a prior read.
	const [updated, session] = await db.batch([
		db.prepare(`UPDATE users SET backup_id = ?, backed_up_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
			WHERE public_key = (${ACTIVE_SESSION}) AND backup_id = ? RETURNING ${POINTER}`).bind(body.id, hash, body.previous),
		db.prepare(ACTIVE_SESSION).bind(hash),
	]);
	if (updated.results.length) return Response.json(updated.results[0], { headers: NO_STORE });
	return session.results.length ? problem(409, "conflict") : problem(401, "unauthorized");
}

async function route(request: Request, env: PersonalEnv): Promise<Response> {
	const { pathname, search } = new URL(request.url);
	if (!Object.hasOwn(routes, pathname)) return problem(404, "not_found");
	if (!routes[pathname].includes(request.method)) return problem(405, "method_not_allowed", { Allow: routes[pathname].join(", ") });
	if (search) return problem(400, "bad_request");
	const { success } = await env.LIMITER.limit({ key: request.headers.get("cf-connecting-ip") ?? "unknown" });
	if (!success) return problem(429, "rate_limited", { "Retry-After": "60" });

	const token = request.headers.get("authorization")?.match(/^Bearer +(\S+)$/i)?.[1] ?? "";
	if ((pathname === "/v1/preferences" || pathname === "/v1/session") && !hex(token, 64)) return problem(401, "unauthorized");
	const json = pathname === "/v1/login" || request.method === "PUT";
	if (json && !JSON_CT.test(request.headers.get("content-type") ?? "")) return problem(415, "unsupported_media_type");
	let body: unknown;
	try {
		const text = await readBody(request, json ? 1024 : 0);
		if (text === null) return json ? problem(413, "too_large") : problem(400, "bad_request");
		if (json) body = JSON.parse(text);
	} catch {
		return problem(400, "bad_request");
	}

	const db = env.DB;
	if (pathname === "/v1/challenge") {
		const challenge = randomHex(32);
		await db.batch([db.prepare("INSERT INTO challenges (challenge, expires_at) VALUES (?, unixepoch() + 120)").bind(challenge)]);
		return Response.json({ challenge }, { headers: NO_STORE });
	}
	if (pathname === "/v1/login") return login(db, body);

	const hash = await sha256Hex(token);
	if (pathname === "/v1/preferences") return preferences(db, hash, body);
	const [removed] = await db.batch([
		db.prepare("DELETE FROM sessions WHERE token_hash = ? AND expires_at > unixepoch() RETURNING 1").bind(hash),
	]);
	if (!removed.results.length) return problem(401, "unauthorized");
	return new Response(null, { status: 204, headers: NO_STORE });
}

export default {
	async fetch(request, env): Promise<Response> {
		try {
			return await route(request, env);
		} catch {
			return problem(503, "unavailable");
		}
	},
	async scheduled(_event, env): Promise<void> {
		await env.DB.batch([
			env.DB.prepare("DELETE FROM challenges WHERE expires_at <= unixepoch()"),
			env.DB.prepare("DELETE FROM sessions WHERE expires_at <= unixepoch()"),
		]);
	},
} satisfies ExportedHandler<PersonalEnv>;
