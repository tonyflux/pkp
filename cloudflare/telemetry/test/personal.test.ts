import { createHash, generateKeyPairSync, sign } from "node:crypto";
import { DatabaseSync } from "node:sqlite";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import schema from "../migrations-personal/0001_personal.sql";
import worker from "../src/personal";
import { d1 } from "./d1";

const IncomingRequest = Request<unknown, IncomingRequestCfProperties>;
const EMPTY = { backupId: "", backedUpAt: "" };
const A = "a".repeat(32);
const B = "b".repeat(32);
let db: DatabaseSync;
let allowed: boolean;

beforeEach(() => {
	db = new DatabaseSync(":memory:");
	db.exec(schema);
	allowed = true;
});
afterEach(() => db.close());

function env() {
	return { DB: d1(db), LIMITER: { limit: async () => ({ success: allowed }) } };
}

async function call(method: string, path: string, token = "", body?: unknown, type = "application/json") {
	const headers: Record<string, string> = { "cf-connecting-ip": "192.0.2.1" };
	if (token) headers.Authorization = `Bearer ${token}`;
	if (body !== undefined) headers["Content-Type"] = type;
	const response = await worker.fetch(new IncomingRequest(`https://personal.test/v1/${path}`, {
		method, headers, body: typeof body === "string" || body instanceof Uint8Array ? body : JSON.stringify(body),
	}), env());
	expect(response.headers.get("Cache-Control")).toBe("no-store");
	return response;
}

function identity() {
	const pair = generateKeyPairSync("ed25519");
	const publicKey = pair.publicKey.export({ type: "spki", format: "der" }).subarray(-32).toString("hex");
	return (challenge: string, suffix = "") => ({
		publicKey, challenge,
		signature: sign(null, Buffer.from(`pkp-personal-v1\n${challenge}${suffix}`), pair.privateKey).toString("hex"),
	});
}

async function challenge() {
	const response = await call("POST", "challenge");
	expect(response.status).toBe(200);
	const data = await response.json() as { challenge: string };
	expect(data).toEqual({ challenge: expect.stringMatching(/^[a-f0-9]{64}$/) });
	return data.challenge;
}

async function login(key = identity()) {
	const proof = key(await challenge());
	const start = Math.floor(Date.now() / 1000);
	const response = await call("POST", "login", "", proof);
	expect(response.status).toBe(200);
	const session = await response.json() as { token: string; expiresAt: number } & typeof EMPTY;
	expect(session.token).toMatch(/^[a-f0-9]{64}$/);
	expect(Number.isInteger(session.expiresAt)).toBe(true);
	expect(session.expiresAt).toBeGreaterThanOrEqual(start + 1800);
	expect(session.expiresAt).toBeLessThanOrEqual(Math.floor(Date.now() / 1000) + 1800);
	return session;
}

const put = (token: string, previous: string, id: string) => call("PUT", "preferences", token, { previous, id });
const get = (token: string) => call("GET", "preferences", token);

