import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { createApp, nextTick, type App } from "vue";
import CleanupConfirm from "./components/CleanupConfirm.vue";
import CleanupStatus from "./components/CleanupStatus.vue";
import { bytes } from "./format";
import { cleanup, type CleanupReceipt } from "./store";

let app: App | undefined;

beforeEach(() => {
  cleanup.confirming = "";
  cleanup.running = "";
  cleanup.taskId = "";
  cleanup.scope = [];
  cleanup.permanent = false;
  Object.assign(cleanup.dup, {
    stage: "result", loading: false, preparing: false, error: "", page: null,
    picked: {}, keep: {}, plan: null, receipt: null,
  });
});

afterEach(() => {
  app?.unmount();
  app = undefined;
  document.body.replaceChildren();
  cleanup.confirming = "";
  cleanup.dup.plan = null;
  cleanup.dup.receipt = null;
  cleanup.dup.error = "";
  cleanup.dup.picked = {};
  cleanup.scope = [];
  cleanup.permanent = false;
});

function mount(component: typeof CleanupConfirm | typeof CleanupStatus) {
  const host = document.createElement("div");
  document.body.append(host);
  app = createApp(component, component === CleanupStatus ? { tab: "dup" } : {});
  app.mount(host);
  return host;
}

async function showConfirmation(permanent: boolean) {
  mount(CleanupConfirm);
  cleanup.dup.plan = {
    entries: [{ id: "a", name: "副本 A", size: 1024 }, { id: "b", name: "副本 B", size: 2048 }],
    bytes: 3072,
    scope: "原扫描范围 · 最小文件 1 KB",
    permanent,
  };
  cleanup.confirming = "dup";
  await nextTick();
  await nextTick();
  return document.querySelector<HTMLElement>('[role="alertdialog"]')!;
}

function receipt(overrides: Partial<CleanupReceipt> = {}): CleanupReceipt {
  return { permanent: false, removed: 2, failed: [], bytes: 3072, stopped: false, remaining: { count: 7, bytes: 8192 }, ...overrides };
}

describe("duplicate cleanup confirmation", () => {
  it("keeps the frozen count, bytes, scope and permanent warning despite live changes", async () => {
    const dialog = await showConfirmation(true);
    cleanup.permanent = false;
    cleanup.scope = [{ id: "later", name: "之后的范围" }];
    cleanup.dup.picked = { later: true };
    await nextTick();

    expect(dialog.querySelector("h2")?.textContent).toBe("彻底删除 2 项？");
    expect(dialog.textContent).toContain(bytes(3072, "0 B"));
    expect(dialog.textContent).toContain("原扫描范围 · 最小文件 1 KB");
    expect(dialog.textContent).not.toContain("之后的范围");
    expect(dialog.textContent).toContain("仅处理本次确认的清单，之后新增的文件不会清理。");
    expect(dialog.querySelector("button.irreversible")?.textContent?.trim()).toBe("确认彻底删除");
    expect(document.activeElement?.textContent?.trim()).toBe("保留文件");
  });

  it("keeps a trash snapshot reversible when the live method changes to permanent", async () => {
    const dialog = await showConfirmation(false);
    cleanup.permanent = true;
    await nextTick();

    expect(dialog.querySelector("h2")?.textContent).toBe("把 2 项移到回收站？");
    expect(dialog.querySelector("button.irreversible")).toBeNull();
    expect(dialog.textContent).toContain("可以在回收站还原。");
    expect(document.activeElement?.textContent?.trim()).toBe("确认移到回收站");
  });
});

describe("duplicate cleanup receipt", () => {
  it.each([
    { stopped: false, failed: false, title: "清理已完成" },
    { stopped: false, failed: true, title: "清理部分完成" },
    { stopped: true, failed: false, title: "清理已停止" },
  ])("reports $title with the receipt's remaining removable amount", async ({ stopped, failed, title }) => {
    cleanup.dup.stage = "receipt";
    cleanup.dup.receipt = receipt({ stopped, failed: failed ? [{ id: "failed", name: "失败副本", error: "没有权限" } as CleanupReceipt["failed"][number]] : [] });
    const host = mount(CleanupStatus);
    await nextTick();

    expect(host.querySelector("h2")?.textContent).toBe(title);
    expect(host.textContent).toContain(`剩余可清理 7 项 · ${bytes(8192, "0 B")}`);
    expect(host.querySelector('[role="alert"]')).toBeNull();
    if (failed) {
      expect(host.querySelector(".failed strong")?.textContent).toBe("失败副本");
      expect(host.querySelector(".failed span")?.textContent).toBe("没有权限");
    }
    if (stopped) expect(host.textContent).toContain("未提交的项目保持不变，不计入失败");
  });

  it.each([
    { remaining: null, error: "索引不可用", message: "索引不可用" },
    { remaining: null, error: "", message: "读取失败" },
    { remaining: { count: 99, bytes: 99999 }, error: "刷新被中断", message: "刷新被中断" },
  ])("does not show an unknown or stale remaining amount as zero ($message)", async ({ remaining, error, message }) => {
    cleanup.dup.stage = "receipt";
    cleanup.dup.receipt = receipt({ removed: 0, remaining, failed: [{ id: "failed", name: "副本", error: "未处理" } as CleanupReceipt["failed"][number]] });
    cleanup.dup.error = error;
    const host = mount(CleanupStatus);
    await nextTick();

    expect(host.querySelector('[role="alert"]')?.textContent).toBe(`剩余量刷新失败：${message}`);
    expect(host.textContent).not.toContain("剩余可清理");
    expect(host.textContent).not.toContain("可以从回收站还原");
  });
});
