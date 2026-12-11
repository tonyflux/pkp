import { DriveService, type LinkPreview, type TaskSummary } from "../bindings/github.com/tonyflux/pkp/internal/services";
import { transferState } from "./transfers";

const PREVIEW_LINK_RE = /(?:magnet:\?(?:[^\s"'<>）)\]】`]*?&)?xt=urn:(?:btih|btmh):[A-Za-z0-9]+[^\s"'<>）)\]】`]*|ed2k:\/\/\|file\|[^\s"'<>）)\]】`]+)/gi;

function parseLinkIdentity(url: string): { scheme: "bt" | "ed2k"; hash: string } | null {
  const m = /[?&]xt=urn:(?:btih|btmh):([A-Za-z0-9]+)/i.exec(url);
  if (m) return { scheme: "bt", hash: m[1] };
  const ed = /^ed2k:\/\/\|file\|[^|]+\|\d+\|([A-Za-z0-9]+)\|/i.exec(url);
  if (ed) return { scheme: "ed2k", hash: ed[1] };
  return null;
}

export function linkCanonicalKey(url: string): string {
  const id = parseLinkIdentity(url);
  return id ? `${id.scheme}:${id.hash.toLowerCase()}` : url.trim();
}

const BASE32_ALPHABET = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";

function decodeBase32BTIH(raw: string): string {
  let bits = 0;
  let value = 0;
  let hex = "";
  for (const ch of raw.toUpperCase()) {
    const idx = BASE32_ALPHABET.indexOf(ch);
    if (idx < 0) return "";
    value = (value << 5) | idx;
    bits += 5;
    if (bits >= 8) {
      bits -= 8;
      hex += ((value >> bits) & 0xff).toString(16).padStart(2, "0").toUpperCase();
    }
  }
  return hex.length === 40 ? hex : "";
}

export function linkMagnetHash(url: string): string {
  const hexMatch = /[?&]xt=urn:btih:([0-9a-fA-F]{40})(?:&|$)/i.exec(url);
  if (hexMatch) return hexMatch[1].toUpperCase();
  const b32Match = /[?&]xt=urn:btih:([A-Za-z2-7]{32})(?:&|$)/i.exec(url);
  return b32Match ? decodeBase32BTIH(b32Match[1]) : "";
}

export interface OfflineLinkRecord {
  account: string;
  key: string;
  taskId: string;
  ok: boolean;
  error: string;
  at: number;
}

export interface LinkCloudStatus {
  state: "pending" | "running" | "done" | "failed";
  progress: number | null;
  taskId: string;
  fileId: string;
  account: string;
  error: string;
}

const OFFLINE_PENDING_GRACE_MS = 60_000;

function statusFromTask(account: string, task: TaskSummary): LinkCloudStatus {
  const normalized = transferState("cloud", task.phase);
  if (normalized === "done") {
    return { state: "done", progress: 100, taskId: task.id, fileId: task.fileId || "", account, error: "" };
  }
  if (normalized === "running") {
    const progress = Number.isFinite(task.progress) ? Math.max(0, Math.min(100, Math.round(task.progress))) : 0;
    return { state: "running", progress, taskId: task.id, fileId: "", account, error: "" };
  }
  if (normalized === "waiting" || normalized === "paused") {
    return { state: "pending", progress: null, taskId: task.id, fileId: "", account, error: "" };
  }
  return { state: "failed", progress: null, taskId: task.id, fileId: "", account, error: task.message || "" };
}

function taskRank(phase: string): number {
  const normalized = transferState("cloud", phase);
  if (normalized === "done") return 3;
  if (normalized === "running" || normalized === "waiting" || normalized === "paused") return 2;
  return 1;
}

function pickBestHashMatch(tasks: readonly TaskSummary[], hash: string): TaskSummary | undefined {
  let best: TaskSummary | undefined;
  let bestRank = 0;
  let bestStamp = "";
  for (const task of tasks) {
    if (!task.hash || task.hash.toUpperCase() !== hash) continue;
    const rank = taskRank(task.phase);
    const stamp = task.updatedTime || task.createdTime || "";
    if (!best || rank > bestRank || (rank === bestRank && stamp > bestStamp)) {
      best = task;
      bestRank = rank;
      bestStamp = stamp;
    }
  }
  return best;
}

export function resolveLinkCloudStatus(
  url: string,
  account: string,
  tasks: readonly TaskSummary[],
  record?: OfflineLinkRecord | null,
  now = Date.now(),
): LinkCloudStatus | null {
  if (!account) return null;
  const rec = record && record.account === account ? record : null;
  if (rec?.ok && rec.taskId) {
    const exact = tasks.find((t) => t.id === rec.taskId);
    if (exact) return statusFromTask(account, exact);
    if (now - rec.at < OFFLINE_PENDING_GRACE_MS) {
      return { state: "pending", progress: null, taskId: rec.taskId, fileId: "", account, error: "" };
    }
  }
  const hash = linkMagnetHash(url);
  const hashMatch = hash ? pickBestHashMatch(tasks, hash) : undefined;
  if (hashMatch) {
    const resolved = statusFromTask(account, hashMatch);
    if (resolved.state !== "failed") return resolved;
  }
  if (rec && !rec.ok) {
    return { state: "failed", progress: null, taskId: "", fileId: "", account, error: rec.error };
  }
  if (hashMatch) {
    return statusFromTask(account, hashMatch);
  }
  if (rec?.ok && !rec.taskId && now - rec.at < OFFLINE_PENDING_GRACE_MS) {
    return { state: "pending", progress: null, taskId: "", fileId: "", account, error: "" };
  }
  return null;
}

export function extractPreviewLinks(text: string, extraUrls: readonly string[] = [], max = 6): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  const push = (raw: string) => {
    if (out.length >= max) return;
    const cleaned = raw.trim().replace(/[.,;:!?`]+$/, "");
    if (!cleaned) return;
    const lower = cleaned.toLowerCase();
    if (!lower.startsWith("magnet:?") && !lower.startsWith("ed2k://")) return;
    const key = linkCanonicalKey(cleaned);
    if (seen.has(key)) return;
    seen.add(key);
    out.push(cleaned);
  };
  for (const extra of extraUrls) push(extra);
  for (const match of text.matchAll(PREVIEW_LINK_RE)) push(match[0]);
  return out;
}

