import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";
import type { Account, DriveStatus, Entry, IndexProgress, ListRequest } from "../bindings/github.com/tonyflux/pkp/internal/services";
import type * as Services from "../bindings/github.com/tonyflux/pkp/internal/services";

const backend = vi.hoisted(() => ({ list: vi.fn(), progress: vi.fn(), pick: vi.fn() }));
vi.mock("./folderdialog", () => ({ pickLocalDirectory: backend.pick }));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", async (importOriginal) => {
  const services = await importOriginal<typeof Services>();
  return { ...services, DriveService: { ...services.DriveService, List: backend.list, IndexProgress: backend.progress } };
});

import FilesView from "./components/FilesView.vue";
import { accounts, drive, filesPlace, loadIndexProgress, loadMore, openView, ui, visibleFiles } from "./store";

let app: App;
let host: HTMLElement;

beforeEach(async () => {
  vi.stubGlobal("IntersectionObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, value: vi.fn() });
  backend.list.mockReset().mockResolvedValue({ entries: [], total: 0, offset: 0, live: false, nextPageToken: "" });
  backend.progress.mockReset();
  accounts.list = [{ id: "a", label: "Tony", login: "a@example.com" }, { id: "b", label: "Other", login: "b@example.com" }] as Account[];
  drive.status = { accountId: "a", configured: true } as DriveStatus;
  drive.indexProgress = { ready: true, phase: "idle", account: "a", syncedAt: "" } as IndexProgress;
  drive.trail = [{ id: "parent", name: "父级" }, { id: "child", name: "当前文件夹" }];
  drive.entries = [{ id: "file", name: "示例.mp4", folder: false, category: "video", size: 1, modifiedTime: "", path: "" } as Entry];
  drive.picked = [];
  drive.pickAnchor = "";
  ui.route = "files"; ui.view = "all"; ui.scope = "folder"; ui.query = ""; ui.category = "all"; ui.layout = "list"; ui.videoLayout = "files";
  host = document.createElement("div");
  document.body.append(host);
  app = createApp(FilesView);
  app.mount(host);
  await nextTick();
});

afterEach(() => {
  app.unmount();
  host.remove();
  Reflect.deleteProperty(HTMLElement.prototype, "scrollIntoView");
  vi.unstubAllGlobals();
  vi.clearAllMocks();
  accounts.list = [];
  drive.status = null;
  drive.indexProgress = null;
  drive.trail = [];
  drive.entries = [];
});

describe("file menu", () => {
  it.each([1, 2])("goes directly to the folder picker and preserves %i selected items on cancel", async n => {
    backend.pick.mockResolvedValue("");
    if (n === 2) drive.entries.push({ ...drive.entries[0], id: "other" });
    drive.picked = drive.entries.map(e => e.id);
    await nextTick();
    host.querySelector('[data-entry="file"]')!.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true }));
    await nextTick();
    const items = Array.from(document.querySelectorAll<HTMLButtonElement>('[role="menuitem"]'));
    items.find(b => b.textContent?.includes("创建快捷方式"))!.click();
    await nextTick();
    expect(backend.pick).toHaveBeenCalledOnce();
    expect(document.querySelector("[role=menu]")).toBeNull();
    expect(drive.picked).toHaveLength(n);
  });

  it("enables shortcuts in the new account while the previous folder picker is still pending", async () => {
    const picker = (Promise as PromiseConstructor & {
      withResolvers<T>(): { promise: Promise<T>; resolve: (value: T) => void };
    }).withResolvers<string>();
    backend.pick.mockReturnValueOnce(picker.promise);
    async function shortcutItem() {
      host.querySelector('[data-entry="file"]')!.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true }));
      await nextTick();
      return Array.from(document.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')).find(b => b.textContent?.includes("创建快捷方式"))!;
    }
    (await shortcutItem()).click();
    await nextTick();
    expect((await shortcutItem()).disabled).toBe(true);
    drive.status = { accountId: "b", configured: true } as DriveStatus;
    await nextTick();
    expect((await shortcutItem()).disabled).toBe(false);
    picker.resolve("");
    await nextTick();
  });

  it("offers restore and permanent deletion but no shortcut in the bin", async () => {
    ui.view = "trash";
    await nextTick();
    host.querySelector('[data-entry="file"]')!.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true }));
    await nextTick();
    const menu = document.querySelector('[role="menu"]')!;
    expect(menu.textContent).toContain("还原");
    expect(menu.textContent).not.toContain("快捷方式");
    menu.querySelector<HTMLButtonElement>("button.danger")!.click();
    await nextTick();
    expect(menu.querySelector(".confirm-go.irreversible")?.textContent).toContain("确认删除");
  });
});

