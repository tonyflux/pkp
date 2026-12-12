import { afterEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";
import AgentPixelMark from "./components/AgentPixelMark.vue";
import AssistantCard from "./components/AssistantCard.vue";
import AssistantToolTrace from "./components/AssistantToolTrace.vue";
import AssistantTurn from "./components/AssistantTurn.vue";
import type { StatsCard, Trace, Turn } from "./agent";
import { t } from "./i18n";
import { clearExtensionConsent, drive, hasRememberedExtensionConsent, rememberExtensionConsent } from "./store";

let app: App | undefined;
let host: HTMLElement | undefined;

function mount(component: object, props: Record<string, unknown>) {
  host = document.createElement("div");
  document.body.append(host);
  app = createApp(component, props);
  app.mount(host);
  return host;
}

afterEach(() => {
  app?.unmount();
  app = undefined;
  host?.remove();
  host = undefined;
  drive.indexProgress = null;
  clearExtensionConsent();
  vi.restoreAllMocks();
});

describe("AffectUI AI Assistant components", () => {
  it("renders AgentPixelMark 3x3 grid and toggles twinkle state", () => {
    const el = mount(AgentPixelMark, { active: true, tone: "warn" });
    expect(el.querySelectorAll("i")).toHaveLength(9);
    expect(el.querySelectorAll("i.on")).toHaveLength(7);
    expect(el.querySelector(".agent-pixel-mark")?.classList.contains("twinkle")).toBe(true);
    expect(el.querySelector(".agent-pixel-mark")?.classList.contains("tone-warn")).toBe(true);
  });

  it("renders dual-phase wait when local traces finished and live wait continues", () => {
    const traces: Trace[] = [
      { tool: "search_index", label: "查询本地索引", detail: "24 项", state: "done", durationMs: 180 },
    ];
    const el = mount(AssistantToolTrace, {
      traces,
      live: true,
      hasStreamingText: false,
      modelLabel: "MiniMax-M4",
    });
    expect(el.textContent).toContain("本机查询已完成");
    expect(el.textContent).toContain("等待模型响应");
    expect(el.textContent).toContain("MiniMax-M4");
  });

  it("expands failed step with embedded index progress and emits retry", async () => {
    drive.indexProgress = {
      phase: "full",
      done: 100,
      percent: 68,
      reached: "",
      ready: true,
      count: 100,
      error: "",
      syncedAt: "",
      account: "a",
      hash: "",
    };
    const onRetry = vi.fn();
    const traces: Trace[] = [
      { tool: "search_index", label: "查询本地索引", detail: "索引未完成", state: "failed", durationMs: 120 },
    ];
    const el = mount(AssistantToolTrace, {
      traces,
      live: false,
      canRetry: true,
      indexBlocked: true,
      onRetry,
    });
    expect(el.querySelector(".step-recovery")).not.toBeNull();
    const retryBtn = el.querySelector<HTMLButtonElement>(".step-retry")!;
    retryBtn.click();
    await nextTick();
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it("renders interactive stacked breakdown segments on AssistantCard stats", async () => {
    const statsCard: StatsCard = {
      kind: "stats",
      id: "s1",
      title: "统计",
      state: "done",
      note: "",
      folderId: "f1",
      path: "My Twitter",
      stats: {
        files: 12,
        folders: 2,
        size: 1024 * 1024 * 100,
        categories: [
          { category: "video", count: 8, size: 80_000_000 },
          { category: "document", count: 4, size: 20_000_000 },
        ],
        dupGroups: 1,
        dupCopies: 2,
        dupWaste: 10_000_000,
        unfinished: 2,
        largest: [],
      },
    };
    const el = mount(AssistantCard, {
      card: statsCard,
      turnId: "t1",
      number: 1,
    });
    const segs = el.querySelectorAll(".stack-seg");
    expect(segs).toHaveLength(2);
    segs[0].dispatchEvent(new Event("mouseenter"));
    await nextTick();
    expect(el.querySelectorAll(".bars li")[0].classList.contains("hl")).toBe(true);
    expect(segs[1].classList.contains("dim")).toBe(true);
  });

  it("collapses largest files and inspected subfolders by default and expands on toggle", async () => {
    const primary: StatsCard = {
      kind: "stats",
      id: "s-main",
      title: "Root",
      state: "done",
      note: "",
      folderId: "f-main",
      path: "Root",
      stats: {
        files: 29,
        folders: 3,
        size: 5_300_000_000,
        categories: [{ category: "video", count: 5, size: 5_300_000_000 }],
        dupGroups: 5,
        dupCopies: 6,
        dupWaste: 700_000,
        unfinished: 0,
        largest: [{ id: "file-1", name: "movie.mp4", folder: false, path: "Root", size: 5_300_000_000, modifiedTime: "" }],
      },
    };
    const sub: StatsCard = {
      ...primary,
      id: "s-sub",
      folderId: "f-sub",
      path: "Root/Sub",
      stats: { files: 4, folders: 1, size: 2_600_000, categories: [], dupGroups: 0, dupCopies: 0, dupWaste: 0, unfinished: 0, largest: [] },
    };
    const el = mount(AssistantCard, { card: primary, turnId: "t1", number: 1, extraStats: [sub] });
    expect(el.querySelectorAll(".stats-sublist")).toHaveLength(0);
    const toggles = el.querySelectorAll<HTMLButtonElement>(".stats-toggle");
    expect(toggles).toHaveLength(2);
    toggles[0].click();
    await nextTick();
    expect(el.textContent).toContain("movie.mp4");
    expect(el.querySelector(".sublist-act")?.textContent).toBe(t("定位"));
    toggles[1].click();
    await nextTick();
    expect(el.textContent).toContain("Root / Sub");
  });

  it("collapses multiple subfolder stats into one shallowest card in AssistantTurn and hides stats when a plan exists", async () => {
    const baseStats = { files: 4, folders: 1, size: 1000, categories: [], dupGroups: 0, dupCopies: 0, dupWaste: 0, unfinished: 0, largest: [] };
    const subCard: StatsCard = { kind: "stats", id: "s2", title: "Sub", state: "done", note: "", folderId: "f2", path: "Root/Sub", stats: baseStats };
    const rootCard: StatsCard = { kind: "stats", id: "s1", title: "Root", state: "done", note: "", folderId: "f1", path: "Root", stats: { ...baseStats, files: 20 } };
    const turn: Turn = {
      id: "t1",
      at: "2026-12-11T00:00:00Z",
      user: "Analyze",
      text: "Summary done.",
      traces: [],
      cards: [subCard, rootCard],
      usage: { input: 1, output: 1, calls: 1 },
      stop: "end",
      error: "",
      denied: false,
      notice: "",
      mode: "tools",
      modeNote: "",
    };
    const el = mount(AssistantTurn, {
      turnId: "t1",
      user: turn.user,
      text: turn.text,
      traces: [],
      cards: turn.cards,
      turn,
      initial: "T",
      numbers: {},
    });
    expect(el.querySelectorAll(".stats-card")).toHaveLength(1);
    expect(el.querySelector(".stats-title h3")?.textContent).toBe("Root");
    expect(el.textContent).toContain(t("已查子目录（{n}）", { n: 1 }));

    app?.unmount();
    const withPlan = mount(AssistantTurn, {
      turnId: "t2",
      user: turn.user,
      text: turn.text,
      traces: [],
      cards: [
        rootCard,
        { kind: "plan", id: "p1", title: "Clean", state: "draft", note: "", tool: "propose_changes", planId: "plan-1", scopeId: "f1", source: "model", counts: { changes: 1, kept: 0, trash: 0, conflicts: 0 }, sample: null },
      ],
      turn,
      initial: "T",
      numbers: { p1: 1 },
    });
    expect(withPlan.querySelectorAll(".stats-card")).toHaveLength(0);
  });

  it("persists extension consent per account and invalidates on fingerprint or explicit revoke", () => {
    rememberExtensionConsent("acc-1", "fp-v1");
    rememberExtensionConsent("acc-2", "fp-other");
    expect(hasRememberedExtensionConsent("acc-1", "fp-v1")).toBe(true);
    expect(hasRememberedExtensionConsent("acc-1", "fp-v2")).toBe(false);
    expect(JSON.parse(localStorage.getItem("pkp.ai.extensionConsent") || "{}")).toEqual({
      "acc-1": "fp-v1",
      "acc-2": "fp-other",
    });

    clearExtensionConsent("acc-1");
    expect(hasRememberedExtensionConsent("acc-1", "fp-v1")).toBe(false);
    expect(hasRememberedExtensionConsent("acc-2", "fp-other")).toBe(true);
  });

  it("renders fallback notice and retry button on a legacy empty AssistantTurn", () => {
    const turn: Turn = {
      id: "empty-1",
      at: "2026-12-13T00:00:00Z",
      user: "Find something",
      text: "",
      traces: [],
      cards: [],
      usage: { input: 10, output: 0, calls: 1 },
      stop: "end",
      error: "",
      denied: false,
      notice: "",
      mode: "tools",
      modeNote: "",
    };
    const el = mount(AssistantTurn, {
      turnId: turn.id,
      user: turn.user,
      text: turn.text,
      traces: turn.traces,
      cards: turn.cards,
      turn,
      initial: "T",
      numbers: {},
      retry: true,
    });
    expect(el.textContent).toContain(t("模型未返回任何内容，请点击重试或换个问法。"));
    expect(el.querySelector("button.retry")).not.toBeNull();
  });
});
