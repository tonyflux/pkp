import { afterEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";
import type { CardRow, FilesCard, Turn } from "./agent";
import AssistantSearchResults from "./components/AssistantSearchResults.vue";
import AssistantTurn from "./components/AssistantTurn.vue";
import { emptyQuery } from "./searchquery";

const actions = vi.hoisted(() => ({ organize: vi.fn(), clean: vi.fn(), search: vi.fn() }));
vi.mock("./store", async (original) => ({
  ...await original<Record<string, unknown>>(),
  organizeAssistantResults: actions.organize,
  cleanAssistantResults: actions.clean,
  openAssistantSearch: actions.search,
}));

let app: App | undefined;
let host: HTMLElement;
const row = (id: string, name: string, folder = false): CardRow => ({ id, name, folder, path: "Pictures", size: 1024, modified: "2026-01-24", played: "" });
const card = (rows: CardRow[]): FilesCard => ({ kind: "files", id: "search", title: "查找结果", state: "done", note: "", total: rows.length, rows, aggregate: [], query: emptyQuery() });
function mount(component: typeof AssistantSearchResults | typeof AssistantTurn, props: Record<string, unknown>) {
  host = document.createElement("div");
  document.body.append(host);
  app = createApp(component, props);
  app.mount(host);
}
function button(text: string) {
  return Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find((item) => item.textContent?.trim().includes(text));
}
afterEach(() => { app?.unmount(); app = undefined; host?.remove(); vi.clearAllMocks(); });

describe("contextual assistant results", () => {
  it("shows ordinary photos without irrelevant organize or cleanup actions", () => {
    const rows = [row("a", "Photo_1.jpg"), row("b", "Photo_2.jpg")];
    mount(AssistantSearchResults, { cards: [card(rows)], live: false, turnId: "turn" });
    expect(host.textContent).toContain("Photo_1.jpg");
    expect(button("定位")).toBeTruthy();
    expect(button("打开")).toBeTruthy();
    expect(button("按影视规则")).toBeUndefined();
    expect(button("清洗")).toBeUndefined();
    expect(button("清理展示")).toBeUndefined();
  });

  it("applies media and cleanup previews only to matching displayed files", async () => {
    const video = row("v", "Show.S01E01.mkv");
    const noisy = row("p", "HD - 海报 #promo.jpg");
    const other = row("d", "Notes.pdf");
    const folder = row("f", "folder", true);
    const foreign = { ...row("foreign", "Other.mp4"), accountLabel: "Other account" };
    mount(AssistantSearchResults, { cards: [card([video, noisy, other, folder, foreign])], live: false, turnId: "turn" });
    button("按影视规则整理 1 个视频")!.click();
    button("预览文件名清洗 1 项")!.click();
    expect(actions.organize).toHaveBeenCalledExactlyOnceWith([video]);
    expect(actions.clean).toHaveBeenCalledExactlyOnceWith([noisy]);
    expect(host.textContent).toContain("请核对序号、标识");
    expect(button("清理展示")).toBeUndefined();
    await nextTick();
  });

  it("removes an exact duplicate result table but retains unique comparisons and the original answer", () => {
    const text = "找到了图片。\n\n| 文件名 | 大小 |\n| --- | --- |\n| Photo_1.jpg | 1 KB |\n| Photo_2.jpg | 2 KB |\n\n| 名称 | 说明 |\n| --- | --- |\n| Photo_1.jpg | 最亮 |\n| Other.jpg | 最暗 |\n\n以上是结果。";
    mount(AssistantTurn, { turnId: "t", user: "这里有什么？", text, traces: [], cards: [card([row("a", "Photo_1.jpg"), row("b", "Photo_2.jpg")])], turn: { stop: "end" } as Turn, initial: "T", numbers: {} });
    expect(host.querySelectorAll("table")).toHaveLength(1);
    expect(host.querySelector("table")?.textContent).toContain("Other.jpg");
    expect(host.textContent).toContain("找到了图片");
    expect(host.querySelectorAll(".rows-card .rows li")).toHaveLength(2);
    expect(host.textContent).not.toContain("检查有没有可回收的重复大文件");
    expect(host.textContent).not.toContain("帮我清洗这些文件的标题并按目录归类");
  });
});
