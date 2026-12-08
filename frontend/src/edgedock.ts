/*
 * Right-edge Obsidian Liquid Status Notch: pure metric builders and preference
 * persistence for the 3-ring telemetry capsule + morphing liquid gear trigger.
 */
import type { DownloadTask, IndexProgress, QuotaInfo, TaskSummary, UploadTask } from "../bindings/github.com/tonyflux/pkp/internal/services";
import { bytes } from "./format";
import { t } from "./i18n";

export type EdgeRingTone = "blue" | "amber" | "emerald" | "lime" | "violet" | "danger";
export type EdgeRingAction = "cleanup" | "transfers" | "player" | "sync" | "files" | "assistant" | "copilot";
export type EdgeDockSide = "left" | "right";

export interface EdgeRingMetric {
  id: "quota" | "transfers" | "context";
  label: string;
  detail: string;
  percent: number | null;
  display: string;
  icon: string;
  tone: EdgeRingTone;
  active: boolean;
  alert: boolean;
  action: EdgeRingAction;
}

export interface EdgeDockPref {
  enabled: boolean;
  collapsed: boolean;
  side: EdgeDockSide;
  yRatio: number;
  lockedPosition: boolean;
}

const EDGE_DOCK_KEY = "pkp.ui.edgeDock";
const DEFAULT_EDGE_DOCK_PREF: EdgeDockPref = {
  enabled: true,
  collapsed: false,
  side: "right",
  yRatio: 0.5,
  lockedPosition: false,
};

export function normalizeEdgeDockSide(side: unknown): EdgeDockSide {
  return typeof side === "string" && side.trim().toLowerCase() === "left" ? "left" : "right";
}

export function clampEdgeDockYRatio(value: unknown): number {
  if (typeof value !== "number" || !Number.isFinite(value)) return 0.5;
  return Math.min(1, Math.max(0, value));
}

export function loadEdgeDockPref(): EdgeDockPref {
  try {
    const raw = localStorage.getItem(EDGE_DOCK_KEY);
    if (!raw) return { ...DEFAULT_EDGE_DOCK_PREF };
    const parsed: unknown = JSON.parse(raw);
    if (typeof parsed === "object" && parsed !== null) {
      const obj = parsed as Partial<EdgeDockPref>;
      return {
        enabled: obj.enabled !== false,
        collapsed: obj.collapsed === true,
        side: normalizeEdgeDockSide(obj.side),
        yRatio: clampEdgeDockYRatio(obj.yRatio),
        lockedPosition: obj.lockedPosition === true,
      };
    }
  } catch {
    // Ignore storage errors in restricted contexts.
  }
  return { ...DEFAULT_EDGE_DOCK_PREF };
}

export function saveEdgeDockPref(pref: Partial<EdgeDockPref>): void {
  try {
    const base = loadEdgeDockPref();
    const next: EdgeDockPref = {
      enabled: pref.enabled !== undefined ? !!pref.enabled : base.enabled,
      collapsed: pref.collapsed !== undefined ? !!pref.collapsed : base.collapsed,
      side: pref.side !== undefined ? normalizeEdgeDockSide(pref.side) : base.side,
      yRatio: pref.yRatio !== undefined ? clampEdgeDockYRatio(pref.yRatio) : base.yRatio,
      lockedPosition: pref.lockedPosition !== undefined ? !!pref.lockedPosition : base.lockedPosition,
    };
    localStorage.setItem(EDGE_DOCK_KEY, JSON.stringify(next));
  } catch {
    // Ignore storage errors in restricted contexts.
  }
}

