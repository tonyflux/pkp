import { generateKeyPairSync } from "node:crypto";
import type { DatabaseSync } from "node:sqlite";
import { beforeEach, describe, expect, it } from "vitest";
import admin from "../src/admin/index";
import worker from "../src/index";
import { canonicalLicensePayload, signLicenseDocument, type LicenseDocument } from "../src/license";
import { d1, database } from "./d1";

const SPKI_ED25519_PREFIX = new Uint8Array([
	0x30, 0x2a, 0x30, 0x05, 0x06, 0x03,
	0x2b, 0x65, 0x70, 0x03, 0x21, 0x00,
]);

async function verifyLicenseDocument(doc: LicenseDocument, pubKeyBase64: string): Promise<boolean> {
	const rawPub = Uint8Array.from(Buffer.from(pubKeyBase64, "base64"));
	const sig = Uint8Array.from(Buffer.from(doc.signature, "base64"));
	if (rawPub.byteLength !== 32 || sig.byteLength !== 64) return false;
	try {
		const payload = canonicalLicensePayload(doc);
		const spki = new Uint8Array(SPKI_ED25519_PREFIX.length + rawPub.length);
		spki.set(SPKI_ED25519_PREFIX, 0);
		spki.set(rawPub, SPKI_ED25519_PREFIX.length);
		const key = await crypto.subtle.importKey("spki", spki, { name: "Ed25519" }, false, ["verify"]);
		return await crypto.subtle.verify("Ed25519", key, sig, payload);
	} catch {
		return false;
	}
}

const IncomingRequest = Request<unknown, IncomingRequestCfProperties>;

function generateEd25519Base64(): { seedBase64: string; pubBase64: string } {
	const { publicKey, privateKey } = generateKeyPairSync("ed25519");
	const pkcs8 = privateKey.export({ format: "der", type: "pkcs8" }) as Buffer;
	const spki = publicKey.export({ format: "der", type: "spki" }) as Buffer;
	return {
		seedBase64: pkcs8.subarray(pkcs8.length - 32).toString("base64"),
		pubBase64: spki.subarray(spki.length - 32).toString("base64"),
	};
}

let db: DatabaseSync;
let seedBase64: string;
let pubBase64: string;

function makeEnv(): Env {
	return {
		DB: d1(db),
		LIMITER: {
			async limit() {
				return { success: true };
			},
		},
		LICENSE_SIGNING_KEY: seedBase64,
	} as Env;
}

function adminCall(path: string, init: { method?: string; body?: unknown } = {}): Promise<Response> {
	const ctx = {
		waitUntil() {},
		passThroughOnException() {},
		props: {},
		access: { aud: "test", getIdentity: async () => ({ email: "owner@example.com" }) },
	} as unknown as ExecutionContext;
	const headers: Record<string, string> = {};
	if (init.method === "POST") {
		headers.Origin = "https://admin.test";
		headers["Sec-Fetch-Site"] = "same-origin";
		headers["Content-Type"] = "application/json";
	}
	return admin.fetch(
		new Request(`https://admin.test${path}`, {
			method: init.method ?? "GET",
			headers,
			body: init.body !== undefined ? JSON.stringify(init.body) : undefined,
		}),
		{ DB: d1(db) },
		ctx,
	);
}

function publicCall(path: string, body: unknown): Promise<Response> {
	return worker.fetch(
		new IncomingRequest(`https://telemetry.test${path}`, {
			method: "POST",
			headers: { "cf-connecting-ip": "203.0.113.9", "Content-Type": "application/json" },
			body: JSON.stringify(body),
		}),
		makeEnv(),
	);
}

beforeEach(() => {
	db = database();
	({ seedBase64, pubBase64 } = generateEd25519Base64());
});

