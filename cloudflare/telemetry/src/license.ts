/**
 * Paid PKP roaming licenses: Ed25519 signing/verification, one-time activation
 * codes (with optional PikPak account rebinding), and per-license device limits.
 */

const PKCS8_ED25519_PREFIX = new Uint8Array([
	0x30, 0x2e, 0x02, 0x01, 0x00, 0x30, 0x05, 0x06,
	0x03, 0x2b, 0x65, 0x70, 0x04, 0x22, 0x04, 0x20,
]);

const CONTROL_CHARS = /[\u0000-\u001f\u007f]/;
const LICENSE_ID_RE = /^lic_[0-9a-f]{24}$/;
const CODE_RE = /^[A-Za-z0-9_-]{8,128}$/;
const ROAM_TOKEN_RE = /^pkp_roam_[0-9a-f]{64}$/;
const TIER_RE = /^[a-z0-9_-]{1,32}$/;
const FEATURE_RE = /^[a-z0-9_.-]{1,32}$/;

export interface LicenseDocument {
	version: number;
	licenseId: string;
	pikpakUserId: string;
	tier: string;
	features: string[];
	issuedAt: string;
	expiresAt: string;
	roamToken: string;
	signature: string;
}

export interface LicenseResult {
	status: number;
	body: Record<string, unknown>;
}

interface LicenseRow {
	id: string;
	pikpak_user_id: string;
	tier: string;
	features: string;
	status: string;
	roam_token_hash: string;
	max_devices: number;
	email: string;
	note: string;
	issued_at: number;
	expires_at: number;
	updated_at: number;
}

interface CodeJoinRow extends LicenseRow {
	code_hash: string;
	allow_rebind: number;
	code_expires_at: number;
	used_at: number;
}

function isObject(v: unknown): v is Record<string, unknown> {
	return typeof v === "object" && v !== null && !Array.isArray(v);
}

function cleanField(v: unknown, maxLen = 128): string | null {
	if (typeof v !== "string") return null;
	const trimmed = v.trim();
	if (!trimmed || trimmed.length > maxLen || CONTROL_CHARS.test(trimmed)) return null;
	return trimmed;
}

function toBase64(bytes: Uint8Array): string {
	let bin = "";
	for (const b of bytes) bin += String.fromCharCode(b);
	return btoa(bin);
}

function fromBase64(text: string): Uint8Array | null {
	try {
		const bin = atob(text.trim());
		const out = new Uint8Array(bin.length);
		for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
		return out;
	} catch {
		return null;
	}
}

function constantTimeEqualHex(a: string, b: string): boolean {
	if (a.length !== b.length || a.length === 0) return false;
	let diff = 0;
	for (let i = 0; i < a.length; i++) {
		diff |= a.charCodeAt(i) ^ b.charCodeAt(i);
	}
	return diff === 0;
}

export async function sha256Hex(text: string): Promise<string> {
	const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(text));
	return Array.from(new Uint8Array(digest), (b) => b.toString(16).padStart(2, "0")).join("");
}

export function randomHex(byteCount: number): string {
	const buf = new Uint8Array(byteCount);
	crypto.getRandomValues(buf);
	return Array.from(buf, (b) => b.toString(16).padStart(2, "0")).join("");
}

export function normalizeFeatures(features: string[]): string[] {
	const uniq = new Set<string>();
	for (const raw of features) {
		const f = raw.trim();
		if (!f || f.includes("\n") || f.includes("\r") || f.includes(",")) {
			throw new Error(`invalid feature: ${raw}`);
		}
		uniq.add(f);
	}
	return Array.from(uniq).sort();
}

