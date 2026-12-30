import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createApp, h, nextTick, ref } from "vue";
import type { App } from "vue";
import type * as Dom from "./dom";
import UpdateNotice from "./components/UpdateNotice.vue";
import { updates } from "./updatestore";
import { updatePageOpen } from "./updatePresentation";
import * as ripple from "./restartRipple";

const service = vi.hoisted(() => ({ Download: vi.fn(), Install: vi.fn(), Cancel: vi.fn(), Ignore: vi.fn(), RemindLater: vi.fn() }));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", () => ({ UpdateService: service }));
vi.mock("./store", () => ({ openSettings: vi.fn(), notify: vi.fn() }));
vi.mock("./dom", async (original) => ({ ...(await original<typeof Dom>()), onLinux: false, onWindows: false }));

const info = { version: "2.0.0", publishedAt: "2026-12-01", size: 4096, minOS: "12", compatible: true,
  notes: "# PKP 2.0.0\n\n## English\n\n- Files\n\n## 简体中文\n\n- **文件**预览。第二句。\n- 播放\n- 同步\n- 收藏\n\n[bad](javascript:alert(1))" };
const active = ref(true);
let app: App;
function mount(onOpenChange?: (open: boolean) => void) {
  const host = document.createElement("div");
  host.id = "app";
  document.body.append(host);
  app = createApp({ render: () => h(UpdateNotice, { active: active.value, onOpenChange }) });
  app.mount(host);
}
async function settle() {
  await nextTick();
  await vi.advanceTimersByTimeAsync(350);
  await nextTick();
}
function click(label: string) {
  const button = Array.from(document.querySelectorAll("button")).find(el => el.textContent?.trim() === label || el.getAttribute("aria-label") === label);
  expect(button?.disabled, label).toBe(false);
  button!.click();
}
function escape() {
  document.activeElement?.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.spyOn(document, "hasFocus").mockReturnValue(true);
  vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
  active.value = true;
  localStorage.setItem("pkp.updateNotice", "1");
  updates.state = { current: "1.9.0", automatic: true, supported: true, notice: true, phase: "available", error: "", lastChecked: "", received: 0, info: { ...info } };
  updates.error = "";
  updates.pending = false;
});
afterEach(() => {
  app?.unmount();
  document.body.replaceChildren();
  updatePageOpen.value = false;
  localStorage.removeItem("pkp.updateNotice");
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.resetAllMocks();
});

