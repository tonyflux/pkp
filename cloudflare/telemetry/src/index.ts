/**
 * PKP's daily active installation reports. Current unreleased source defaults
 * statistics on with a one-time notice and easy opt-out, not a consent gate.
 * One row per (install, local day) records presence, never launch frequency or
 * feature behavior. Repeated reports replace that row without increasing the
 * active installation count. Only installations that successfully report appear.
 *
 * The install id is a random UUID the app forgets when statistics are disabled.
 * Incoming count maps are bounded and checked, then discarded; only app.open=1
 * is stored. The address is used for rate limiting, not stored in the database.
 * Reports are unauthenticated and can be forged; rate limiting does not
 * establish their authenticity.
 */

import { authenticatedIdentity, claimIdentityCreation, loginIdentity } from "./identity";
import { activateLicense, verifyLicense } from "./license";

const MAX_BODY_BYTES = 32 * 1024;
const MAX_DAYS = 31;
const MAX_ENTRIES = 64;
const MAX_COUNT = 1_000_000;
// A local day may run a day ahead of UTC; one past this many days back is
// a clock that is wrong, not a backlog.
const PAST_DAYS = 35;
const DAY_MS = 86_400_000;

const INSTALL = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
const ROTATING_HASH = /^[0-9a-f]{32}$/;
const VERSION = /^[0-9A-Za-z][0-9A-Za-z.+-]{0,31}$/;
const OS: Record<string, true> = { darwin: true, windows: true, linux: true };
const ARCH: Record<string, true> = { arm64: true, amd64: true };
const LOCALE = /^[a-z]{2}(-[A-Za-z]{2,4})?$/;
const DAY = /^[0-9]{4}-[0-9]{2}-[0-9]{2}$/;
const NAME = /^[a-z][a-z0-9_]{0,23}(\.[a-z0-9_]{1,24})?$/;

/** A checked report containing only installation metadata and active dates. */
export interface Report {
	install: string;
	version: string;
	os: string;
	arch: string;
	locale: string;
	days: { day: string; user_day: string; user_month: string }[];
}

/** A JSON error the app can read, never echoing what was sent. */
function problem(status: number, error: string, message: string, headers: Record<string, string> = {}): Response {
	return Response.json({ error, message }, { status, headers: { ...headers, "Cache-Control": "no-store" } });
}

async function identityResponse(result: Promise<{ id: string } | { claimed: boolean } | null>): Promise<Response> {
	try {
		const data = await result;
		if (!data) return problem(401, "unauthorized", "Authentication failed.");
		if ("claimed" in data && !data.claimed) return problem(409, "creation_pending", "Identity creation is in progress.");
		return Response.json(data, { headers: { "Cache-Control": "no-store" } });
	} catch {
		return problem(503, "unavailable", "Identity service temporarily unavailable.");
	}
}

function isObject(v: unknown): v is Record<string, unknown> {
	return typeof v === "object" && v !== null && !Array.isArray(v);
}

function isDay(v: unknown, now: number): v is string {
	if (typeof v !== "string" || !DAY.test(v)) return false;
	const t = Date.parse(`${v}T00:00:00Z`);
	// Date.parse rolls 2026-02-31 over; a real date reads back the same.
	if (Number.isNaN(t) || new Date(t).toISOString().slice(0, 10) !== v) return false;
	return t >= now - PAST_DAYS * DAY_MS && t <= now + DAY_MS;
}