export function canonicalLicensePayload(doc: Omit<LicenseDocument, "signature">): Uint8Array {
	const fields = [doc.licenseId, doc.pikpakUserId, doc.tier, doc.issuedAt, doc.expiresAt, doc.roamToken];
	for (const f of fields) {
		if (!f || f.includes("\n") || f.includes("\r")) {
			throw new Error("invalid license field");
		}
	}
	if (doc.version !== 1) throw new Error("unsupported license version");
	const features = normalizeFeatures(doc.features);
	const text = [
		"pkp-license-v1",
		String(doc.version),
		doc.licenseId,
		doc.pikpakUserId,
		doc.tier,
		features.join(","),
		doc.issuedAt,
		doc.expiresAt,
		doc.roamToken,
	].join("\n");
	return new TextEncoder().encode(text);
}

export async function signLicenseDocument(
	doc: Omit<LicenseDocument, "signature">,
	seedBase64: string,
): Promise<LicenseDocument> {
	const seed = fromBase64(seedBase64);
	if (!seed || seed.byteLength !== 32) {
		throw new Error("LICENSE_SIGNING_KEY must be a base64 32-byte Ed25519 seed");
	}
	const features = normalizeFeatures(doc.features);
	const normalized: Omit<LicenseDocument, "signature"> = { ...doc, features };
	const payload = canonicalLicensePayload(normalized);

	const pkcs8 = new Uint8Array(PKCS8_ED25519_PREFIX.length + seed.length);
	pkcs8.set(PKCS8_ED25519_PREFIX, 0);
	pkcs8.set(seed, PKCS8_ED25519_PREFIX.length);

	const key = await crypto.subtle.importKey("pkcs8", pkcs8, { name: "Ed25519" }, false, ["sign"]);
	const sig = new Uint8Array(await crypto.subtle.sign("Ed25519", key, payload));
	return { ...normalized, signature: toBase64(sig) };
}

function parseFeaturesJSON(raw: string): string[] {
	try {
		const parsed = JSON.parse(raw);
		if (!Array.isArray(parsed)) return [];
		return normalizeFeatures(parsed.filter((v): v is string => typeof v === "string"));
	} catch {
		return [];
	}
}

function formatISO(unixSec: number): string {
	return new Date(unixSec * 1000).toISOString().replace(".000Z", "Z");
}

function errResult(status: number, error: string, message: string): LicenseResult {
	return { status, body: { error, message } };
}