describe("large directories", () => {
  it("reveals an unmounted file, keeps the focused control and selects across both sections", async () => {
    const root = host.querySelector<HTMLElement>(".scroll")!;
    Object.defineProperties(root, { clientWidth: { value: 900 }, clientHeight: { value: 400 } });
    // jsdom has no table layout. Give each tbody its natural origin and rows.
    const boxes = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
      if (this === root) return new DOMRect(0, 0, 900, 400);
      const index = Number(this.dataset.index ?? 0);
      const files = this.closest("table") === root.querySelector("table:last-of-type");
      return new DOMRect(0, (files ? 4600 : 50) + index * 45 - root.scrollTop, 900, 45);
    });
    try {
      drive.entries = Array.from({ length: 300 }, (_, i) => ({ ...drive.entries[0], id: `item${i}`, folder: i < 100 }));
      await nextTick();
      expect(host.querySelector('[data-entry="item210"]')).toBeNull();
      const focused = host.querySelector<HTMLButtonElement>('[data-entry="item4"] button')!;
      focused.focus();
      filesPlace.restore({ id: "item210", offset: -12, top: 0 });
      await vi.waitFor(() => expect(root.scrollTop).toBe(4600 + 110 * 45 + 12));
      expect(filesPlace.save()?.id).toBe("item210");
      expect(document.activeElement).toBe(focused);
      focused.blur();
      host.querySelector<HTMLElement>('[data-entry="item210"]')!.click();
      window.dispatchEvent(new KeyboardEvent("keydown", { key: "Home", shiftKey: true }));
      await nextTick();
      expect(drive.picked).toEqual(drive.entries.slice(0, 211).map(entry => entry.id));
      window.dispatchEvent(new KeyboardEvent("keydown", { key: "End" }));
      await nextTick();
      expect(drive.picked).toEqual(["item299"]);
      expect(host.querySelectorAll("[data-entry]").length).toBeLessThan(60);
    } finally {
      boxes.mockRestore();
    }
  });
});

describe("file location header", () => {
  it("navigates ancestors in path order and requests the chosen folder", async () => {
    const heading = host.querySelector(".head")!;
    expect(Array.from(heading.querySelectorAll("button, h1")).map((item) => item.textContent?.trim())).toEqual(["全部文件", "父级", "当前文件夹"]);
    expect(heading.querySelector('[title="当前账号"]')).toBeNull();
    heading.querySelector<HTMLButtonElement>('[title="父级"]')!.click();
    await vi.waitFor(() => expect(backend.list).toHaveBeenCalled());
    expect((backend.list.mock.calls[0][0] as ListRequest).parentId).toBe("parent");
    expect(drive.trail.map((crumb) => crumb.name)).toEqual(["父级"]);
  });

  it("lets breadcrumb keys reach navigation without selecting a file", async () => {
    const path = host.querySelector<HTMLElement>('.crumbs')!;
    path.focus();
    path.dispatchEvent(new KeyboardEvent("keydown", { key: "End", bubbles: true, cancelable: true }));
    await nextTick();
    expect(drive.picked).toEqual([]);
    expect(drive.selectedId).toBe("");
  });

  it("keeps the incomplete-index warning when browsing the whole drive", async () => {
    drive.indexProgress = { ...drive.indexProgress!, ready: false };
    ui.scope = "drive";
    await nextTick();
    expect(host.querySelector(".head h1")?.textContent).toBe("全部文件");
    expect(host.querySelector(".crumbs")).toBeNull();
    expect(host.querySelector('[role="status"]')?.textContent).toContain("本地索引建立中");
  });
});