/** The report in body, or why it is not one. */
export function parseReport(body: unknown, now: number): Report | string {
	if (!isObject(body)) return "the body is not a JSON object";
	const { install, version, os, arch, locale, days } = body;
	if (typeof install !== "string" || !INSTALL.test(install)) return "install";
	if (typeof version !== "string" || !VERSION.test(version)) return "version";
	if (typeof os !== "string" || !Object.hasOwn(OS, os)) return "os";
	if (typeof arch !== "string" || !Object.hasOwn(ARCH, arch)) return "arch";
	if (typeof locale !== "string" || !LOCALE.test(locale)) return "locale";
	if (!Array.isArray(days) || days.length === 0 || days.length > MAX_DAYS) return "days";
	const seen = new Set<string>();
	const checked: Report["days"] = [];
	for (const d of days) {
		if (!isObject(d) || !isDay(d.day, now) || seen.has(d.day)) return "days[].day";
		seen.add(d.day);
		if (!isObject(d.counts)) return "days[].counts";
		const entries = Object.entries(d.counts);
		if (entries.length > MAX_ENTRIES) return "days[].counts";
		for (const [name, n] of entries) {
			if (!NAME.test(name) || !Number.isSafeInteger(n) || (n as number) < 0 || (n as number) > MAX_COUNT) {
				return "days[].counts";
			}
		}
		if (d.user_day !== undefined && d.user_day !== "" && (typeof d.user_day !== "string" || !ROTATING_HASH.test(d.user_day))) {
			return "days[].user_day";
		}
		if (d.user_month !== undefined && d.user_month !== "" && (typeof d.user_month !== "string" || !ROTATING_HASH.test(d.user_month))) {
			return "days[].user_month";
		}
		checked.push({
			day: d.day,
			user_day: typeof d.user_day === "string" && d.user_day !== "" ? d.user_day : "",
			user_month: typeof d.user_month === "string" && d.user_month !== "" ? d.user_month : "",
		});
	}
	return { install, version, os, arch, locale, days: checked };
}

/** The body as text, or null once it passes MAX_BODY_BYTES. */
async function readLimited(body: ReadableStream<Uint8Array> | null, max = MAX_BODY_BYTES): Promise<string | null> {
	if (!body) return "";
	const reader = body.getReader();
	const chunks: Uint8Array[] = [];
	let size = 0;
	for (;;) {
		const { done, value } = await reader.read();
		if (done) break;
		size += value.byteLength;
		if (size > max) {
			await reader.cancel();
			return null;
		}
		chunks.push(value);
	}
	const all = new Uint8Array(size);
	let at = 0;
	for (const c of chunks) {
		all.set(c, at);
		at += c.byteLength;
	}
	return new TextDecoder("utf-8", { fatal: true, ignoreBOM: false }).decode(all);
}

const UPSERT = `INSERT INTO daily (install_id, day, version, os, arch, locale, counts, updated_at, user_day, user_month)
VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10)
ON CONFLICT (install_id, day) DO UPDATE SET
	version = excluded.version, os = excluded.os, arch = excluded.arch, locale = excluded.locale,
	counts = excluded.counts, updated_at = excluded.updated_at,
	user_day = CASE WHEN excluded.user_day != '' THEN excluded.user_day ELSE daily.user_day END,
	user_month = CASE WHEN excluded.user_month != '' THEN excluded.user_month ELSE daily.user_month END`;

/** Keeps only daily presence; historical rows are untouched unless reported again. */
export async function store(db: D1Database, r: Report, now: number): Promise<void> {
	const at = Math.floor(now / 1000);
	await db.batch(
		r.days.map((d) =>
			db.prepare(UPSERT).bind(r.install, d.day, r.version, r.os, r.arch, r.locale, '{"app.open":1}', at, d.user_day, d.user_month),
		),
	);
}

const JSON_CT = /^application\/json\s*(?:;\s*charset\s*=\s*(?:utf-8|"utf-8")\s*)?$/i;