export async function activateLicense(
	db: D1Database,
	signingKey: string | undefined,
	body: unknown,
	nowMs: number,
): Promise<LicenseResult> {
	if (!signingKey) return errResult(503, "unavailable", "License signing is not configured.");
	if (!isObject(body)) return errResult(400, "bad_request", "Invalid request body.");
	const code = cleanField(body.code, 128);
	const pikpakUserId = cleanField(body.pikpakUserId, 128);
	const deviceId = cleanField(body.deviceId, 128);
	if (!code || !CODE_RE.test(code)) return errResult(400, "bad_request", "Invalid activation code format.");
	if (!pikpakUserId) return errResult(400, "bad_request", "pikpakUserId is required.");
	if (!deviceId) return errResult(400, "bad_request", "deviceId is required.");

	const nowSec = Math.floor(nowMs / 1000);
	const codeHash = await sha256Hex(code);

	const [lookup, devLookup] = await db.batch<CodeJoinRow | { device_id: string }>([
		db
			.prepare(
				`SELECT c.code_hash, c.allow_rebind, c.expires_at AS code_expires_at, c.used_at,
					l.id, l.pikpak_user_id, l.tier, l.features, l.status, l.roam_token_hash,
					l.max_devices, l.email, l.note, l.issued_at, l.expires_at, l.updated_at
				FROM license_activation_codes AS c
				JOIN licenses AS l ON l.id = c.license_id
				WHERE c.code_hash = ?1`,
			)
			.bind(codeHash),
		db
			.prepare(
				`SELECT device_id FROM license_devices
				WHERE license_id = (SELECT license_id FROM license_activation_codes WHERE code_hash = ?1)`,
			)
			.bind(codeHash),
	]);
	const row = lookup.results[0] as CodeJoinRow | undefined;
	if (!row) return errResult(404, "invalid_code", "Activation code does not exist.");
	if (row.used_at > 0) return errResult(409, "code_used", "Activation code has already been used.");
	if (row.code_expires_at <= nowSec) return errResult(410, "code_expired", "Activation code has expired.");
	if (row.status !== "active") return errResult(403, "license_revoked", "License has been revoked.");
	if (row.expires_at <= nowSec) return errResult(403, "license_expired", "License has expired.");

	const rebinding = row.pikpak_user_id !== "" && row.pikpak_user_id !== pikpakUserId;
	if (rebinding && row.allow_rebind === 0) {
		return errResult(403, "owner_mismatch", "License is already bound to a different PikPak account.");
	}

	const existingDevices = new Set((devLookup.results as { device_id: string }[]).map((d) => d.device_id));
	if (!rebinding && !existingDevices.has(deviceId) && existingDevices.size >= row.max_devices) {
		return errResult(403, "device_limit", "Maximum activated device limit reached.");
	}

	const roamToken = `pkp_roam_${randomHex(32)}`;
	const roamTokenHash = await sha256Hex(roamToken);
	const features = parseFeaturesJSON(row.features);
	const signed = await signLicenseDocument(
		{
			version: 1,
			licenseId: row.id,
			pikpakUserId,
			tier: row.tier,
			features,
			issuedAt: formatISO(row.issued_at),
			expiresAt: formatISO(row.expires_at),
			roamToken,
		},
		signingKey,
	);

	// Single atomic write transaction: claim code, verify active+unmodified license, update devices.
	const mutations: D1PreparedStatement[] = [
		db
			.prepare(
				`UPDATE license_activation_codes
				SET used_at = ?1
				WHERE code_hash = ?2 AND used_at = 0
					AND EXISTS (SELECT 1 FROM licenses WHERE id = ?3 AND status = 'active' AND expires_at > ?1 AND roam_token_hash = ?4)
					AND (?5 = 1 OR EXISTS (SELECT 1 FROM license_devices WHERE license_id = ?3 AND device_id = ?6)
						OR (SELECT count(*) FROM license_devices WHERE license_id = ?3) < (SELECT max_devices FROM licenses WHERE id = ?3))
				RETURNING code_hash`,
			)
			.bind(nowSec, codeHash, row.id, row.roam_token_hash, rebinding ? 1 : 0, deviceId),
		db
			.prepare(
				`UPDATE licenses
				SET pikpak_user_id = ?1, roam_token_hash = ?2, updated_at = ?3
				WHERE id = ?4 AND status = 'active' AND expires_at > ?3 AND roam_token_hash = ?5
					AND EXISTS (SELECT 1 FROM license_activation_codes WHERE code_hash = ?6 AND used_at = ?3)
				RETURNING id`,
			)
			.bind(pikpakUserId, roamTokenHash, nowSec, row.id, row.roam_token_hash, codeHash),
	];
	if (rebinding) {
		mutations.push(
			db
				.prepare(
					`DELETE FROM license_devices
					WHERE license_id = ?1
						AND EXISTS (SELECT 1 FROM licenses WHERE id = ?1 AND roam_token_hash = ?2)`,
				)
				.bind(row.id, roamTokenHash),
		);
	}
	mutations.push(
		db
			.prepare(
				`INSERT INTO license_devices (license_id, device_id, first_seen_at, last_seen_at)
				SELECT ?1, ?2, ?3, ?3
				WHERE EXISTS (SELECT 1 FROM licenses WHERE id = ?1 AND roam_token_hash = ?4)
				ON CONFLICT (license_id, device_id) DO UPDATE SET last_seen_at = excluded.last_seen_at`,
			)
			.bind(row.id, deviceId, nowSec, roamTokenHash),
		db.prepare("SELECT count(*) AS cnt FROM license_devices WHERE license_id = ?1").bind(row.id),
	);

	const writeRes = await db.batch<{ code_hash?: string; id?: string; cnt?: number }>(mutations);
	if (!writeRes[0].results.length || !writeRes[1].results.length) {
		return errResult(409, "code_used", "Activation code could not be claimed; refresh and retry.");
	}
	const countRow = writeRes[writeRes.length - 1].results[0] as { cnt?: number } | undefined;
	const deviceCount = Number(countRow?.cnt ?? 1);
	return {
		status: 200,
		body: {
			license: signed,
			deviceCount,
			maxDevices: row.max_devices,
		},
	};
}

