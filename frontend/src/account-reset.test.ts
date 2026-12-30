import { afterEach, expect, it, vi } from "vitest";
import { nextTick } from "vue";
import type { AppLockState, DriveStatus, Entry } from "../bindings/github.com/tonyflux/pkp/internal/services";

const bridge = vi.hoisted(() => ({
  state: vi.fn(), forget: vi.fn(), close: vi.fn(async () => {}), accounts: vi.fn(),
  listeners: new Set<(event: { data: AppLockState }) => void>(),
}));
vi.mock("@wailsio/runtime", async original => ({
  ...await original<object>(), Window: { Get: () => ({}), Close: bridge.close },
  Events: { On(name: string, fn: (event: { data: AppLockState }) => void) {
    if (name === "applock:state") bridge.listeners.add(fn);
    return () => bridge.listeners.delete(fn);
  } },
}));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", async original => ({
  ...await original<object>(), AppLockService: { State: bridge.state, ForgetAndSignOut: bridge.forget },
  DriveService: { Accounts: bridge.accounts, Profile: async () => null },
}));

const locked = { enabled: true, locked: true } as AppLockState;
const reload = vi.fn();
async function renderer(role: string) {
  // Each real Wails document selects its role at module initialization.
  vi.resetModules();
  vi.stubGlobal("location", { search: `?window=${role}`, reload });
  const store = await import("./store");
  bridge.state.mockResolvedValue(locked);
  await store.watchAppLock();
  return store;
}

afterEach(() => {
  vi.restoreAllMocks(); vi.unstubAllGlobals(); vi.clearAllMocks();
  bridge.listeners.clear();
  sessionStorage.removeItem("pkp.cleanupFailed");
  localStorage.removeItem("pkp.savedSearches.a");
  localStorage.removeItem("pkp.roamingEdits.a");
  localStorage.removeItem("pkp.savedSearches.b");
  localStorage.removeItem("pkp.offlineLinkTasks");
  localStorage.removeItem("pkp.ai.extensionConsent");
  delete document.documentElement.dataset.locked;
});

it("does not reveal a relocked window when the old unlock reply arrives", async () => {
  const main = await renderer("main");
  for (const fn of bridge.listeners) {
    fn({ data: { ...locked, revision: 3 } });
    fn({ data: { ...locked, revision: 2, locked: false } });
  }
  await nextTick();
  expect(main.appLocked.value).toBe(true);
  expect(document.documentElement.hasAttribute("data-locked")).toBe(true);
});

it.each(["player", "viewer"])("keeps the main window covered across a reset from %s", async role => {
  const main = await renderer("main");
  main.drive.status = { accountId: "a", configured: true } as DriveStatus;
  main.drive.entries = [{ name: "private" } as Entry];
  localStorage.setItem("pkp.savedSearches.a", "private");
  localStorage.setItem("pkp.roamingEdits.a", "private");
  const child = await renderer(role);
  bridge.forget.mockImplementation(async () => {
    for (const fn of bridge.listeners) fn({ data: { ...locked, locked: false, enabled: false, reset: 1 } });
  });
  await child.forgetAppLock();
  await nextTick();
  expect(main.appLocked.value).toBe(true);
  expect(child.appLocked.value).toBe(true);
  expect(document.documentElement.hasAttribute("data-locked")).toBe(true);
  expect(localStorage.getItem("pkp.savedSearches.a")).toBeNull();
  expect(localStorage.getItem("pkp.roamingEdits.a")).toBeNull();
  expect(reload).toHaveBeenCalledOnce();
  expect(bridge.close).toHaveBeenCalledOnce();
});

it("reloads behind the mask and continues cleanup after a storage refusal", async () => {
  const main = await renderer("main");
  localStorage.setItem("pkp.savedSearches.a", "blocked");
  localStorage.setItem("pkp.savedSearches.b", "remove");
  const remove = Storage.prototype.removeItem;
  vi.spyOn(Storage.prototype, "removeItem").mockImplementation(function (this: Storage, name) {
    if (name === "pkp.savedSearches.a") throw new Error("blocked");
    remove.call(this, name);
  });
  const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
  bridge.forget.mockResolvedValue(undefined);
  await main.forgetAppLock();
  expect(warn).toHaveBeenCalled();
  expect(sessionStorage.getItem("pkp.cleanupFailed")).toBe("1");
  expect(main.appLocked.value).toBe(true);
  expect(localStorage.getItem("pkp.savedSearches.b")).toBeNull();
  expect(reload).toHaveBeenCalledOnce();
});

it.each(["pkp.ai.extensionConsent", "pkp.offlineLinkTasks"])("reports blocked cleanup of %s without skipping other records", async blocked => {
  localStorage.setItem("pkp.ai.extensionConsent", JSON.stringify({ a: "private" }));
  localStorage.setItem("pkp.offlineLinkTasks", JSON.stringify({ a: { account: "a", key: "link", at: 1 } }));
  localStorage.setItem("pkp.savedSearches.a", "private");
  const main = await renderer("main");
  const remove = Storage.prototype.removeItem;
  vi.spyOn(Storage.prototype, "removeItem").mockImplementation(function (this: Storage, key) {
    if (key === blocked) throw new Error("blocked");
    remove.call(this, key);
  });
  vi.spyOn(console, "warn").mockImplementation(() => {});
  bridge.forget.mockResolvedValue(undefined);
  await main.forgetAppLock();
  expect(sessionStorage.getItem("pkp.cleanupFailed")).toBe("1");
  expect(localStorage.getItem("pkp.savedSearches.a")).toBeNull();
  expect(localStorage.getItem(blocked === "pkp.ai.extensionConsent" ? "pkp.offlineLinkTasks" : "pkp.ai.extensionConsent")).toBeNull();
  expect(reload).toHaveBeenCalledOnce();
});

it("discards the old screen but preserves the surviving account after a partial reset", async () => {
  const main = await renderer("main");
  localStorage.setItem("pkp.savedSearches.a", "removed");
  localStorage.setItem("pkp.savedSearches.b", "retained");
  bridge.accounts.mockResolvedValue([{ id: "b" }]);
  for (const fn of bridge.listeners) fn({ data: { ...locked, locked: false, reset: 1 } });
  await nextTick();
  expect(main.appLocked.value).toBe(true);
  expect(localStorage.getItem("pkp.savedSearches.a")).toBeNull();
  expect(localStorage.getItem("pkp.savedSearches.b")).toBe("retained");
  expect(reload).toHaveBeenCalledOnce();
});
