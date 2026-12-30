import { afterEach, describe, expect, it } from "vitest";
import type { IndexProgress, QuotaInfo } from "../bindings/github.com/tonyflux/pkp/internal/services";
import { clampEdgeDockYRatio, computeContextRing, computeQuotaRing, computeTransferRing, loadEdgeDockPref, normalizeEdgeDockSide, saveEdgeDockPref } from "./edgedock";

const quotaOf = (over: Partial<QuotaInfo>): QuotaInfo => ({
  limit: 1000,
  usage: 430,
  usageInTrash: 0,
  isUnlimited: false,
  breakdown: null,
  ...over,
});

describe("edgedock", () => {
  afterEach(() => {
    localStorage.clear();
  });

  it("uses capacity colors that match the displayed usage", () => {
    expect(computeQuotaRing(null)).toMatchObject({ percent: null, display: "—", action: "cleanup" });
    expect(computeQuotaRing(quotaOf({ isUnlimited: true }))).toMatchObject({ percent: null, display: "∞" });
    expect(computeQuotaRing(quotaOf({ limit: 0 }))).toMatchObject({ percent: null, display: "∞" });

    for (const [usage, display, tone, alert] of [
      [0, "0%", "blue", false],
      [440, "44%", "blue", false],
      [840, "84%", "blue", false],
      [844, "84%", "blue", false],
      [845, "85%", "amber", false],
      [850, "85%", "amber", false],
      [890, "89%", "amber", false],
      [894, "89%", "amber", false],
      [895, "90%", "danger", true],
      [900, "90%", "danger", true],
      [1000, "100%", "danger", true],
    ] as const) {
      expect(computeQuotaRing(quotaOf({ usage }))).toMatchObject({ display, tone, alert, action: "cleanup" });
    }
  });

  it("displays rounded transfer progress and independent attention counts", () => {
    expect(computeTransferRing()).toMatchObject({ percent: 0, display: "0%", active: false, alert: false });
    const mixed = computeTransferRing({ activeCount: 2, failedCount: 1, percent: 49.5 });
    expect(mixed).toMatchObject({ percent: 50, display: "50%", active: true, alert: true, tone: "emerald", detail: "2 项进行中 · 1 项待处理" });
    const failedOnly = computeTransferRing({ activeCount: 0, failedCount: 1, percent: 0 });
    expect(failedOnly).toMatchObject({ active: false, alert: true, display: "!", tone: "danger" });
  });

  it("prioritizes context ring strictly: playback > sync > index > ai", () => {
    const base = {
      playing: false,
      position: 0,
      duration: 0,
      playingName: "",
      syncPairs: [] as { state: string; progress?: { done: number; total: number; completed: number; files: number } }[],
      indexProgress: null as IndexProgress | null,
      aiUsed: 0,
      aiLimit: 50000,
      pendingArrivals: 0,
    };

    expect(computeContextRing({ ...base, playing: true, position: 52, duration: 100, playingName: "Demo.mp4", syncPairs: [{ state: "syncing" }] }))
      .toMatchObject({ percent: 52, display: "52%", icon: "play", action: "player", active: true });

    expect(computeContextRing({ ...base, syncPairs: [{ state: "syncing", progress: { done: 3, total: 10, completed: 3, files: 10 } }] }))
      .toMatchObject({ percent: 30, display: "30%", icon: "refresh", action: "sync", active: true });

    expect(computeContextRing({ ...base, indexProgress: { phase: "full", ready: false, percent: 64 } as IndexProgress }))
      .toMatchObject({ percent: 64, display: "64%", icon: "search", action: "files", active: true });

    expect(computeContextRing({ ...base, aiUsed: 12500, aiLimit: 50000 }))
      .toMatchObject({ percent: 25, display: "25%", icon: "spark", action: "assistant" });

    expect(computeContextRing({ ...base, pendingArrivals: 3 }))
      .toMatchObject({ percent: null, display: "3", icon: "spark", action: "assistant", active: true });
  });

  it("persists edge dock enabled, collapsed, side, yRatio and lockedPosition state", () => {
    expect(loadEdgeDockPref()).toEqual({
      enabled: true,
      collapsed: false,
      side: "right",
      yRatio: 0.5,
      lockedPosition: false,
    });
    saveEdgeDockPref({ enabled: true, collapsed: true, side: "left", yRatio: 0.2, lockedPosition: true });
    expect(loadEdgeDockPref()).toEqual({
      enabled: true,
      collapsed: true,
      side: "left",
      yRatio: 0.2,
      lockedPosition: true,
    });
    saveEdgeDockPref({ enabled: false, collapsed: false, yRatio: 2.5 });
    expect(loadEdgeDockPref()).toEqual({
      enabled: false,
      collapsed: false,
      side: "left",
      yRatio: 1,
      lockedPosition: true,
    });
    expect(normalizeEdgeDockSide("LEFT")).toBe("left");
    expect(normalizeEdgeDockSide("unknown")).toBe("right");
    expect(clampEdgeDockYRatio(Number.NaN)).toBe(0.5);
    expect(clampEdgeDockYRatio(-0.5)).toBe(0);
  });
});