export async function verifyLicense(
	db: D1Database,
	body: unknown,
	nowMs: number,
): Promise<LicenseResult> {
	if (!isObject(body)) return errResult(400, "bad_request", "Invalid request body.");
	const licenseId = cleanField(body.licenseId, 64);
	const pikpakUserId = cleanField(body.pikpakUserId, 128);
	const roamToken = cleanField(body.roamToken, 128);
	const deviceId = cleanField(body.deviceId, 128);
	if (!licenseId || !LICENSE_ID_RE.test(licenseId)) return errResult(400, "bad_request", "Invalid licenseId.");
	if (!pikpakUserId) return errResult(400, "bad_request", "pikpakUserId is required.");
	if (!roamToken || !ROAM_TOKEN_RE.test(roamToken)) return errResult(403, "invalid_token", "Invalid roaming token.");
	if (!deviceId) return errResult(400, "bad_request", "deviceId is required.");

	const nowSec = Math.floor(nowMs / 1000);
	const tokenHash = await sha256Hex(roamToken);

	const [lookup] = await db.batch<LicenseRow>([
		db.prepare("SELECT * FROM licenses WHERE id = ?1").bind(licenseId),
	]);
	const row = lookup.results[0];
	if (!row) return errResult(403, "invalid_token", "License does not exist.");
	if (row.status !== "active") return errResult(403, "license_revoked", "License has been revoked.");
	if (row.expires_at <= nowSec) return errResult(403, "license_expired", "License has expired.");
	if (!row.pikpak_user_id || row.pikpak_user_id !== pikpakUserId) {
		return errResult(403, "owner_mismatch", "License belongs to a different PikPak account.");
	}
	if (!constantTimeEqualHex(tokenHash, row.roam_token_hash)) {
		return errResult(403, "invalid_token", "Roaming token is invalid or has been rotated.");
	}

	// Atomically register device only if already registered or below max_devices.
	const [insertRes, countRes] = await db.batch<{ device_id?: string; cnt?: number }>([
		db
			.prepare(
				`INSERT INTO license_devices (license_id, device_id, first_seen_at, last_seen_at)
				SELECT ?1, ?2, ?3, ?3
				WHERE EXISTS (SELECT 1 FROM license_devices WHERE license_id = ?1 AND device_id = ?2)
					OR (SELECT count(*) FROM license_devices WHERE license_id = ?1) < (SELECT max_devices FROM licenses WHERE id = ?1)
				ON CONFLICT (license_id, device_id) DO UPDATE SET last_seen_at = excluded.last_seen_at
				RETURNING device_id`,
			)
			.bind(row.id, deviceId, nowSec),
		db.prepare("SELECT count(*) AS cnt FROM license_devices WHERE license_id = ?1").bind(row.id),
	]);
	if (!insertRes.results.length) {
		return errResult(403, "device_limit", "Maximum activated device limit reached.");
	}

	const deviceCount = Number((countRes.results[0] as { cnt?: number } | undefined)?.cnt ?? 1);
	return {
		status: 200,
		body: {
			valid: true,
			licenseId: row.id,
			pikpakUserId: row.pikpak_user_id,
			tier: row.tier,
			features: parseFeaturesJSON(row.features),
			issuedAt: formatISO(row.issued_at),
			expiresAt: formatISO(row.expires_at),
			deviceCount,
			maxDevices: row.max_devices,
		},
	};
}