describe("automatic update prompts", () => {
  it("waits for the foreground, the editor and the previous dialog, then restores focus on Esc", async () => {
    active.value = false;
    mount(); await settle();
    expect(document.querySelector(".scrim")).toBeNull();
    vi.mocked(document.hasFocus).mockReturnValue(false);
    active.value = true; await settle();
    expect(document.querySelector(".scrim")).toBeNull();
    const editor = document.createElement("input"), back = document.createElement("button");
    document.body.append(editor, back); editor.focus();
    vi.mocked(document.hasFocus).mockReturnValue(true);
    window.dispatchEvent(new Event("focus")); await settle();
    expect(document.activeElement).toBe(editor);
    const other = document.createElement("div"); other.className = "scrim"; document.body.append(other);
    back.focus(); await settle();
    expect(document.querySelector("[role=dialog]")).toBeNull();
    other.remove(); await settle();
    const dialog = document.querySelector("[role=dialog]")!;
    expect(dialog.contains(document.activeElement)).toBe(true);
    expect(dialog.textContent).toContain("文件预览。");
    expect(dialog.textContent).not.toContain("第二句");
    expect(dialog.textContent).not.toContain("Files");
    expect(dialog.textContent).not.toContain("收藏");
    click("查看完整更新说明"); await nextTick();
    expect(dialog.textContent).toContain("Files");
    expect(dialog.textContent).toContain("第二句");
    expect(dialog.textContent).toContain("收藏");
    expect(dialog.querySelector('a[href^="javascript"]')).toBeNull();
    escape(); await settle();
    expect(service.RemindLater).toHaveBeenCalledOnce();
    expect(document.querySelector(".scrim")).toBeNull();
    expect(document.activeElement).toBe(back);
    expect(service.Download).not.toHaveBeenCalled();
  });

  it.each([false, true])("hands off to the next prompt only after the in-place layer is gone (reduced motion: %s)", async reduced => {
    vi.spyOn(window, "matchMedia").mockReturnValue({ matches: reduced, addEventListener() {}, removeEventListener() {} } as unknown as MediaQueryList);
    const changes: boolean[] = [];
    mount(open => {
      changes.push(open);
      if (!open) expect(document.querySelector("#app .update-layer")).toBeNull();
    });
    await settle();
    expect(document.querySelector("#app .update-layer [aria-modal=true]")).not.toBeNull();
    click("稍后提醒");
    await vi.advanceTimersByTimeAsync(0);
    if (!reduced) {
      expect(changes).toEqual([true]);
      expect(document.querySelector(".update-layer[inert]")).not.toBeNull();
      await settle();
    }
    expect(changes).toEqual([true, false]);
  });

  it.each(["unmount", "pagehide", "cancel", "withdraw"])("does not install a stale update after %s during restart", async reason => {
    const pending = (Promise as PromiseConstructor & {
      withResolvers<T>(): { promise: Promise<T>; resolve: (value: T) => void };
    }).withResolvers<boolean>();
    const effect = vi.spyOn(ripple, "restartRipple").mockReturnValueOnce(pending.promise);
    updates.state!.phase = "ready";
    mount(); await settle();
    click("重启并更新");
    const signal = effect.mock.calls[0][1];
    if (reason === "unmount") active.value = false;
    if (reason === "pagehide") window.dispatchEvent(new Event("pagehide"));
    if (reason === "withdraw") updates.state!.phase = "available";
    await nextTick();
    if (reason === "unmount" || reason === "pagehide") expect(signal.aborted).toBe(true);
    pending.resolve(reason !== "cancel");
    await settle();
    expect(service.Install).not.toHaveBeenCalled();
    if (reason === "pagehide" || reason === "cancel") {
      click("重启并更新"); await settle();
      expect(service.Install).toHaveBeenCalledOnce();
    }
  });

  it("does not prompt for a manual check, incompatible system or release already viewed in settings", async () => {
    updates.state!.notice = false;
    mount(); await settle();
    expect(document.querySelector("[role=dialog]")).toBeNull();
    updates.state!.info!.compatible = false;
    updates.state!.notice = true; await settle();
    expect(document.querySelector("[role=dialog]")).toBeNull();
    updatePageOpen.value = true;
    updates.state!.info!.compatible = true; await settle();
    updatePageOpen.value = false; await settle();
    expect(document.querySelector("[role=dialog]")).toBeNull();
    updates.state!.info!.version = "2.1.0"; await settle();
    expect(document.querySelector("[role=dialog]")?.textContent).toContain("2.1.0");
    click("忽略此版本"); await settle();
    expect(service.Ignore).toHaveBeenCalledOnce();
    expect(service.RemindLater).not.toHaveBeenCalled();
    expect(document.querySelector(".scrim")).toBeNull();
  });

  it("rechecks eligibility on unlock and drops a withdrawn offer while the window is hidden", async () => {
    mount(); await settle();
    expect(document.querySelector("[role=dialog]")?.textContent).toContain("2.0.0");
    active.value = false; await settle();
    expect(document.querySelector(".scrim")).toBeNull();
    vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    active.value = true; await settle();
    expect(document.querySelector(".scrim")).toBeNull();
    updates.state!.automatic = false; await nextTick();
    vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
    document.dispatchEvent(new Event("visibilitychange")); await settle();
    expect(document.querySelector(".scrim")).toBeNull();
    expect(service.RemindLater).not.toHaveBeenCalled();
  });

  it("does not hide a failed ignore or strand the user when preferences cannot be saved", async () => {
    service.Ignore.mockRejectedValueOnce(new Error("read-only settings"));
    service.RemindLater.mockRejectedValueOnce(new Error("read-only settings"));
    mount(); await settle();
    click("忽略此版本"); await settle();
    expect(document.querySelector("[role=alert]")?.textContent).toContain("read-only settings");
    escape(); await settle();
    expect(document.querySelector(".scrim")).toBeNull();
    expect(service.Install).not.toHaveBeenCalled();
  });

  it("keeps the same dialog when notice clears on download, through cancellation, failure and verification", async () => {
    mount(); await settle();
    const dialog = document.querySelector("[role=dialog]")!;
    click("下载更新"); await settle();
    Object.assign(updates.state!, { phase: "downloading", received: 2048, notice: false }); await settle();
    expect(dialog.querySelector("progress")?.value).toBe(2048);
    click("取消下载"); await settle();
    expect(service.Cancel).toHaveBeenCalledOnce();
    Object.assign(updates.state!, { phase: "available", received: 0 }); await settle();
    click("下载更新"); await settle();
    Object.assign(updates.state!, { phase: "downloading", received: 4096 }); await settle();
    expect(dialog.textContent).toContain("正在校验安装包");
    expect(dialog.textContent).not.toContain("重启并更新");
    Object.assign(updates.state!, { phase: "error", error: "integrity" }); await settle();
    expect(dialog.querySelector("[role=alert]")?.textContent).toContain("校验失败");
    click("重新下载"); await settle();
    expect(service.Download).toHaveBeenCalledTimes(3);
    Object.assign(updates.state!, { phase: "ready", error: "" }); await settle();
    expect(dialog.textContent).toContain("重启并更新");
    expect(service.Install).not.toHaveBeenCalled();
    click("重启并更新"); await settle();
    expect(service.Install).toHaveBeenCalledOnce();
    updates.state!.error = "installPermission"; await settle();
    expect(dialog.querySelector("[role=alert]")?.textContent).toContain("权限");
    click("关闭"); await settle();
    expect(service.RemindLater).toHaveBeenCalledOnce();
  });

  it.each(["ready", "error"])("keeps a dismissed download running, then shows only a light %s notice", async (phase) => {
    mount(); await settle();
    click("下载更新"); await settle();
    Object.assign(updates.state!, { phase: "downloading", notice: false }); await settle();
    escape(); await settle();
    expect(document.querySelector(".scrim")).toBeNull();
    expect(service.RemindLater).not.toHaveBeenCalled();
    expect(service.Cancel).not.toHaveBeenCalled();
    active.value = false;
    Object.assign(updates.state!, { phase, error: phase === "error" ? "download" : "" }); await settle();
    expect(document.querySelector("[role=status]")).toBeNull();
    active.value = true; await settle();
    expect(document.querySelector("[role=status]")?.textContent).toContain(phase === "ready" ? "通过校验" : "下载失败");
    expect(document.querySelector(".scrim")).toBeNull();
    click("查看更新"); await settle();
    expect(document.querySelector("[role=dialog]")?.textContent).toContain(phase === "ready" ? "重启并更新" : "重新下载");
    expect(service.Install).not.toHaveBeenCalled();
  });
});