describe("personal sessions", () => {
	it("checks the exact signed bytes before consuming a nonce and admits just one concurrent login", async () => {
		const key = identity();
		const nonce = await challenge();
		const proof = key(nonce);
		const submit = (value: unknown) => call("POST", "login", "", value);
		expect((await submit(key(nonce, "\n"))).status).toBe(401);
		expect((await submit({ ...proof, publicKey: identity()(nonce).publicKey })).status).toBe(401);
		expect(db.prepare("SELECT * FROM users").all()).toEqual([]);
		const responses = await Promise.all([submit(proof), submit(proof)]);
		expect(responses.map(r => r.status).sort()).toEqual([200, 401]);
		const session = await responses.find(r => r.ok)!.json() as { token: string; expiresAt: number };
		expect(session).toEqual({ token: expect.any(String), expiresAt: expect.any(Number), ...EMPTY });
		expect((await submit(identity()(nonce))).status).toBe(401);
		expect(db.prepare("SELECT public_key FROM users").all()).toEqual([{ public_key: proof.publicKey }]);
		expect(db.prepare("SELECT * FROM sessions").all()).toEqual([{
			token_hash: createHash("sha256").update(session.token).digest("hex"),
			public_key: proof.publicKey, expires_at: session.expiresAt,
		}]);
	});

	it("isolates keys, shares the latest pointer across devices and revokes only one session", async () => {
		const key = identity();
		const { token } = await login(key);
		const saved = await put(token, "", A);
		expect(saved.status).toBe(200);
		const pointer = await saved.json();
		expect(pointer).toEqual({ backupId: A, backedUpAt: expect.stringMatching(/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$/) });
		const otherDevice = await login(key);
		expect(otherDevice).toMatchObject(pointer as typeof EMPTY);
		expect(otherDevice.token).not.toBe(token);
		const otherUser = await login();
		expect(otherUser).toMatchObject(EMPTY);
		expect((await put(otherUser.token, A, B)).status).toBe(409);
		expect((await put(otherUser.token, "", B)).status).toBe(200);
		expect((await call("DELETE", "session", token)).status).toBe(204);
		expect((await call("DELETE", "session", token)).status).toBe(401);
		expect((await get(token)).status).toBe(401);
		expect((await put(token, A, B)).status).toBe(401);
		expect(await (await get(otherDevice.token)).json()).toEqual(pointer);
		expect(await (await get(otherUser.token)).json()).toMatchObject({ backupId: B });
	});

	it("commits only one writer with the same previous id and rejects later stale writes", async () => {
		const key = identity();
		const first = await login(key);
		const second = await login(key);
		const responses = await Promise.all([put(first.token, "", A), put(second.token, "", B)]);
		expect(responses.map(r => r.status).sort()).toEqual([200, 409]);
		const winner = responses[0].ok ? A : B;
		const next = winner === A ? B : A;
		expect(await (await get(second.token)).json()).toMatchObject({ backupId: winner });
		expect((await put(second.token, winner, next)).status).toBe(200);
		expect((await put(first.token, winner, A)).status).toBe(409);
		expect(await (await get(first.token)).json()).toMatchObject({ backupId: next });
	});

	it("enforces expiration before cron, then purges only expired rows without losing pointers", async () => {
		const key = identity();
		const { token } = await login(key);
		expect((await put(token, "", A)).status).toBe(200);
		const stale = await challenge();
		const ttl = Number(db.prepare("SELECT expires_at - unixepoch() AS ttl FROM challenges").get()!.ttl);
		expect(ttl).toBeGreaterThan(110);
		expect(ttl).toBeLessThanOrEqual(120);
		db.exec("UPDATE sessions SET expires_at = unixepoch(); UPDATE challenges SET expires_at = unixepoch()");
		expect((await get(token)).status).toBe(401);
		expect((await put(token, A, B)).status).toBe(401);
		expect((await call("DELETE", "session", token)).status).toBe(401);
		expect((await call("POST", "login", "", key(stale))).status).toBe(401);
		const active = await login(key);
		await challenge();
		db.exec("UPDATE challenges SET expires_at = 0");
		const fresh = await challenge();
		await worker.scheduled({} as ScheduledController, env());
		expect(db.prepare("SELECT challenge FROM challenges").all()).toEqual([{ challenge: fresh }]);
		expect(db.prepare("SELECT * FROM sessions").all()).toHaveLength(1);
		expect(await (await get(active.token)).json()).toMatchObject({ backupId: A });
	});

	it("refuses extra fields, invalid encodings, malformed bearer tokens and non-opaque ids", async () => {
		expect((await call("POST", "challenge", "", {})).status).toBe(400);
		expect((await call("POST", "challenge?name=private")).status).toBe(400);
		const proof = identity()(await challenge());
		for (const bad of [null, [proof], "{", new Uint8Array([0xff]), { ...proof, userId: "private" },
			{ ...proof, publicKey: "A".repeat(64) }, { ...proof, signature: "0".repeat(126) }, { ...proof, challenge: [proof.challenge] }]) {
			const res = await call("POST", "login", "", bad);
			expect(res.status).toBe(400);
			expect(await res.text()).not.toContain("private");
		}
		expect((await call("POST", "login", "", proof, "text/plain")).status).toBe(415);
		expect((await call("POST", "login", "", "x".repeat(1025))).status).toBe(413);
		for (const bad of ["", "a".repeat(64), "F".repeat(64), "secret"]) expect((await get(bad)).status).toBe(401);
		expect((await call("PUT", "preferences")).status).toBe(401);
		const { token } = await login();
		for (const bad of [{ previous: "", id: A, theme: "dark" }, { previous: null, id: A }, { id: A },
			{ previous: "", id: [A] }, { previous: "", id: "" }, { previous: "", id: A.toUpperCase() }, { previous: "", id: "https://example.com" }]) {
			expect((await call("PUT", "preferences", token, bad)).status).toBe(400);
		}
		expect((await call("DELETE", "session", token, {})).status).toBe(400);
		expect(await (await get(token)).json()).toEqual(EMPTY);
	});

	it("limits requests before writes and does not expose internal failures", async () => {
		allowed = false;
		expect((await call("POST", "challenge")).status).toBe(429);
		expect(db.prepare("SELECT * FROM challenges").all()).toEqual([]);
		allowed = true;
		db.exec("DROP TABLE challenges");
		const failed = await call("POST", "challenge");
		expect(failed.status).toBe(503);
		expect(await failed.text()).not.toContain("challenges");
	});
});
