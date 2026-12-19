/*
 * AI Assistant UX primitives: autonomy tiers, risk tier classification,
 * non-media vs. media arrival heuristics, deterministic filename cleaning,
 * saved organization rules, slash commands, and timestamped chapter parsing.
 */
import type { Card, OperationAction } from "./agent";
import { N_, t } from "./i18n";

export type AutonomyMode = "local" | "careful" | "smooth" | "auto";
export type RiskTier = "low" | "medium" | "high";

const AUTONOMY_KEY = "pkp.ai.autonomy";
const RULES_KEY = "pkp.ai.rules";
const MAX_RULES = 20;

export function loadAutonomyMode(): AutonomyMode {
  try {
    const raw = localStorage.getItem(AUTONOMY_KEY);
    if (raw === "local" || raw === "careful" || raw === "smooth" || raw === "auto") return raw;
  } catch {
    // Ignore storage failures in restricted contexts.
  }
  return "careful";
}

export function saveAutonomyMode(mode: AutonomyMode): void {
  try {
    localStorage.setItem(AUTONOMY_KEY, mode);
  } catch {
    // Ignore storage failures in restricted contexts.
  }
}

const LOW_RISK_ACTIONS: ReadonlySet<OperationAction> = new Set([
  "star",
  "unstar",
  "create_folder",
  "pause_download",
  "resume_download",
  "open_file",
]);

const HIGH_RISK_ACTIONS: ReadonlySet<OperationAction> = new Set([
  "cancel_download",
  "restart_download",
  "cancel_upload",
  "remove_download",
  "remove_upload",
  "remove_cloud_task",
  "cancel_share",
]);

export function cardRiskTier(card: Card): RiskTier {
  if (card.kind === "plan") {
    return card.counts.trash > 0 ? "high" : "medium";
  }
  if (card.kind === "operation") {
    if (HIGH_RISK_ACTIONS.has(card.action)) return "high";
    if (LOW_RISK_ACTIONS.has(card.action)) return "low";
    return "medium";
  }
  if (card.kind === "offline" || card.kind === "download" || card.kind === "share") {
    return "medium";
  }
  return "low";
}

// i18n-ignore: filename heuristics for distinguishing social/general clips from TV/movies
const GENERAL_VIDEO_MARKERS = /(?:先码住|慢慢看|关注我|听证会|发布会|完整版|演讲|访谈|直播回放|公开课|vlog|twitter|youtube|bilibili|tiktok)/i;
// i18n-ignore: TV/movie episode & release markers
const EPISODE_MARKERS = /(?:(?<![A-Za-z0-9])(?:S\d{1,2}E\d{1,3}|EP?\s*\d{1,4})(?![A-Za-z0-9])|第\s*\d{1,4}\s*[集话回]|(?:1080|2160|720)p|BluRay|WEB-DL|REMUX)/i;
const EMOJI_RE = /[\u{1F000}-\u{1FAFF}\u{2190}-\u{2BFF}\uFE0F\u20E3]/gu;

/**
 * Classifies an arrival/file name into "media" (TV/movie candidate) vs "general"
 * (social/Twitter clips, talks, general videos) so non-TV files do not force
 * series/season templates.
 */
export function classifyArrivalKind(name: string, savedTo = ""): "media" | "general" {
  const combined = `${savedTo} ${name}`;
  if (EPISODE_MARKERS.test(name)) return "media";
  if (GENERAL_VIDEO_MARKERS.test(combined) || EMOJI_RE.test(name)) {
    EMOJI_RE.lastIndex = 0;
    return "general";
  }
  EMOJI_RE.lastIndex = 0;
  return "media";
}

// i18n-ignore: social/Twitter clutter phrases stripped deterministically during title cleaning
const BOILERPLATE_PHRASES = [
  /先码住[，,、\s]*(?:慢慢看)?[。！!]*/g,
  /我们一起看看[^\s.。！!]+[。！!]*/g,
  /(?:关注我|点赞收藏|转发收藏|一键三连)[！!。]*/g,
];

/**
 * Deterministically strips common social/download clutter (HD prefix, emojis,
 * hashtags, trailing social commentary) while keeping the file extension intact.
 */
