import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";
import type { AppLockState, DriveStatus, Entry, ShortcutProgress, ShortcutReport } from "../bindings/github.com/tonyflux/pkp/internal/services";
import type * as Services from "../bindings/github.com/tonyflux/pkp/internal/services";
import StatusPill from "./components/StatusPill.vue";
import { exportShortcuts } from "./shortcut-export";
import { accounts, appLock, dismiss, drive, loadAccounts, notify, ui, workspaceActive } from "./store";

const api = vi.hoisted(() => ({
  pick: vi.fn(), save: vi.fn(), cancel: vi.fn(), account: "a",
  listeners: new Set<(event: { data: ShortcutProgress }) => void>(),
}));
vi.mock("@wailsio/runtime", async original => ({
  ...await original<object>(),
  Events: {
    On(name: string, callback: (event: { data: ShortcutProgress }) => void) {
      if (name === "shortcut:progress") api.listeners.add(callback);
      return () => api.listeners.delete(callback);
    },
    Emit: async () => false,
  },
}));
vi.mock("./folderdialog", () => ({ pickLocalDirectory: api.pick }));
vi.mock("./dom", async original => ({ ...await original<object>(), onWindows: true }));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", async original => {
  const services = await original<typeof Services>();
  return { ...services, DriveService: {
    ...services.DriveService, ExportShortcuts: api.save, CancelShortcutExport: api.cancel,
    Accounts: async () => [{ id: "a" }, { id: "b" }],
    Status: async () => ({ accountId: api.account, configured: true }),
  } };
});

const desktop = String.raw`C:\Users\Tester\Desktop`;
const file = () => ({ id: "1", name: "one" } as Entry);
const pair = () => [file(), { ...file(), id: "2", name: "two" }];
const saved = { created: 1, processed: 1, stopped: "", cancelled: false, filename: "旅行 (1).lnk", failedIndex: -1, error: "" };
const cancelled = { ...saved, created: 0, processed: 0, stopped: "已取消", cancelled: true, filename: "" };
let app: App;
let host: HTMLElement;

function deferred<T>() {
  return (Promise as PromiseConstructor & {
    withResolvers<T>(): { promise: Promise<T>; resolve: (value: T) => void; reject: (reason: unknown) => void };
  }).withResolvers<T>();
}
function pendingExport() {
  const save = deferred<ShortcutReport>();
  const discard = vi.fn();
  api.save.mockReturnValueOnce(Object.assign(save.promise, { cancel: discard }));
  return { ...save, discard };
}
function progress(done: number, id = api.save.mock.calls[0][0]) {
  for (const callback of api.listeners) callback({ data: { id, done } });
}
async function changeAccount(id: string) {
  api.account = id;
  await loadAccounts();
  await nextTick();
}

beforeEach(() => {
  vi.useFakeTimers();
  api.pick.mockReset().mockResolvedValue(desktop);
  api.save.mockReset().mockResolvedValue(saved);
  api.cancel.mockReset().mockResolvedValue(undefined);
  api.account = "a";
  workspaceActive.value = false; // Switch through the real session reset without background drive reads.
  drive.status = { accountId: "a", configured: true } as DriveStatus;
  dismiss();
  host = document.createElement("div");
  app = createApp(StatusPill);
  app.mount(host);
});
afterEach(() => {
  app.unmount();
  appLock.state = null;
  accounts.switching = "";
  vi.useRealTimers();
  expect(api.listeners.size).toBe(0);
});

it("submits the original mixed owners and IDs once, then identifies the first failure and the saved destination", async () => {
  const entries = [file(), { ...file(), name: "other", folder: true, account: "b" }, { ...file(), id: "3" }];
  api.save.mockResolvedValue({ ...saved, created: 2, processed: 3, failedIndex: 1, error: "denied" });
  const run = exportShortcuts(entries);
  entries[0].id = "changed";
  entries[1].name = "renamed";
  entries.length = 0;
  await run;
  expect(api.save).toHaveBeenCalledExactlyOnceWith(expect.any(Number), [
    { account: "a", id: "1" }, { account: "b", id: "1" }, { account: "a", id: "3" },
  ], desktop);
  expect(ui.messageTone).toBe("error");
  expect(host.textContent).toContain("已创建 2 个快捷方式，失败 1 个，未处理 0 个");
  expect(host.textContent).toContain("首个失败项：other：denied");
  expect(host.textContent).toContain(desktop);
});

it("names the collision-adjusted link when only one shortcut succeeded", async () => {
  api.save.mockResolvedValueOnce({ ...saved, processed: 2, failedIndex: 0, error: "denied" });
  await exportShortcuts(pair());
  expect(host.textContent).toContain(`${saved.filename} · ${desktop}`);
  expect(host.textContent).toContain("one：denied");
  expect(ui.messageTone).toBe("error");
});