export function shortLinkHash(url: string): string {
  const id = parseLinkIdentity(url);
  if (id) {
    const hash = id.hash.toUpperCase();
    return hash.length > 10 ? `${hash.slice(0, 6)}…${hash.slice(-4)}` : hash;
  }
  return url.slice(0, 16);
}

export function formatShotTime(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return "";
  const total = Math.floor(seconds);
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  const pad = (n: number) => String(n).padStart(2, "0");
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${m}:${pad(s)}`;
}

function createLimiter(concurrency: number) {
  let active = 0;
  const queue: (() => void)[] = [];
  return async <T>(fn: () => Promise<T>): Promise<T> => {
    while (active >= concurrency) {
      await new Promise<void>((resolve) => queue.push(resolve));
    }
    active++;
    try {
      return await fn();
    } finally {
      active--;
      queue.shift()?.();
    }
  };
}

const META_CACHE_MAX = 64;
const IMAGE_CACHE_MAX = 40;
const limitMeta = createLimiter(2);
const limitImage = createLimiter(3);
const metaCache = new Map<string, Promise<LinkPreview>>();
const imageCache = new Map<string, Promise<string>>();

function setBoundedCache<T>(cache: Map<string, T>, key: string, value: T, max: number) {
  if (cache.has(key)) cache.delete(key);
  cache.set(key, value);
  while (cache.size > max) {
    const oldest = cache.keys().next().value;
    if (oldest === undefined) break;
    cache.delete(oldest);
  }
}

export function fetchLinkPreview(url: string, force = false): Promise<LinkPreview> {
  const key = linkCanonicalKey(url);
  if (!force) {
    const existing = metaCache.get(key);
    if (existing) return existing;
  }
  const task = limitMeta(() => DriveService.PreviewLink(url)).catch((err) => {
    if (metaCache.get(key) === task) metaCache.delete(key);
    throw err;
  });
  setBoundedCache(metaCache, key, task, META_CACHE_MAX);
  return task;
}

export function fetchLinkImage(url: string): Promise<string> {
  const existing = imageCache.get(url);
  if (existing) return existing;
  const task = limitImage(() => DriveService.PreviewLinkImage(url)).catch((err) => {
    if (imageCache.get(url) === task) imageCache.delete(url);
    throw err;
  });
  setBoundedCache(imageCache, url, task, IMAGE_CACHE_MAX);
  return task;
}

export function clearLinkPreviewCache(): void {
  metaCache.clear();
  imageCache.clear();
}
