import { createHash } from "node:crypto";
import type { DatabaseSync } from "node:sqlite";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import worker from "../src/index";
import { d1, database } from "./d1";

const hash = (text: string) => createHash("sha256").update(text).digest("hex");
const credential = "ab".repeat(32);
const id = `pkp_${hash(credential).slice(0, 32)}`;
const scope = hash("user:folder");
const now = 1_800_000_000;
const IncomingRequest = Request<unknown, IncomingRequestCfProperties>;
const base = "https://telemetry.test/v1/identity";
let db: DatabaseSync;
let env: Env;
let allowed: boolean;

function post(action: string, body: unknown, contentType = "application/json") {
	return worker.fetch(new IncomingRequest(`${base}/${action}`, {
		method: "POST",
		headers: { "Content-Type": contentType, "cf-connecting-ip": "192.0.2.1" },
		body: JSON.stringify(body),
	}), env);
}

function login(body: unknown = { id, credential }, contentType?: string) {
	return post("login", body, contentType);
}

function claim(body: unknown = { scope }, contentType?: string) {
	return post("claim", body, contentType);
}

function me(authorization = "") {
	return worker.fetch(new IncomingRequest(`${base}/me`, { headers: { Authorization: authorization } }), env);
}

beforeEach(() => {
	db = database();
	allowed = true;
	env = { DB: d1(db), LIMITER: { limit: async () => ({ success: allowed }) } } as Env;
	vi.spyOn(Date, "now").mockReturnValue(now * 1000);
});

afterEach(() => {
	vi.restoreAllMocks();
	db.close();
});

describe("identity creation claims", () => {
	it("admits just one first device per scope without registering an identity", async () => {
		const responses = await Promise.all([claim(), claim(), claim()]);
		expect(responses.map(r => r.status).sort()).toEqual([200, 409, 409]);
		for (const response of responses) {
			expect(response.headers.get("Cache-Control")).toBe("no-store");
			expect(await response.json()).toEqual(response.ok ? { claimed: true } : {
				error: "creation_pending", message: "Identity creation is in progress.",
			});
		}
		expect((await claim({ scope: hash("user:other-folder") })).status).toBe(200);
		expect(db.prepare("SELECT * FROM identities").all()).toEqual([]);
		expect(db.prepare("SELECT * FROM identity_sessions").all()).toEqual([]);
	});

	it("allows reclaim at exactly 90 seconds without cleanup or extension by losers", async () => {
		const start = now * 1000 + 500;
		vi.mocked(Date.now).mockReturnValue(start);
		expect((await claim()).status).toBe(200);
		vi.mocked(Date.now).mockReturnValue(start + 89_999);
		expect((await claim()).status).toBe(409);
		vi.mocked(Date.now).mockReturnValue(start + 90_000);
		const responses = await Promise.all([claim(), claim()]);
		expect(responses.map(r => r.status).sort()).toEqual([200, 409]);
	});

	it("purges expired claims only on the daily schedule", async () => {
		await claim();
		const other = hash("other:folder");
		vi.mocked(Date.now).mockReturnValue(now * 1000 + 1);
		await claim({ scope: other });
		vi.mocked(Date.now).mockReturnValue(now * 1000 + 90_000);
		await worker.scheduled({} as ScheduledController, env);
		expect(db.prepare("SELECT scope FROM identity_claims").all()).toEqual([{ scope: other }]);
	});

	it("accepts only a single lowercase digest and shares the login IP limit", async () => {
		for (const body of [null, [], {}, { id }, { scope, credential }, { scope: [scope] }, { scope: "user:folder" },
			{ scope: scope.toUpperCase() }, { scope: scope.slice(1) }, { scope: `${scope}0` }, { scope: "g".repeat(64) }]) {
			const response = await claim(body);
			expect(response.status).toBe(400);
			expect(await response.json()).toEqual({ error: "bad_request", message: "Invalid request body." });
		}
		expect((await claim({ scope }, "text/plain")).status).toBe(415);
		const wrongMethod = await worker.fetch(new IncomingRequest(`${base}/claim`), env);
		expect(wrongMethod.status).toBe(405);
		expect(wrongMethod.headers.get("Allow")).toBe("POST");
		allowed = false;
		const limiter = vi.spyOn(env.LIMITER, "limit");
		for (const response of [await login(), await claim()]) {
			expect(response.status).toBe(429);
			expect(response.headers.get("Cache-Control")).toBe("no-store");
		}
		expect(limiter.mock.calls).toEqual([[{ key: "identity:192.0.2.1" }], [{ key: "identity:192.0.2.1" }]]);
		expect(db.prepare("SELECT * FROM identity_claims").all()).toEqual([]);
	});

	it("fails closed on D1 failure without disclosing details or blocking ordinary login", async () => {
		db.exec("DROP TABLE identity_claims");
		const response = await claim();
		expect(response.status).toBe(503);
		expect(response.headers.get("Cache-Control")).toBe("no-store");
		expect(await response.json()).toEqual({ error: "unavailable", message: "Identity service temporarily unavailable." });
		expect((await login()).status).toBe(200);
	});
});