it("distinguishes picker cancellation from failure, releasing the guard without submitting", async () => {
  api.pick.mockResolvedValueOnce("").mockRejectedValueOnce(new Error("unavailable"));
  await exportShortcuts([file()]);
  expect(host.textContent).toBe("");
  await exportShortcuts([file()]);
  expect(api.save).not.toHaveBeenCalled();
  expect(ui.messageTone).toBe("error");
  expect(host.textContent).toContain("unavailable");
});

it("guards both picker and submission, keeps a slow single visible, and shows the actual Windows link", async () => {
  const picker = deferred<string>(), save = deferred<ShortcutReport>();
  api.pick.mockReturnValueOnce(picker.promise);
  api.save.mockReturnValueOnce(save.promise);
  const run = exportShortcuts([file()]);
  await exportShortcuts([file()]);
  picker.resolve(desktop);
  await vi.advanceTimersByTimeAsync(12_000);
  expect(host.textContent).toContain("正在创建快捷方式…");
  await exportShortcuts([file()]);
  expect(api.pick).toHaveBeenCalledOnce();
  expect(api.save).toHaveBeenCalledOnce();
  save.resolve(saved);
  await run;
  expect(host.textContent).toBe(`已创建快捷方式：旅行 (1).lnk · ${desktop}`);
  await vi.advanceTimersByTimeAsync(12_000);
  expect(host.textContent).toBe("");
  await exportShortcuts([file()]);
  expect(api.save).toHaveBeenCalledTimes(2);
});

it("keeps batch progress through other notices and idle periods, ignoring unrelated or reordered events", async () => {
  const save = deferred<ShortcutReport>();
  api.save.mockReturnValue(save.promise);
  const run = exportShortcuts([...pair(), { ...file(), id: "3" }]);
  await vi.advanceTimersByTimeAsync(12_000);
  expect(host.textContent).toContain("0 / 3");
  progress(1, 0);
  await nextTick();
  expect(host.textContent).toContain("0 / 3");
  progress(2);
  progress(1);
  notify("copied");
  await nextTick();
  expect(host.textContent).toContain("2 / 3");
  await vi.advanceTimersByTimeAsync(12_000);
  expect(host.textContent).toContain("正在创建快捷方式 · 2 / 3");
  save.resolve({ ...saved, created: 3, processed: 3 });
  await run;
  expect(host.textContent).toBe(`已创建 3 个快捷方式 · ${desktop}`);
});

it("cancels a slow single once, waits for the receipt and doesn't count untouched items as failures", async () => {
  const save = pendingExport();
  const run = exportShortcuts([file()]);
  await vi.advanceTimersByTimeAsync(12_000);
  const button = host.querySelector("button")!;
  expect(button.textContent).toBe("取消");
  button.click();
  button.click();
  await nextTick();
  expect(button.disabled).toBe(true);
  expect(button.textContent).toBe("正在停止…");
  expect(api.cancel).toHaveBeenCalledExactlyOnceWith(api.save.mock.calls[0][0]);
  expect(save.discard).not.toHaveBeenCalled();
  await exportShortcuts([file()]);
  expect(api.pick).toHaveBeenCalledOnce();
  save.resolve(cancelled);
  await run;
  expect(host.textContent).toBe("已创建 0 个快捷方式，失败 0 个，未处理 1 个 · 已取消");
  expect(ui.messageTone).toBe("info");
});

it("keeps a batch cancellable after a rejected stop and distinguishes its first failure from the stop reason", async () => {
  const save = pendingExport();
  api.cancel.mockRejectedValueOnce(new Error("offline"));
  const run = exportShortcuts([...pair(), { ...file(), id: "3" }, { ...file(), id: "4" }]);
  await vi.advanceTimersByTimeAsync(0);
  host.querySelector("button")!.click();
  await vi.advanceTimersByTimeAsync(0);
  expect(host.textContent).toContain("offline");
  const retry = Array.from(host.querySelectorAll("button")).find(b => b.textContent === "取消")!;
  retry.click();
  expect(api.cancel).toHaveBeenCalledTimes(2);
  save.resolve({ ...saved, processed: 2, failedIndex: 1, error: "denied", stopped: "已取消", cancelled: true });
  await run;
  expect(ui.messageTone).toBe("error");
  expect(host.textContent).toContain("已创建 1 个快捷方式，失败 1 个，未处理 2 个 · 已取消");
  expect(host.textContent).toContain(saved.filename);
  expect(host.textContent).not.toContain(desktop);
  expect(host.textContent).toContain("首个失败项：two：denied");
});