export async function createLicense(
	db: D1Database,
	body: unknown,
	nowMs: number,
): Promise<LicenseResult> {
	if (!isObject(body)) return errResult(400, "bad_request", "Invalid request body.");
	const tier = cleanField(body.tier ?? "pro", 32);
	if (!tier || !TIER_RE.test(tier)) return errResult(400, "bad_request", "Invalid tier.");

	const rawFeatures = body.features ?? ["custom"];
	if (!Array.isArray(rawFeatures) || rawFeatures.length === 0 || rawFeatures.length > 32) {
		return errResult(400, "bad_request", "features must be a non-empty array.");
	}
	const validFeatures: string[] = [];
	for (const f of rawFeatures) {
		if (typeof f !== "string" || !FEATURE_RE.test(f.trim())) {
			return errResult(400, "bad_request", "Invalid feature entry.");
		}
		validFeatures.push(f.trim());
	}
	const features = normalizeFeatures(validFeatures);

	const durationDays = Number(body.durationDays ?? 365);
	if (!Number.isSafeInteger(durationDays) || durationDays < 1 || durationDays > 36500) {
		return errResult(400, "bad_request", "Invalid durationDays.");
	}
	const maxDevices = Number(body.maxDevices ?? 5);
	if (!Number.isSafeInteger(maxDevices) || maxDevices < 1 || maxDevices > 50) {
		return errResult(400, "bad_request", "Invalid maxDevices.");
	}
	const codeTtlDays = Number(body.codeTtlDays ?? 30);
	if (!Number.isSafeInteger(codeTtlDays) || codeTtlDays < 1 || codeTtlDays > 365) {
		return errResult(400, "bad_request", "Invalid codeTtlDays.");
	}

	const email = typeof body.email === "string" ? body.email.trim().slice(0, 200) : "";
	const note = typeof body.note === "string" ? body.note.trim().slice(0, 500) : "";
	const pikpakUserId = typeof body.pikpakUserId === "string" ? body.pikpakUserId.trim().slice(0, 128) : "";
	if (CONTROL_CHARS.test(email) || CONTROL_CHARS.test(note) || CONTROL_CHARS.test(pikpakUserId)) {
		return errResult(400, "bad_request", "Control characters are not allowed.");
	}

	const nowSec = Math.floor(nowMs / 1000);
	const expiresAt = nowSec + durationDays * 86400;
	const codeExpiresAt = nowSec + codeTtlDays * 86400;
	const licenseId = `lic_${randomHex(12)}`;
	const activationCode = `PKP-${randomHex(4).toUpperCase()}-${randomHex(4).toUpperCase()}-${randomHex(4).toUpperCase()}`;
	const codeHash = await sha256Hex(activationCode);

	await db.batch([
		db
			.prepare(
				`INSERT INTO licenses (id, pikpak_user_id, tier, features, status, roam_token_hash, max_devices, email, note, issued_at, expires_at, updated_at)
				VALUES (?1, ?2, ?3, ?4, 'active', '', ?5, ?6, ?7, ?8, ?9, ?8)`,
			)
			.bind(licenseId, pikpakUserId, tier, JSON.stringify(features), maxDevices, email, note, nowSec, expiresAt),
		db
			.prepare(
				`INSERT INTO license_activation_codes (code_hash, license_id, allow_rebind, expires_at, used_at, created_at)
				VALUES (?1, ?2, 0, ?3, 0, ?4)`,
			)
			.bind(codeHash, licenseId, codeExpiresAt, nowSec),
	]);

	return {
		status: 201,
		body: {
			license: {
				id: licenseId,
				pikpakUserId,
				tier,
				features,
				status: "active",
				maxDevices,
				email,
				note,
				issuedAt: formatISO(nowSec),
				expiresAt: formatISO(expiresAt),
			},
			activationCode,
			codeExpiresAt: formatISO(codeExpiresAt),
		},
	};
}