export default {
	async fetch(request, env): Promise<Response> {
		const url = new URL(request.url);
		const crash = url.pathname === "/v1/crashes";
		const licActivate = url.pathname === "/v1/license/activate";
		const licVerify = url.pathname === "/v1/license/verify";
		const login = url.pathname === "/v1/identity/login";
		const claim = url.pathname === "/v1/identity/claim";
		const me = url.pathname === "/v1/identity/me";
		const identity = login || claim || me;
		if (url.pathname !== "/v1/usage" && !crash && !licActivate && !licVerify && !identity) {
			return problem(404, "not_found", "Nothing is served here.");
		}
		const method = me ? "GET" : "POST";
		if (request.method !== method) {
			return problem(405, "method_not_allowed", `Only ${method} is served.`, { Allow: method });
		}
		const ip = request.headers.get("cf-connecting-ip") ?? "";
		const { success } = await env.LIMITER.limit({ key: identity ? `identity:${ip}` : ip });
		if (!success) {
			return problem(429, "rate_limited", "Too many requests; try again later.", { "Retry-After": "60" });
		}
		if (me) return identityResponse(authenticatedIdentity(env.DB, request, Date.now()));
		if ((crash || licActivate || licVerify || identity) && !JSON_CT.test(request.headers.get("content-type") ?? "")) {
			return problem(415, "unsupported_media_type", "Use application/json.");
		}
		const max = crash ? 128 * 1024 : MAX_BODY_BYTES;
		const declared = Number(request.headers.get("content-length") ?? "0");
		if (declared > max) {
			return problem(413, "too_large", "The report is too large.");
		}
		let text: string | null;
		try {
			text = await readLimited(request.body, max);
		} catch {
			return problem(400, "bad_json", "The body is not valid UTF-8.");
		}
		if (text === null) {
			return problem(413, "too_large", "The report is too large.");
		}
		let body: unknown;
		try {
			body = JSON.parse(text);
		} catch {
			return problem(400, "bad_json", "The body is not JSON.");
		}
		if (claim) {
			if (!isObject(body) || Object.keys(body).length !== 1 ||
				typeof body.scope !== "string" || !/^[0-9a-f]{64}$/.test(body.scope)) {
				return problem(400, "bad_request", "Invalid request body.");
			}
			return identityResponse(claimIdentityCreation(env.DB, body.scope, Date.now()));
		}
		if (login) {
			if (!isObject(body) || Object.keys(body).length !== 2 ||
				typeof body.id !== "string" || !/^pkp_[0-9a-f]{32}$/.test(body.id) ||
				typeof body.credential !== "string" || !/^[0-9a-f]{64}$/.test(body.credential)) {
				return problem(400, "bad_request", "Invalid request body.");
			}
			return identityResponse(loginIdentity(env.DB, body.id, body.credential, Date.now()));
		}
		if (licActivate || licVerify) {
			try {
				const res = licActivate
					? await activateLicense(env.DB, env.LICENSE_SIGNING_KEY, body, Date.now())
					: await verifyLicense(env.DB, body, Date.now());
				return Response.json(res.body, { status: res.status, headers: { "Cache-Control": "no-store" } });
			} catch (err) {
				console.error("License request failed", err instanceof Error ? err.message : "error");
				return problem(503, "unavailable", "License service temporarily unavailable.");
			}
		}
		if (crash) {
			if (!isObject(body) || Object.keys(body).length !== 2 || typeof body.id !== "string" || !INSTALL.test(body.id) ||
				typeof body.report !== "string" || !body.report.trim().length || !body.report.isWellFormed()) {
				return problem(400, "bad_report", "The crash report is not valid.");
			}
			if (new TextEncoder().encode(body.report).byteLength > 120 * 1024) {
				return problem(413, "too_large", "The report is too large.");
			}
			try {
				const results = await env.DB.batch<{ report: string }>([
					env.DB.prepare("INSERT OR IGNORE INTO crashes (id, report, received_at) VALUES (?, ?, ?)").bind(body.id, body.report, Math.floor(Date.now() / 1000)),
					env.DB.prepare("SELECT report FROM crashes WHERE id = ?").bind(body.id),
				]);
				if (results[1].results[0]?.report !== body.report) return problem(409, "conflict", "This report ID is already in use.");
			} catch {
				return problem(503, "unavailable", "The report was not kept; send it again later.");
			}
			return new Response(null, { status: 204, headers: { "Cache-Control": "no-store" } });
		}
		const now = Date.now();
		const report = parseReport(body, now);
		if (typeof report === "string") {
			return problem(400, "bad_report", `The report's ${report} is not valid.`);
		}
		try {
			await store(env.DB, report, now);
		} catch (err) {
			console.error("D1 did not keep a report", err instanceof Error ? err.message : "error");
			return problem(503, "unavailable", "The report was not kept; send it again later.");
		}
		return new Response(null, { status: 204 });
	},
	async scheduled(_event, env): Promise<void> {
		const nowMs = Date.now();
		const now = Math.floor(nowMs / 1000);
		await env.DB.batch([
			// Daily execution plus 29 days ensures deletion within 30 days of receipt.
			env.DB.prepare("DELETE FROM crashes WHERE received_at <= ?").bind(now - 29 * 86400),
			env.DB.prepare("DELETE FROM identity_sessions WHERE expires_at <= ?").bind(now),
			env.DB.prepare("DELETE FROM identity_claims WHERE expires_at_ms <= ?").bind(nowMs),
		]);
	},
} satisfies ExportedHandler<Env>;