export function computeQuotaRing(quota: QuotaInfo | null): EdgeRingMetric {
  if (!quota) {
    return {
      id: "quota",
      label: t("云盘容量"),
      detail: t("等待读取容量"),
      percent: null,
      display: "—",
      icon: "layers",
      tone: "blue",
      active: false,
      alert: false,
      action: "cleanup",
    };
  }
  if (quota.isUnlimited || quota.limit <= 0) {
    return {
      id: "quota",
      label: t("云盘容量"),
      detail: quota.usage > 0 ? `${bytes(quota.usage, "0 B", 1)} · ${t("不限容量")}` : t("不限容量"),
      percent: null,
      display: "∞",
      icon: "layers",
      tone: "blue",
      active: false,
      alert: false,
      action: "cleanup",
    };
  }
  const percent = Math.min(100, Math.max(0, Math.round((quota.usage / quota.limit) * 100)));
  return {
    id: "quota",
    label: t("云盘容量"),
    detail: `${bytes(quota.usage, "0 B", 1)} / ${bytes(quota.limit, "0 B", 1)}`,
    percent,
    display: `${percent}%`,
    icon: "layers",
    tone: percent >= 90 ? "danger" : percent >= 85 ? "amber" : "blue",
    active: false,
    alert: percent >= 90,
    action: "cleanup",
  };
}

const ACTIVE_UPLOAD_STATES = new Set(["uploading", "queued", "hashing", "preparing"]);
const ACTIVE_DOWNLOAD_STATES = new Set(["downloading", "queued", "preparing"]);
const FAILED_LOCAL_STATES = new Set(["failed", "error", "interrupted"]);

export type EdgeDockYPreset = "top" | "middle" | "bottom" | "";

export function edgeDockYPreset(yRatio: number): EdgeDockYPreset {
  if (yRatio <= 0.15) return "top";
  if (yRatio >= 0.4 && yRatio <= 0.6) return "middle";
  if (yRatio >= 0.85) return "bottom";
  return "";
}

interface LocalTransferTotals {
  activeCount: number;
  failedCount: number;
  progressSum: number;
  allLocal: boolean;
  byteTotal: number;
  byteDone: number;
}

function collectLocalTransfers(
  items: readonly { state: string; error?: string; size: number; done: number }[],
  activeStates: ReadonlySet<string>,
  acc: LocalTransferTotals,
) {
  for (const item of items) {
    if (FAILED_LOCAL_STATES.has(item.state) || (!!item.error && item.state !== "done" && item.state !== "cancelled")) {
      acc.failedCount += 1;
      continue;
    }
    if (!activeStates.has(item.state)) continue;
    acc.activeCount += 1;
    const pct = item.size > 0 ? Math.min(100, Math.max(0, (item.done / item.size) * 100)) : 0;
    acc.progressSum += pct;
    if (item.size > 0) {
      acc.byteTotal += item.size;
      acc.byteDone += Math.min(item.size, Math.max(0, item.done));
    } else {
      acc.allLocal = false;
    }
  }
}

export function computeTransferRing(
  uploads: readonly UploadTask[],
  downloads: readonly DownloadTask[],
  cloudTasks: readonly TaskSummary[],
): EdgeRingMetric {
  const acc: LocalTransferTotals = {
    activeCount: 0,
    failedCount: 0,
    progressSum: 0,
    allLocal: true,
    byteTotal: 0,
    byteDone: 0,
  };
  collectLocalTransfers(uploads, ACTIVE_UPLOAD_STATES, acc);
  collectLocalTransfers(downloads, ACTIVE_DOWNLOAD_STATES, acc);

  for (const tk of cloudTasks) {
    if (tk.phase === "PHASE_TYPE_ERROR") {
      acc.failedCount += 1;
      continue;
    }
    if (tk.phase === "PHASE_TYPE_RUNNING" || tk.phase === "PHASE_TYPE_PENDING") {
      acc.activeCount += 1;
      acc.allLocal = false;
      acc.progressSum += Math.min(100, Math.max(0, tk.progress));
    }
  }

  if (acc.activeCount > 0) {
    const percent = Math.round(
      acc.allLocal && acc.byteTotal > 0 ? Math.min(100, Math.max(0, (acc.byteDone / acc.byteTotal) * 100)) : acc.progressSum / acc.activeCount,
    );
    return {
      id: "transfers",
      label: t("实时传输"),
      detail: acc.failedCount > 0
        ? t("{n} 项进行中 · {failed} 项待处理", { n: acc.activeCount, failed: acc.failedCount })
        : t("{n} 项传输进行中", { n: acc.activeCount }),
      percent,
      display: `${percent}%`,
      icon: "transfer",
      tone: "emerald",
      active: true,
      alert: acc.failedCount > 0,
      action: "transfers",
    };
  }

  return {
    id: "transfers",
    label: t("实时传输"),
    detail: acc.failedCount > 0 ? t("{n} 项传输需处理", { n: acc.failedCount }) : t("当前无进行中的传输"),
    percent: 0,
    display: acc.failedCount > 0 ? "!" : "0%",
    icon: "transfer",
    tone: acc.failedCount > 0 ? "danger" : "emerald",
    active: false,
    alert: acc.failedCount > 0,
    action: "transfers",
  };
}