describe("recently added files", () => {
  const recent = (id: string, createdTime: string, modifiedTime: string, category = "video") => ({
    id, name: `${id}.mp4`, parentId: "parent", folder: false, category, size: 1, createdTime, modifiedTime, path: "全部文件 / 父级",
  } as Entry);

  it("requests creation order across pages and returns to the previous folder", async () => {
    const newest = recent("new", "2026-10-03T12:00:00Z", "2026-01-01T00:00:00Z");
    const older = recent("old", "2026-10-01T12:00:00Z", "2026-11-01T00:00:00Z");
    backend.list.mockImplementation(async (request: ListRequest) => ({
      entries: request.offset ? [older] : [newest], total: 2, offset: request.offset, live: false, nextPageToken: "",
    }));
    ui.sortKey = "name";
    ui.sortAsc = true;
    await nextTick();
    backend.list.mockClear();

    await openView("recent");
    await nextTick();
    expect(backend.list).toHaveBeenLastCalledWith(expect.objectContaining({ view: "recent", sort: "created", asc: false, offset: 0 }));
    expect(host.querySelector(".head h1")?.textContent).toBe("最近添加");
    expect(host.textContent).toContain("2026/10/03");
    expect(host.textContent).toContain("全部文件 / 父级");
    ui.layout = "grid";
    await nextTick();
    expect(host.querySelector(".card .meta")?.textContent).toContain("保存时间 · 2026/10/03");
    expect(host.querySelector(".card .meta")?.textContent).toContain("全部文件 / 父级");
    await loadMore();
    await nextTick();
    expect(backend.list).toHaveBeenLastCalledWith(expect.objectContaining({ view: "recent", offset: 1 }));
    expect(visibleFiles.value.map((file) => file.id)).toEqual(["new", "old"]);

    ui.query = "old";
    await vi.waitFor(() => expect(backend.list).toHaveBeenLastCalledWith(expect.objectContaining({ view: "recent", query: "old", sort: "created" })));
    await openView("all");
    expect(drive.trail.map((crumb) => crumb.name)).toEqual(["父级", "当前文件夹"]);
  });

  it("waits for the index instead of showing the server's unordered tree", async () => {
    drive.indexProgress = { ...drive.indexProgress!, ready: false };
    await openView("recent");
    await nextTick();
    expect(backend.list).not.toHaveBeenCalled();
    expect(host.textContent).toContain("本地索引尚未就绪，最近添加将在索引就绪后显示。");
    expect(host.querySelector(".card")).toBeNull();
    expect(host.textContent).not.toContain("云盘里还没有文件");

    const file = recent("new", "2026-10-03T12:00:00Z", "2026-01-01T00:00:00Z");
    backend.list.mockResolvedValue({ entries: [file], total: 1, offset: 0, live: false, nextPageToken: "" });
    backend.progress.mockResolvedValue({ ...drive.indexProgress, ready: true });
    await loadIndexProgress();
    await vi.waitFor(() => expect(visibleFiles.value.map((entry) => entry.id)).toEqual(["new"]));
    expect(backend.list).toHaveBeenLastCalledWith(expect.objectContaining({ view: "recent" }));
  });

  it("reports a failed listing instead of saying there are no files", async () => {
    backend.list.mockRejectedValue(new Error("offline"));
    await openView("recent");
    await nextTick();
    expect(host.textContent).toContain("列表加载失败，请刷新重试");
    expect(host.textContent).not.toContain("这里还没有内容");
  });
});