export async function listLicenses(db: D1Database, page: number): Promise<LicenseResult> {
	const [result] = await db.batch<LicenseRow & { device_count: number }>([
		db
			.prepare(
				`SELECT l.*, (SELECT count(*) FROM license_devices AS d WHERE d.license_id = l.id) AS device_count
				FROM licenses AS l
				ORDER BY l.updated_at DESC, l.id DESC
				LIMIT 21 OFFSET ?1`,
			)
			.bind(page * 20),
	]);
	const rows = result.results.slice(0, 20).map((r) => ({
		id: r.id,
		pikpakUserId: r.pikpak_user_id,
		tier: r.tier,
		features: parseFeaturesJSON(r.features),
		status: r.status,
		maxDevices: r.max_devices,
		deviceCount: r.device_count,
		email: r.email,
		note: r.note,
		issuedAt: formatISO(r.issued_at),
		expiresAt: formatISO(r.expires_at),
		updatedAt: formatISO(r.updated_at),
	}));
	return { status: 200, body: { licenses: rows, more: result.results.length > 20 } };
}

export async function revokeLicense(db: D1Database, licenseId: string, nowMs: number): Promise<LicenseResult> {
	if (!LICENSE_ID_RE.test(licenseId)) return errResult(400, "bad_request", "Invalid license id.");
	const nowSec = Math.floor(nowMs / 1000);
	const [res] = await db.batch<{ id: string }>([
		db
			.prepare("UPDATE licenses SET status = 'revoked', roam_token_hash = '', updated_at = ?1 WHERE id = ?2 RETURNING id")
			.bind(nowSec, licenseId),
	]);
	if (!res.results.length) return errResult(404, "not_found", "License not found.");
	return { status: 200, body: { id: licenseId, status: "revoked" } };
}

export async function issueActivationCode(
	db: D1Database,
	licenseId: string,
	body: unknown,
	nowMs: number,
): Promise<LicenseResult> {
	if (!LICENSE_ID_RE.test(licenseId)) return errResult(400, "bad_request", "Invalid license id.");
	const payload = isObject(body) ? body : {};
	const allowRebind = payload.allowRebind === true ? 1 : 0;
	const ttlDays = Number(payload.ttlDays ?? 30);
	if (!Number.isSafeInteger(ttlDays) || ttlDays < 1 || ttlDays > 365) {
		return errResult(400, "bad_request", "Invalid ttlDays.");
	}

	const [lookup] = await db.batch<{ id: string; status: string }>([
		db.prepare("SELECT id, status FROM licenses WHERE id = ?1").bind(licenseId),
	]);
	const row = lookup.results[0];
	if (!row) return errResult(404, "not_found", "License not found.");
	if (row.status !== "active") return errResult(403, "license_revoked", "Cannot issue code for revoked license.");

	const nowSec = Math.floor(nowMs / 1000);
	const expiresAt = nowSec + ttlDays * 86400;
	const activationCode = `PKP-${randomHex(4).toUpperCase()}-${randomHex(4).toUpperCase()}-${randomHex(4).toUpperCase()}`;
	const codeHash = await sha256Hex(activationCode);

	await db.batch([
		db
			.prepare(
				`INSERT INTO license_activation_codes (code_hash, license_id, allow_rebind, expires_at, used_at, created_at)
				VALUES (?1, ?2, ?3, ?4, 0, ?5)`,
			)
			.bind(codeHash, licenseId, allowRebind, expiresAt, nowSec),
	]);

	return {
		status: 201,
		body: {
			licenseId,
			activationCode,
			allowRebind: allowRebind === 1,
			codeExpiresAt: formatISO(expiresAt),
		},
	};
}