export function cleanFileName(name: string): string {
  const trimmed = name.trim();
  if (!trimmed) return name;
  const dot = trimmed.lastIndexOf(".");
  const hasExt = dot > 0 && /^\.[A-Za-z0-9]{1,10}$/.test(trimmed.slice(dot));
  const ext = hasExt ? trimmed.slice(dot) : "";
  let stem = hasExt ? trimmed.slice(0, dot) : trimmed;

  stem = stem
    .replace(EMOJI_RE, " ")
    .replace(/^(?:(?:HD|4K|1080P|720P)\s*[-–—_|:]+\s*)+/i, "")
    .replace(/(?:^|\s)#[\p{L}\p{N}_-]+/gu, " ")
    .replace(/[\u200B-\u200D\uFEFF]/g, "");

  for (const re of BOILERPLATE_PHRASES) stem = stem.replace(re, " ");

  stem = stem
    .replace(/\s{2,}/g, " ")
    .replace(/[\s。！!？?，,._-]+$/g, "")
    .replace(/^[\s._-]+/g, "")
    .trim();

  if (!stem) return name;
  const cleaned = `${stem}${ext}`;
  return cleaned || name;
}

export interface SavedOrgRule {
  id: string;
  name: string;
  sourcePath: string;
  targetPath: string;
  stripBoilerplate: boolean;
  createdAt: string;
}

export function loadOrgRules(): SavedOrgRule[] {
  try {
    return readOrgRules();
  } catch {
    return [];
  }
}

// Never drop damaged entries or treat a damaged document as a new rule list.
function validateOrgRules(rules: unknown): asserts rules is SavedOrgRule[] {
  if (!Array.isArray(rules) || rules.length > MAX_RULES) throw new TypeError("Invalid rule list");
  const ids = new Set<string>();
  for (const rule of rules) {
    if (!rule || typeof rule !== "object" || Array.isArray(rule) || Object.keys(rule).length !== 6 ||
        typeof rule.id !== "string" || !rule.id.trim() || ids.has(rule.id) ||
        typeof rule.name !== "string" || !rule.name.trim() ||
        typeof rule.sourcePath !== "string" || typeof rule.targetPath !== "string" ||
        typeof rule.stripBoilerplate !== "boolean" || typeof rule.createdAt !== "string" ||
        !Number.isFinite(Date.parse(rule.createdAt))) throw new TypeError("Invalid organization rule");
    ids.add(rule.id);
  }
}

function readOrgRules(): SavedOrgRule[] {
  const raw = localStorage.getItem(RULES_KEY);
  if (raw === null) return [];
  const rules: unknown = JSON.parse(raw);
  validateOrgRules(rules);
  return rules;
}

export function saveOrgRule(rule: Omit<SavedOrgRule, "id" | "createdAt">): SavedOrgRule {
  const existing = readOrgRules();
  const next: SavedOrgRule = {
    ...rule,
    id: `rule-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`,
    createdAt: new Date().toISOString(),
  };
  const deduped = existing.filter(
    (r) => !(r.sourcePath === next.sourcePath && r.targetPath === next.targetPath && r.stripBoilerplate === next.stripBoilerplate),
  );
  const rules = [next, ...deduped].slice(0, MAX_RULES);
  validateOrgRules(rules);
  localStorage.setItem(RULES_KEY, JSON.stringify(rules));
  return next;
}

export function deleteOrgRule(id: string): SavedOrgRule[] {
  const remaining = readOrgRules().filter((r) => r.id !== id);
  localStorage.setItem(RULES_KEY, JSON.stringify(remaining));
  return remaining;
}

export function matchOrgRule(folderPath: string): SavedOrgRule | null {
  const norm = folderPath.trim().replace(/^\/+|\/+$/g, "");
  return loadOrgRules().find((r) => {
    const source = r.sourcePath.trim().replace(/^\/+|\/+$/g, "");
    return !source || norm === source || norm.endsWith(`/${source}`);
  }) ?? null;
}

export interface SlashCommandDef {
  command: string;
  aliases?: readonly string[];
  label: string;
  description: string;
  prompt: string;
}

export const SLASH_COMMANDS: readonly SlashCommandDef[] = [
  {
    command: "/organize",
    // i18n-ignore: localized search alias for unified English slash command
    aliases: ["整理"],
    label: N_("整理影视与目录"),
    description: N_("识别剧集电影并按命名模板生成移动方案"),
    prompt: N_("整理当前范围内的影视文件并生成预览方案"),
  },
  {
    command: "/clean",
    // i18n-ignore: localized search alias for unified English slash command
    aliases: ["清洗"],
    label: N_("清洗冗余文件名"),
    description: N_("去掉社交前缀、emoji 与推广后缀后生成改名预览"),
    prompt: N_("清洗当前目录下带有推广后缀或表情符号的视频文件名，按主题归类"),
  },
  {
    command: "/dupes",
    // i18n-ignore: localized search alias for unified English slash command
    aliases: ["查重"],
    label: N_("排查重复与大文件"),
    description: N_("读取重复扫描结果并找出占空间最多的项目"),
    prompt: N_("汇总可回收的重复文件和大体积未看视频"),
  },
  {
    command: "/storage",
    // i18n-ignore: localized search alias for unified English slash command
    aliases: ["空间"],
    label: N_("跨账号空间概览"),
    description: N_("查看各账号配额与主要文件夹占比"),
    prompt: N_("统计当前账号与已登录账号的存储占用和目录分布"),
  },
  {
    command: "/offline",
    // i18n-ignore: localized search alias for unified English slash command
    aliases: ["云添加", "离线"],
    label: N_("云添加与重试"),
    description: N_("检查失败的云添加任务或准备新链接"),
    prompt: N_("查看最近的云添加任务，列出失败任务的重试建议"),
  },
  {
    command: "/rules",
    // i18n-ignore: localized search alias for unified English slash command
    aliases: ["规则"],
    label: N_("按条件批量处理"),
    description: N_("按筛选条件批量生成整理方案（不限 40 条）"),
    prompt: N_("用筛选规则批量整理当前目录下大于 1GB 且已看完的视频"),
  },
];

export interface TimestampChapter {
  seconds: number;
  stamp: string;
  title: string;
}

/**
 * Extracts timestamped chapters from AI-generated markdown/summaries such as
 * `[00:42:18] Blackwell 架构` or `- 42:18 — 关键问答`.
 */
export function parseTimestampChapters(markdown: string): TimestampChapter[] {
  const chapters: TimestampChapter[] = [];
  const seen = new Set<number>();
  const lineRe = /^[ \t]*(?:[-*•]\s+|\d+\.\s+)?[[\(【]?((?:\d{1,2}:)?\d{1,2}:\d{2})[\]\)】]?\s*[-–—:：]?\s*([^\n]{2,120})/gm;
  let m: RegExpExecArray | null;
  while ((m = lineRe.exec(markdown)) !== null) {
    const raw = m[1];
    const parts = raw.split(":").map((n) => Number(n));
    if (parts.some((n) => !Number.isFinite(n) || n < 0) || parts[parts.length - 1] >= 60) continue;
    let seconds = 0;
    if (parts.length === 3) {
      if (parts[1] >= 60) continue;
      seconds = parts[0] * 3600 + parts[1] * 60 + parts[2];
    } else if (parts.length === 2) {
      seconds = parts[0] * 60 + parts[1];
    } else {
      continue;
    }
    if (seen.has(seconds)) continue;
    const title = m[2].replace(/^[*#\s]+/, "").trim();
    if (!title) continue;
    seen.add(seconds);
    chapters.push({ seconds, stamp: raw, title });
  }
  return chapters.sort((a, b) => a.seconds - b.seconds);
}

export function formatStamp(totalSeconds: number): string {
  const s = Number.isFinite(totalSeconds) ? Math.max(0, Math.floor(totalSeconds)) : 0;
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const sec = s % 60;
  const pad = (n: number) => String(n).padStart(2, "0");
  return h > 0 ? `${pad(h)}:${pad(m)}:${pad(sec)}` : `${pad(m)}:${pad(sec)}`;
}

export function describeActionRisk(tier: RiskTier): string {
  if (tier === "low") return t("低风险 · 可逆");
  if (tier === "high") return t("高风险 · 需手动确认");
  return t("目录与命名变更");
}

export function formatExternalApprovalArgs(
  approval: { kind?: "mcp" | "skill"; arguments: string; args?: string[] } | null | undefined,
  emptyLabel: string,
): string {
  if (!approval) return "";
  if (approval.kind === "skill") {
    let argv = approval.args;
    if (!argv) {
      try {
        const parsed = JSON.parse(approval.arguments);
        if (Array.isArray(parsed)) argv = parsed.map((v) => String(v));
      } catch { /* fallback below */ }
    }
    if (argv) {
      return argv.length ? argv.map((a) => (/[\s"'\\]/.test(a) ? JSON.stringify(a) : a)).join(" ") : emptyLabel;
    }
  }
  const raw = approval.arguments ?? "";
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw;
  }
}
