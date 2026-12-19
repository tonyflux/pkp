import { afterEach, describe, expect, it } from "vitest";
import type { DownloadCard, FilesCard, OfflineCard, OperationCard, PlanCard, ShareCard } from "./agent";
import { emptyQuery } from "./searchquery";
import {
  cardRiskTier,
  classifyArrivalKind,
  cleanFileName,
  deleteOrgRule,
  formatStamp,
  loadAutonomyMode,
  loadOrgRules,
  matchOrgRule,
  parseTimestampChapters,
  saveAutonomyMode,
  saveOrgRule,
} from "./assistantux";

describe("assistantux", () => {
  afterEach(() => {
    localStorage.clear();
  });

  it("cleans noisy social/download filenames while preserving extensions", () => {
    expect(
      cleanFileName("HD - 黄仁勋听证会3小时完整版（中文字幕） ⬇️ 先码住，慢慢看。我们一起看看老黄的智慧。 #NVIDIA #AI.mp4"),
    ).toBe("黄仁勋听证会3小时完整版（中文字幕）.mp4");
    expect(
      cleanFileName("励志成为第一卷王 - 黄仁勋听证会3小时完整版（中文字幕） ⬇️ 先码住，慢慢看。我们一起看看老黄的智慧。.mp4"),
    ).toBe("励志成为第一卷王 - 黄仁勋听证会3小时完整版（中文字幕）.mp4");
    expect(cleanFileName("4K - 爸爸关注我！.mp4")).toBe("爸爸.mp4");
    expect(cleanFileName("Inception (2010) 2160p BluRay.mkv")).toBe("Inception (2010) 2160p BluRay.mkv");
    expect(cleanFileName("   ")).toBe("   ");
  });

  it("distinguishes media episodes/movies from general/social arrivals", () => {
    expect(classifyArrivalKind("Silo.S02E05.1080p.WEB-DL.mkv", "全部文件 / Downloads")).toBe("media");
    expect(classifyArrivalKind("第03集 4K.mp4", "全部文件 / My Twitter")).toBe("media");
    expect(classifyArrivalKind("HD - 黄仁勋听证会完整版 ⬇️ 先码住，慢慢看.mp4", "全部文件 / My Twitter")).toBe("general");
    expect(classifyArrivalKind("AI Agent 公开课直播回放.mp4", "全部文件")).toBe("general");
    expect(classifyArrivalKind("YouTube 2024.mp4", "全部文件")).toBe("general");
    expect(classifyArrivalKind("iPhone16 发布会.mp4", "全部文件")).toBe("general");
  });

  it("assigns accurate risk tiers across all card kinds", () => {
    const baseOp: Omit<OperationCard, "action"> = {
      kind: "operation",
      id: "op1",
      title: "",
      state: "draft",
      note: "",
      folderId: "",
      path: "",
      name: "",
      scope: {},
      targetIds: ["f1"],
      rows: [],
      progress: { done: 0, total: 1 },
      stopped: false,
      results: [],
    };
    expect(cardRiskTier({ ...baseOp, action: "star" })).toBe("low");
    expect(cardRiskTier({ ...baseOp, action: "create_folder" })).toBe("low");
    expect(cardRiskTier({ ...baseOp, action: "restore" })).toBe("medium");
    expect(cardRiskTier({ ...baseOp, action: "cancel_share" })).toBe("high");
    expect(cardRiskTier({ ...baseOp, action: "cancel_download" })).toBe("high");

    const planBase: PlanCard = {
      kind: "plan",
      id: "p1",
      title: "",
      state: "draft",
      note: "",
      tool: "propose_changes",
      planId: "plan-1",
      scopeId: "",
      scopePath: "",
      counts: { changes: 2, kept: 0, trash: 0, conflicts: 0 },
      sample: null,
      source: "",
      recordId: "",
    };
    expect(cardRiskTier(planBase)).toBe("medium");
    expect(cardRiskTier({ ...planBase, counts: { ...planBase.counts, trash: 1 } })).toBe("high");

    const dl: DownloadCard = { kind: "download", id: "d1", title: "", state: "draft", note: "", rows: [] };
    const off: OfflineCard = { kind: "offline", id: "o1", title: "", state: "draft", note: "", urls: [], taskIds: [], folderId: "", path: "" };
    const share: ShareCard = { kind: "share", id: "s1", title: "", state: "draft", note: "", rows: [] };
    const files: FilesCard = { kind: "files", id: "f1", title: "", state: "done", note: "", total: 0, rows: [], aggregate: [], query: emptyQuery() };
    expect(cardRiskTier(dl)).toBe("medium");
    expect(cardRiskTier(off)).toBe("medium");
    expect(cardRiskTier(share)).toBe("medium");
    expect(cardRiskTier(files)).toBe("low");
  });

  it("parses and formats timestamped subtitle chapters cleanly", () => {
    const md = [
      "- [01:02:05] - 最终总结与问答",
      "- [00:15] 开场介绍",
      "- [00:15] 重复时间戳应去重",
      "正文里提到 12:34 这个时间点不应当成章节",
      "- [12:65] 无效秒数",
      "- [01:62:00] 无效分钟",
      "- (12:30) Blackwell 架构拆解",
    ].join("\n");
    const parsed = parseTimestampChapters(md);
    expect(parsed).toEqual([
      { seconds: 15, stamp: "00:15", title: "开场介绍" },
      { seconds: 750, stamp: "12:30", title: "Blackwell 架构拆解" },
      { seconds: 3725, stamp: "01:02:05", title: "最终总结与问答" },
    ]);
    expect(formatStamp(15)).toBe("00:15");
    expect(formatStamp(3725)).toBe("01:02:05");
    expect(formatStamp(Number.NaN)).toBe("00:00");
    expect(formatStamp(-5)).toBe("00:00");
  });

  it("rejects the entire malformed document on both save and delete, preserving its original bytes", () => {
    const rule = { id: "a", name: "Videos", sourcePath: "", targetPath: "", stripBoilerplate: true, createdAt: "2026-01-01T00:00:00.000Z" };
    const next = { name: "Photos", sourcePath: "inbox", targetPath: "", stripBoilerplate: false };
    const documents = [
      "", "{", "null", "{}", "false", JSON.stringify([rule, null]), JSON.stringify([rule, { id: "b" }]),
      JSON.stringify([rule, { ...rule, id: "b", stripBoilerplate: "false" }]),
      JSON.stringify([rule, { ...rule, id: "b", createdAt: "yesterday" }]),
      JSON.stringify([rule, { ...rule, name: "duplicate id" }]),
      JSON.stringify([{ ...rule, unknownField: true }]),
      JSON.stringify(Array.from({ length: 21 }, (_, i) => ({ ...rule, id: String(i) }))),
    ];
    for (const raw of documents) {
      localStorage.setItem("pkp.ai.rules", raw);
      expect(loadOrgRules()).toEqual([]);
      expect(() => saveOrgRule(next)).toThrow();
      expect(localStorage.getItem("pkp.ai.rules")).toBe(raw);
      expect(() => deleteOrgRule(rule.id)).toThrow();
      expect(localStorage.getItem("pkp.ai.rules")).toBe(raw);
    }
    localStorage.setItem("pkp.ai.rules", JSON.stringify([rule]));
    const saved = saveOrgRule(next);
    expect(loadOrgRules()).toEqual([saved, rule]);
    expect(deleteOrgRule(saved.id)).toEqual([rule]);
    expect(loadOrgRules()).toEqual([rule]);
  });

  it("persists autonomy mode and SavedOrgRule CRUD + matching", () => {
    expect(loadAutonomyMode()).toBe("careful");
    saveAutonomyMode("smooth");
    expect(loadAutonomyMode()).toBe("smooth");

    const r1 = saveOrgRule({
      name: "Twitter 清理",
      sourcePath: "全部文件 / My Twitter",
      targetPath: "全部文件 / 精选视频",
      stripBoilerplate: true,
    });
    const r2 = saveOrgRule({
      name: "Twitter 清理 (更新)",
      sourcePath: "全部文件 / My Twitter",
      targetPath: "全部文件 / 精选视频",
      stripBoilerplate: true,
    });
    expect(loadOrgRules()).toHaveLength(1);
    expect(loadOrgRules()[0].id).toBe(r2.id);
    expect(loadOrgRules()[0].id).not.toBe(r1.id);
    expect(matchOrgRule("全部文件 / My Twitter")?.id).toBe(r2.id);
    expect(matchOrgRule("/root/全部文件 / My Twitter/")?.id).toBe(r2.id);
    const r3 = saveOrgRule({
      name: "带斜杠路径",
      sourcePath: "/全部文件 / Clips/",
      targetPath: "全部文件 / Out",
      stripBoilerplate: false,
    });
    expect(matchOrgRule("全部文件 / Clips")?.id).toBe(r3.id);
    deleteOrgRule(r3.id);
    deleteOrgRule(r2.id);
    expect(loadOrgRules()).toHaveLength(0);
  });
});