export interface ContextRingInput {
  playing: boolean;
  position: number;
  duration: number;
  playingName: string;
  syncPairs: readonly {
    state: string;
    progress?: { done: number; total: number; completed: number; files: number };
  }[];
  indexProgress: Pick<IndexProgress, "phase" | "ready" | "percent"> | null;
  aiUsed: number;
  aiLimit: number;
  pendingArrivals: number;
}

export function computeContextRing(input: ContextRingInput): EdgeRingMetric {
  if (input.playing && input.duration > 0) {
    const percent = Math.min(100, Math.max(0, Math.round((input.position / input.duration) * 100)));
    return {
      id: "context",
      label: t("正在播放"),
      detail: input.playingName || t("点击回到播放器"),
      percent,
      display: `${percent}%`,
      icon: "play",
      tone: "lime",
      active: true,
      alert: false,
      action: "player",
    };
  }

  const activeSync = input.syncPairs.filter((p) => p.state === "syncing" || p.state === "scanning");
  if (activeSync.length > 0) {
    let ratioSum = 0;
    for (const pair of activeSync) {
      const pr = pair.progress;
      if (pr && pr.total > 0) ratioSum += Math.min(1, Math.max(0, pr.done / pr.total));
      else if (pr && pr.files > 0) ratioSum += Math.min(1, Math.max(0, pr.completed / pr.files));
    }
    const percent = Math.min(100, Math.max(0, Math.round((ratioSum / activeSync.length) * 100)));
    return {
      id: "context",
      label: t("文件夹同步"),
      detail: t("正在同步 {n} 组目录", { n: activeSync.length }),
      percent,
      display: `${percent}%`,
      icon: "refresh",
      tone: "lime",
      active: true,
      alert: false,
      action: "sync",
    };
  }

  if (input.indexProgress && !input.indexProgress.ready && input.indexProgress.phase !== "idle") {
    const percent = Math.min(99, Math.max(0, Math.round(input.indexProgress.percent ?? 0)));
    return {
      id: "context",
      label: t("本地索引"),
      detail: t("正在更新本地索引"),
      percent,
      display: `${percent}%`,
      icon: "search",
      tone: "lime",
      active: true,
      alert: false,
      action: "files",
    };
  }

  if (input.aiLimit > 0 && input.aiUsed > 0) {
    const percent = Math.min(100, Math.max(0, Math.round((input.aiUsed / input.aiLimit) * 100)));
    return {
      id: "context",
      label: t("AI 对话额度"),
      detail: input.pendingArrivals > 0
        ? t("{n} 项新文件待整理 · 点击打开助手", { n: input.pendingArrivals })
        : t("当前对话已用 {n}% 额度", { n: percent }),
      percent,
      display: `${percent}%`,
      icon: "spark",
      tone: "lime",
      active: input.pendingArrivals > 0,
      alert: false,
      action: "assistant",
    };
  }

  if (input.pendingArrivals > 0) {
    return {
      id: "context",
      label: t("AI 助手"),
      detail: t("{n} 项新文件待整理", { n: input.pendingArrivals }),
      percent: null,
      display: String(input.pendingArrivals),
      icon: "spark",
      tone: "lime",
      active: true,
      alert: false,
      action: "assistant",
    };
  }

  return {
    id: "context",
    label: t("AI 助手"),
    detail: t("打开 AI 助手"),
    percent: 0,
    display: "AI",
    icon: "spark",
    tone: "lime",
    active: false,
    alert: false,
    action: "assistant",
  };
}