describe("PKP identity", () => {
	it("issues independent sessions for concurrent logins without storing either secret or touching usage or licenses", async () => {
		const sessions = await Promise.all([login(), login()]);
		const tokens = new Set<string>();
		for (const response of sessions) {
			expect(response.status).toBe(200);
			expect(response.headers.get("Cache-Control")).toBe("no-store");
			const session = await response.json<{ sessionToken: string }>();
			expect(session).toEqual({ id, sessionToken: expect.stringMatching(/^[a-f0-9]{64}$/), expiresAt: now + 86400 });
			tokens.add(session.sessionToken);
			const current = await me(`Bearer ${session.sessionToken}`);
			expect(current.status).toBe(200);
			expect(current.headers.get("Cache-Control")).toBe("no-store");
			expect(await current.json()).toEqual({ id });
		}
		expect(tokens.size).toBe(2);
		expect(db.prepare("SELECT * FROM identities").all()).toEqual([{ id, credential_hash: hash(credential) }]);
		expect(db.prepare("SELECT * FROM identity_sessions ORDER BY token_hash").all()).toEqual(
			[...tokens].map(hash).sort().map(token_hash => ({ token_hash, identity_id: id, expires_at: now + 86400 })),
		);
		expect(db.prepare("SELECT * FROM daily").all()).toEqual([]);
		expect(db.prepare("SELECT * FROM licenses").all()).toEqual([]);
	});

	it("rejects an unrelated credential before and after registration with the same generic refusal", async () => {
		const wrong = { id, credential: "c".repeat(64) };
		const first = await login(wrong);
		expect(first.status).toBe(401);
		expect(first.headers.get("Cache-Control")).toBe("no-store");
		expect(db.prepare("SELECT * FROM identities").all()).toEqual([]);
		expect((await login()).status).toBe(200);
		const second = await login(wrong);
		expect(second.status).toBe(401);
		expect(await first.text()).toBe(await second.text());
		expect(db.prepare("SELECT identity_id FROM identity_sessions").all()).toEqual([{ identity_id: id }]);
	});

	it("never replaces a stored credential even if the presented one derives the same ID", async () => {
		const stored = hash(credential).slice(0, 32) + "0".repeat(32);
		db.prepare("INSERT INTO identities VALUES (?, ?)").run(id, stored);
		const denied = await login();
		expect(denied.status).toBe(401);
		expect(await denied.text()).toBe(await (await me()).text());
		expect(db.prepare("SELECT credential_hash FROM identities").get()).toEqual({ credential_hash: stored });
		expect(db.prepare("SELECT * FROM identity_sessions").all()).toEqual([]);
	});

	it("rolls back registration on session failure without returning private details", async () => {
		db.exec("DROP TABLE identity_sessions");
		const response = await login();
		expect(response.status).toBe(503);
		expect(response.headers.get("Cache-Control")).toBe("no-store");
		const text = await response.text();
		for (const secret of [credential, id, "identity_sessions"]) expect(text).not.toContain(secret);
		expect(db.prepare("SELECT * FROM identities").all()).toEqual([]);
	});

	it("requires a live bearer token even before scheduled cleanup and keeps the identity", async () => {
		const { sessionToken } = await (await login()).json<{ sessionToken: string }>();
		for (const auth of ["", sessionToken, `Basic ${sessionToken}`, `Bearer ${credential}`, `Bearer ${hash(sessionToken)}`]) {
			expect((await me(auth)).status).toBe(401);
		}
		vi.mocked(Date.now).mockReturnValue((now + 86399) * 1000);
		expect((await me(`Bearer ${sessionToken}`)).status).toBe(200);
		const next = await (await login()).json<{ sessionToken: string }>();
		vi.mocked(Date.now).mockReturnValue((now + 86400) * 1000);
		expect((await me(`Bearer ${sessionToken}`)).status).toBe(401);
		await worker.scheduled({} as ScheduledController, env);
		expect(db.prepare("SELECT token_hash FROM identity_sessions").all()).toEqual([{ token_hash: hash(next.sessionToken) }]);
		expect((await me(`Bearer ${next.sessionToken}`)).status).toBe(200);
		expect(db.prepare("SELECT id FROM identities").all()).toEqual([{ id }]);
	});

	it("enforces the exact login fields, JSON type, verbs and rate limit before registration", async () => {
		for (const body of [null, [], { id }, { id, credential, install: "private" }, { id, credential: [credential] },
			{ id: id.toUpperCase(), credential }, { id: id.slice(1), credential }, { id, credential: credential.toUpperCase() },
			{ id, credential: credential.slice(1) }, { id, credential: `${credential} ` }]) {
			expect((await login(body)).status).toBe(400);
		}
		expect((await login({ id, credential }, "text/plain")).status).toBe(415);
		expect((await worker.fetch(new IncomingRequest(`${base}/login`), env)).status).toBe(405);
		expect((await worker.fetch(new IncomingRequest(`${base}/me`, { method: "POST" }), env)).status).toBe(405);
		allowed = false;
		for (const response of [await login(), await me()]) {
			expect(response.status).toBe(429);
			expect(response.headers.get("Cache-Control")).toBe("no-store");
		}
		expect(db.prepare("SELECT * FROM identities").all()).toEqual([]);
	});
});