describe("licenses", () => {
	it("creates, activates with Ed25519 signature, verifies across devices, and enforces limits", async () => {
		const createRes = await adminCall("/api/licenses", {
			method: "POST",
			body: { tier: "pro", features: ["sync", "custom"], maxDevices: 2, durationDays: 365, email: "u@example.com" },
		});
		expect(createRes.status).toBe(201);
		const created = (await createRes.json()) as {
			license: { id: string };
			activationCode: string;
		};
		expect(created.license.id).toMatch(/^lic_[0-9a-f]{24}$/);
		expect(created.activationCode).toMatch(/^PKP-[0-9A-F]{8}-[0-9A-F]{8}-[0-9A-F]{8}$/);

		// Activate on device-1 bound to pikpakUserId user-1.
		const actRes = await publicCall("/v1/license/activate", {
			code: created.activationCode,
			pikpakUserId: "user-1",
			deviceId: "device-1",
		});
		expect(actRes.status).toBe(200);
		const activated = (await actRes.json()) as { license: LicenseDocument; deviceCount: number; maxDevices: number };
		expect(activated.deviceCount).toBe(1);
		expect(activated.maxDevices).toBe(2);
		expect(activated.license.pikpakUserId).toBe("user-1");
		expect(activated.license.features).toEqual(["custom", "sync"]);
		expect(await verifyLicenseDocument(activated.license, pubBase64)).toBe(true);

		// Tampering with user_id invalidates signature.
		expect(await verifyLicenseDocument({ ...activated.license, pikpakUserId: "user-2" }, pubBase64)).toBe(false);

		// Code cannot be reused.
		const reuseRes = await publicCall("/v1/license/activate", {
			code: created.activationCode,
			pikpakUserId: "user-1",
			deviceId: "device-2",
		});
		expect(reuseRes.status).toBe(409);

		// Second device roams seamlessly using roamToken.
		const verify2 = await publicCall("/v1/license/verify", {
			licenseId: activated.license.licenseId,
			pikpakUserId: "user-1",
			roamToken: activated.license.roamToken,
			deviceId: "device-2",
		});
		expect(verify2.status).toBe(200);
		const v2Body = (await verify2.json()) as { valid: boolean; deviceCount: number };
		expect(v2Body.valid).toBe(true);
		expect(v2Body.deviceCount).toBe(2);

		// Different PikPak userId is rejected even with valid roamToken.
		const wrongUser = await publicCall("/v1/license/verify", {
			licenseId: activated.license.licenseId,
			pikpakUserId: "user-evil",
			roamToken: activated.license.roamToken,
			deviceId: "device-2",
		});
		expect(wrongUser.status).toBe(403);
		expect((await wrongUser.json() as { error: string }).error).toBe("owner_mismatch");

		// Third device exceeds maxDevices=2.
		const limitRes = await publicCall("/v1/license/verify", {
			licenseId: activated.license.licenseId,
			pikpakUserId: "user-1",
			roamToken: activated.license.roamToken,
			deviceId: "device-3",
		});
		expect(limitRes.status).toBe(403);
		expect((await limitRes.json() as { error: string }).error).toBe("device_limit");

		// Re-verifying an existing device still succeeds.
		const existingRes = await publicCall("/v1/license/verify", {
			licenseId: activated.license.licenseId,
			pikpakUserId: "user-1",
			roamToken: activated.license.roamToken,
			deviceId: "device-1",
		});
		expect(existingRes.status).toBe(200);

		// Listing shows deviceCount = 2.
		const listRes = await adminCall("/api/licenses");
		expect(listRes.status).toBe(200);
		const listed = (await listRes.json()) as { licenses: { id: string; deviceCount: number }[] };
		expect(listed.licenses[0]).toMatchObject({ id: created.license.id, deviceCount: 2 });
	});

	it("supports rebind codes for switching PikPak accounts and revoking licenses", async () => {
		const createRes = await adminCall("/api/licenses", { method: "POST", body: { tier: "pro" } });
		const created = (await createRes.json()) as { license: { id: string }; activationCode: string };

		const act1 = await publicCall("/v1/license/activate", {
			code: created.activationCode,
			pikpakUserId: "user-a",
			deviceId: "dev-a",
		});
		const doc1 = ((await act1.json()) as { license: LicenseDocument }).license;

		// Recovery code without allowRebind rejects a different pikpakUserId.
		const sameOwnerCodeRes = await adminCall(`/api/licenses/${created.license.id}/codes`, {
			method: "POST",
			body: { allowRebind: false },
		});
		const sameOwnerCode = ((await sameOwnerCodeRes.json()) as { activationCode: string }).activationCode;
		const rejected = await publicCall("/v1/license/activate", {
			code: sameOwnerCode,
			pikpakUserId: "user-b",
			deviceId: "dev-b",
		});
		expect(rejected.status).toBe(403);
		expect((await rejected.json() as { error: string }).error).toBe("owner_mismatch");

		// Rebind code allows moving to user-b and rotates roamToken.
		const rebindCodeRes = await adminCall(`/api/licenses/${created.license.id}/codes`, {
			method: "POST",
			body: { allowRebind: true },
		});
		const rebindCode = ((await rebindCodeRes.json()) as { activationCode: string }).activationCode;
		const act2 = await publicCall("/v1/license/activate", {
			code: rebindCode,
			pikpakUserId: "user-b",
			deviceId: "dev-b",
		});
		expect(act2.status).toBe(200);
		const doc2 = ((await act2.json()) as { license: LicenseDocument }).license;
		expect(doc2.pikpakUserId).toBe("user-b");
		expect(doc2.roamToken).not.toBe(doc1.roamToken);
		expect(await verifyLicenseDocument(doc2, pubBase64)).toBe(true);

		// Old roamToken and old user are rejected.
		const oldVerify = await publicCall("/v1/license/verify", {
			licenseId: doc1.licenseId,
			pikpakUserId: "user-a",
			roamToken: doc1.roamToken,
			deviceId: "dev-a",
		});
		expect(oldVerify.status).toBe(403);

		// Revoking blocks verification immediately.
		const revokeRes = await adminCall(`/api/licenses/${created.license.id}/revoke`, { method: "POST" });
		expect(revokeRes.status).toBe(200);
		const postRevoke = await publicCall("/v1/license/verify", {
			licenseId: doc2.licenseId,
			pikpakUserId: "user-b",
			roamToken: doc2.roamToken,
			deviceId: "dev-b",
		});
		expect(postRevoke.status).toBe(403);
		expect((await postRevoke.json() as { error: string }).error).toBe("license_revoked");
	});

	it("matches Go crypto/ed25519 deterministic test vector byte-for-byte", async () => {
		const seed = Buffer.alloc(32, 0x42).toString("base64");
		const goPub = "IVL40Zt5HSRFMkLhXy6rbLfP+ntqXtMAl5YOBpiB2xI=";
		const goSig = "uuycK5z36biCxeT2rlo4mQ1+ZIjmAoWzfdiVdMUszKbBxcen9AK1r5pYjq265NwLekVsw60ymX19CpBOve5+CA==";

		const signed = await signLicenseDocument(
			{
				version: 1,
				licenseId: "lic_0123456789abcdef01234567",
				pikpakUserId: "user-vec-1",
				tier: "pro",
				features: ["sync", "custom"],
				issuedAt: "2026-12-17T00:00:00Z",
				expiresAt: "2027-12-17T00:00:00Z",
				roamToken: "pkp_roam_" + "a".repeat(64),
			},
			seed,
		);
		expect(signed.signature).toBe(goSig);
		expect(await verifyLicenseDocument(signed, goPub)).toBe(true);
	});

	it("rejects expired codes, expired licenses, missing signing key, and unauthorized/oversized admin calls", async () => {
		// Unauthenticated or cross-origin admin requests are refused.
		const noAccess = await admin.fetch(
			new Request("https://admin.test/api/licenses"),
			{ DB: d1(db) },
			{ waitUntil() {}, passThroughOnException() {}, props: {} } as unknown as ExecutionContext,
		);
		expect(noAccess.status).toBe(403);

		const badOrigin = await admin.fetch(
			new Request("https://admin.test/api/licenses", {
				method: "POST",
				headers: { Origin: "https://evil.example", "Sec-Fetch-Site": "cross-site" },
				body: "{}",
			}),
			{ DB: d1(db) },
			{
				waitUntil() {},
				passThroughOnException() {},
				props: {},
				access: { aud: "test", getIdentity: async () => ({ email: "owner@example.com" }) },
			} as unknown as ExecutionContext,
		);
		expect(badOrigin.status).toBe(403);

		const tooLarge = await adminCall("/api/licenses", {
			method: "POST",
			body: { note: "x".repeat(40 * 1024) },
		});
		expect(tooLarge.status).toBe(413);

		// Missing signing key returns 503.
		const noKeyRes = await worker.fetch(
			new IncomingRequest("https://telemetry.test/v1/license/activate", {
				method: "POST",
				headers: { "cf-connecting-ip": "203.0.113.9", "Content-Type": "application/json" },
				body: JSON.stringify({ code: "PKP-12345678", pikpakUserId: "u1", deviceId: "d1" }),
			}),
			{ ...makeEnv(), LICENSE_SIGNING_KEY: undefined },
		);
		expect(noKeyRes.status).toBe(503);

		// Expired activation code returns 410.
		const createRes = await adminCall("/api/licenses", { method: "POST", body: { tier: "pro", durationDays: 10 } });
		const created = (await createRes.json()) as { license: { id: string }; activationCode: string };
		db.prepare("UPDATE license_activation_codes SET expires_at = 1 WHERE license_id = ?").run(created.license.id);
		const expiredCodeRes = await publicCall("/v1/license/activate", {
			code: created.activationCode,
			pikpakUserId: "u1",
			deviceId: "d1",
		});
		expect(expiredCodeRes.status).toBe(410);
		expect((await expiredCodeRes.json() as { error: string }).error).toBe("code_expired");

		// Expired license returns 403 license_expired on both activate and verify.
		const freshCodeRes = await adminCall(`/api/licenses/${created.license.id}/codes`, { method: "POST", body: {} });
		const freshCode = ((await freshCodeRes.json()) as { activationCode: string }).activationCode;
		const okAct = await publicCall("/v1/license/activate", { code: freshCode, pikpakUserId: "u1", deviceId: "d1" });
		const doc = ((await okAct.json()) as { license: LicenseDocument }).license;
		db.prepare("UPDATE licenses SET expires_at = 1 WHERE id = ?").run(created.license.id);
		const expiredVerify = await publicCall("/v1/license/verify", {
			licenseId: doc.licenseId,
			pikpakUserId: "u1",
			roamToken: doc.roamToken,
			deviceId: "d1",
		});
		expect(expiredVerify.status).toBe(403);
		expect((await expiredVerify.json() as { error: string }).error).toBe("license_expired");
	});
});