it("drops old listeners immediately and isolates a replacement batch from stale progress, results, stop errors and cleanup", async () => {
  const stop = deferred<void>();
  api.cancel.mockReturnValueOnce(stop.promise);
  const old = pendingExport();
  const first = exportShortcuts(pair());
  await vi.advanceTimersByTimeAsync(0);
  host.querySelector("button")!.click();
  await changeAccount("b");
  expect(old.discard).toHaveBeenCalledOnce();
  expect(api.listeners.size).toBe(0);
  expect(host.textContent).toBe("");
  const save = pendingExport();
  const next = exportShortcuts(pair());
  await vi.advanceTimersByTimeAsync(0);
  expect(api.save.mock.calls[1][0]).toBeGreaterThan(api.save.mock.calls[0][0]);
  progress(1);
  stop.reject(new Error("old stop error"));
  old.resolve({ ...saved, processed: 2, failedIndex: 1, error: "private" });
  await first;
  await nextTick();
  expect(host.textContent).toContain("0 / 2");
  expect(host.textContent).not.toMatch(/private|old stop error/);
  expect(host.querySelector("button")!.textContent).toBe("取消");
  progress(1, api.save.mock.calls[1][0]);
  await nextTick();
  expect(host.textContent).toContain("1 / 2");
  save.resolve({ ...saved, created: 2, processed: 2 });
  await next;
  expect(host.textContent).toContain("已创建 2 个快捷方式");
});

it("releases the picker on switch, discards its result even after switching back and hides the previous receipt", async () => {
  await exportShortcuts([file()]);
  expect(host.textContent).toContain(saved.filename);
  const picker = deferred<string>();
  api.pick.mockReturnValueOnce(picker.promise);
  const run = exportShortcuts([file()]);
  await changeAccount("b");
  expect(host.textContent).toBe("");
  await exportShortcuts([file()]);
  expect(api.save).toHaveBeenLastCalledWith(expect.any(Number), [{ account: "b", id: "1" }], desktop);
  await changeAccount("a");
  picker.resolve(desktop);
  await run;
  expect(api.save).toHaveBeenCalledTimes(2);
  expect(host.textContent).toBe("");
});

it("invalidates a picker as soon as switching starts, before the new account is loaded", async () => {
  const picker = deferred<string>();
  api.pick.mockReturnValueOnce(picker.promise);
  const run = exportShortcuts([file()]);
  accounts.switching = "b";
  picker.resolve(desktop);
  await run;
  expect(api.save).not.toHaveBeenCalled();
});

it("invalidates the picker across a quick lock but retains the submitted batch's lock receipt", async () => {
  const picker = deferred<string>();
  api.pick.mockReturnValueOnce(picker.promise);
  const run = exportShortcuts([file()]);
  appLock.state = { locked: true } as AppLockState;
  appLock.state = null;
  picker.resolve(desktop);
  await run;
  expect(api.save).not.toHaveBeenCalled();

  const save = pendingExport();
  const batch = exportShortcuts(pair());
  await vi.advanceTimersByTimeAsync(0);
  appLock.state = { locked: true } as AppLockState;
  appLock.state = null;
  await nextTick();
  expect(host.textContent).toContain("正在停止…");
  expect(api.cancel).not.toHaveBeenCalled();
  expect(save.discard).not.toHaveBeenCalled();
  save.resolve({ ...saved, stopped: "已锁定" });
  await batch;
  expect(host.textContent).toContain("已创建 1 个快捷方式，失败 0 个，未处理 1 个 · 已锁定");
  expect(host.textContent).not.toContain("首个失败项");
});

it.each(["switch", "pagehide"])("stops the backend and ignores a late rejection on %s", async exit => {
  const save = pendingExport();
  const run = exportShortcuts(pair());
  await vi.advanceTimersByTimeAsync(0);
  if (exit === "switch") await changeAccount("b");
  else window.dispatchEvent(new Event("pagehide"));
  expect(api.cancel).toHaveBeenCalledExactlyOnceWith(api.save.mock.calls[0][0]);
  expect(save.discard).toHaveBeenCalledOnce();
  expect(api.listeners.size).toBe(0);
  save.reject(new Error("private"));
  await run;
  expect(host.textContent).toBe("");
});

it("ignores a picker error after switching away and back", async () => {
  const picker = deferred<string>();
  api.pick.mockReturnValueOnce(picker.promise);
  const run = exportShortcuts([file()]);
  await changeAccount("b");
  await changeAccount("a");
  notify("current");
  picker.reject(new Error("private path"));
  await run;
  expect(api.save).not.toHaveBeenCalled();
  expect(host.textContent).toBe("current");
});

it("clears progress on rejected RPCs and never announces an empty result as saved", async () => {
  api.save.mockRejectedValueOnce(new Error("locked"))
    .mockResolvedValueOnce({ ...saved, created: 0, filename: "", failedIndex: 0, error: "denied" })
    .mockResolvedValueOnce({ ...saved, filename: "" });
  await exportShortcuts(pair());
  expect(host.textContent).toContain("locked");
  expect(host.textContent).not.toContain("正在创建");
  expect(api.listeners.size).toBe(0);
  await exportShortcuts([file()]);
  expect(host.textContent).toMatch(/0.*1.*one.*denied/);
  expect(host.textContent).not.toContain(desktop);
  await exportShortcuts([file()]);
  expect(ui.messageTone).toBe("error");
  expect(host.textContent).toContain("未返回快捷方式文件名");
});
