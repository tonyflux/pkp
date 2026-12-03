import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";
import type * as Services from "../bindings/github.com/tonyflux/pkp/internal/services";
import type { Account, CloudConfigStatus, DriveStatus } from "../bindings/github.com/tonyflux/pkp/internal/services";

const backend = vi.hoisted(() => ({
  current: "b",
  list: [] as Account[],
  read: vi.fn<(account: string) => Promise<CloudConfigStatus>>(),
  initialize: vi.fn<(account: string) => Promise<CloudConfigStatus>>(),
  answers: new Map<string, (...args: unknown[]) => unknown>(),
}));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", async (importOriginal) => {
  const real = await importOriginal<typeof Services>();
  return {
    ...real,
    DriveService: new Proxy({}, {
      get: (_target, name: string) => {
        if (name === "CloudConfig") return backend.read;
        if (name === "InitializeCloudConfig") return backend.initialize;
        return (...args: unknown[]) => Promise.resolve(backend.answers.get(name)?.(...args) ?? null);
      },
    }),
  };
});

import SettingsView from "./components/SettingsView.vue";
import {
  accounts, cloudConfigs, drive, initializeCloudConfig, loadAccounts, loadCloudConfig,
  memberships, removeAccount, settingsFocus, switchAccount, ui,
} from "./store";
import { applyLanguage, t, type Locale } from "./i18n";

function deferred<T>() {
  return (Promise as PromiseConstructor & {
    withResolvers<T>(): { promise: Promise<T>; resolve: (value: T) => void; reject: (reason?: unknown) => void };
  }).withResolvers<T>();
}
// Drain the real store's nested awaits without timers or backend-dependent delays.
async function settle() {
  for (let i = 0; i < 200; i++) await Promise.resolve();
  await nextTick();
}
function status(id = backend.current): DriveStatus {
  return {
    accountId: id, configured: true, account: `${id}@example.test`, clientId: "", deviceId: id,
    userId: `user-${id}`, apiBaseUrl: "", tokenExpiry: "", configDir: "", needsPassword: false,
  };
}
function account(id: string): Account {
  return {
    id, login: `${id}@example.test`, label: id === "a" ? "Alpha" : "Beta", nickname: "", avatar: "",
    current: id === backend.current, needsPassword: false, usedAt: "", aiConsent: false, aiContentConsent: false,
  };
}
function result(id: string, initialized = true): CloudConfigStatus {
  return { accountId: id, userId: `user-${id}`, initialized };
}
let app: App | undefined;
let host: HTMLElement;
async function mount(accountsTab = true) {
  settingsFocus.tab = accountsTab ? "accounts" : "";
  host = document.createElement("div");
  document.body.append(host);
  app = createApp(SettingsView);
  app.mount(host);
  await settle();
}
function row(id: string): HTMLElement {
  const found = Array.from(host.querySelectorAll<HTMLElement>(".account-row"))
    .find((element) => element.querySelector(".account-identity strong")?.textContent === (id === "a" ? "Alpha" : "Beta"));
  expect(found, `account row ${id}`).toBeDefined();
  return found!;
}
function findButton(container: HTMLElement, text: string) {
  return Array.from(container.querySelectorAll<HTMLButtonElement>("button"))
    .find((element) => element.textContent?.trim() === text);
}
function button(container: HTMLElement, text: string) {
  const found = findButton(container, text);
  expect(found, `button ${text}`).toBeDefined();
  return found!;
}
async function click(container: HTMLElement, key: string) {
  button(container, t(key)).click();
  await settle();
}
function expectNoEnable(id: string) {
  expect(findButton(row(id), t("启用云端配置"))).toBeUndefined();
}
function expectOwnStatus(id: string) {
  const state = row(id).querySelector('[role="status"]');
  expect(state?.textContent).toContain(t("已初始化"));
  expect(state?.textContent).toContain(`user-${id}`);
  expect(state?.textContent).not.toContain(`user-${id === "a" ? "b" : "a"}`);
}

beforeEach(() => {
  backend.current = "b";
  backend.list = [account("a"), account("b")];
  backend.read.mockReset().mockImplementation(async (id) => result(id, false));
  backend.initialize.mockReset().mockImplementation(async (id) => result(id));
  backend.answers.clear();
  backend.answers.set("Accounts", () => backend.list.map((a) => ({ ...a, current: a.id === backend.current })));
  backend.answers.set("Status", () => status());
  backend.answers.set("SwitchAccount", (id) => { backend.current = String(id); return status(); });
  backend.answers.set("RemoveAccount", (id) => {
    backend.list = backend.list.filter((a) => a.id !== id);
    return status();
  });
  backend.answers.set("List", () => ({ entries: [], total: 0, offset: 0, live: false, nextPageToken: "" }));
  backend.answers.set("Quota", () => ({ limit: 10, usage: 0, usageInTrash: 0, isUnlimited: false, breakdown: null }));
  backend.answers.set("IndexProgress", () => ({ accountId: backend.current, running: false }));
  backend.answers.set("Tasks", () => ({ tasks: [], nextPageToken: "", expiresIn: 0 }));
  for (const name of ["Arrivals", "RecentPlays", "ExternalOpens"]) backend.answers.set(name, () => []);
  for (const id of Object.keys(cloudConfigs)) delete cloudConfigs[id];
  for (const id of Object.keys(memberships)) delete memberships[id];
  accounts.list = backend.list.map((a) => ({ ...a }));
  accounts.switching = "";
  accounts.dialog = null;
  drive.status = status();
  drive.entries = [];
  drive.picked = [];
  drive.trail = [];
  Object.assign(ui, { route: "settings", view: "all", scope: "folder", query: "", message: "" });
  applyLanguage("en", "en");
});
afterEach(() => {
  app?.unmount();
  app = undefined;
  document.body.replaceChildren();
  applyLanguage("zh-Hans", "zh-Hans");
});

describe("AI extension settings navigation", () => {
  it("opens the appropriate panel and supports keyboard tab navigation", async () => {
    backend.answers.set("AIInspectSkills", () => ({ path: "", skills: [], problems: [] }));
    backend.answers.set("AIMCPServers", () => []);
    await mount(false);
    await click(host, "AI 扩展");
    expect(host.textContent).toContain(t("尚未安装技能。"));
    const skills = host.querySelector<HTMLButtonElement>("#extensions-tab-skills")!;
    skills.focus();
    skills.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }));
    await settle();
    expect(host.querySelector("#extensions-tab-mcp")?.getAttribute("aria-selected")).toBe("true");
    expect(document.activeElement?.id).toBe("extensions-tab-mcp");
    settingsFocus.tab = "ai-extensions";
    await settle();
    expect(host.querySelector("#extensions-tab-skills")?.getAttribute("aria-selected")).toBe("true");
    settingsFocus.tab = "ai-mcp";
    await settle();
    expect(host.querySelector("#extensions-tab-mcp")?.getAttribute("aria-selected")).toBe("true");
  });
});

describe("account cloud configuration in Settings", () => {
  it("does not check or initialize on mount, account management visits, or account switches", async () => {
    await mount(false);
    expect(backend.read).not.toHaveBeenCalled();
    await click(host, "账号管理");
    await switchAccount("a");
    await settle();
    await click(host, "基本");
    await click(host, "账号管理");
    expect(backend.read).not.toHaveBeenCalled();
    expect(backend.initialize).not.toHaveBeenCalled();
    expectNoEnable("a");
    expectNoEnable("b");
  });

  it("checks and explicitly enables A while B stays current, with independent row identities", async () => {
    await mount();
    await click(row("a"), "PKP 云端配置");
    expect(backend.read.mock.calls).toEqual([["a"]]);
    expect(backend.initialize).not.toHaveBeenCalled();
    expect(row("a").textContent).toContain("Not initialized");
    expectNoEnable("b");
    await click(row("a"), "启用云端配置");
    expect(backend.initialize.mock.calls).toEqual([["a"]]);
    expect(backend.current).toBe("b");
    expect(drive.status?.accountId).toBe("b");
    expectOwnStatus("a");
    expect(row("b").textContent).not.toContain("user-a");
    backend.read.mockResolvedValueOnce(result("b"));
    await click(row("b"), "PKP 云端配置");
    expectOwnStatus("a");
    expectOwnStatus("b");
  });

  it("disables duplicate reads and enables until their deferred responses settle", async () => {
    const read = deferred<CloudConfigStatus>();
    backend.read.mockReturnValueOnce(read.promise);
    await mount();
    await click(row("a"), "PKP 云端配置");
    expect(row("a").querySelector('[role="status"]')?.textContent).toContain("Checking…");
    expect(button(row("a"), "PKP cloud configuration").disabled).toBe(true);
    button(row("a"), "PKP cloud configuration").click();
    await loadCloudConfig("a");
    expect(backend.read).toHaveBeenCalledTimes(1);
    read.resolve(result("a", false));
    await settle();
    const initialize = deferred<CloudConfigStatus>();
    backend.initialize.mockReturnValueOnce(initialize.promise);
    await click(row("a"), "启用云端配置");
    expect(row("a").querySelector('[role="status"]')?.textContent).toContain("Enabling…");
    expect(button(row("a"), "PKP cloud configuration").disabled).toBe(true);
    const enable = findButton(row("a"), "Enable cloud configuration");
    if (enable) { expect(enable.disabled).toBe(true); enable.click(); }
    await initializeCloudConfig("a");
    expect(backend.initialize).toHaveBeenCalledTimes(1);
    expect(button(row("b"), "PKP cloud configuration").disabled).toBe(false);
    initialize.resolve(result("a"));
    await settle();
    expectOwnStatus("a");
  });

  it.each(["read", "initialize"] as const)("clears prior conclusions after failed %s and only offers a read-only retry", async (operation) => {
    await mount();
    backend.read.mockResolvedValueOnce(result("a", operation === "read"));
    await click(row("a"), "PKP 云端配置");
    const failure = deferred<CloudConfigStatus>();
    if (operation === "read") backend.read.mockReturnValueOnce(failure.promise);
    else backend.initialize.mockReturnValueOnce(failure.promise);
    await click(row("a"), operation === "read" ? "PKP 云端配置" : "启用云端配置");
    failure.reject(new Error("Cloud configuration unavailable"));
    await settle();
    expect(cloudConfigs.a.value).toBeNull();
    expect(row("a").querySelector('[role="alert"]')?.textContent).toContain("Cloud configuration unavailable");
    expect(row("b").querySelector('[role="alert"]')).toBeNull();
    expect(row("a").textContent).not.toContain("user-a");
    expectNoEnable("a");
    const writes = backend.initialize.mock.calls.length;
    const reads = backend.read.mock.calls.length;
    await click(row("a"), "重新检查");
    expect(backend.read.mock.calls.length).toBe(reads + 1);
    expect(backend.read).toHaveBeenLastCalledWith("a");
    expect(backend.initialize).toHaveBeenCalledTimes(writes);
    expect(row("a").querySelector('[role="alert"]')).toBeNull();
    expect(row("a").textContent).toContain("Not initialized");
  });

  it("retains only A's result when the current account changes during A's request", async () => {
    const pending = deferred<CloudConfigStatus>();
    backend.read.mockReturnValueOnce(pending.promise);
    await mount();
    await click(row("a"), "PKP 云端配置");
    expect(await switchAccount("a")).toBe(true);
    expect(await switchAccount("b")).toBe(true);
    pending.resolve(result("a"));
    await settle();
    expectOwnStatus("a");
    expect(cloudConfigs.b).toBeUndefined();
    expect(row("b").textContent).not.toContain("user-a");
    expect(backend.read.mock.calls).toEqual([["a"]]);
    expect(backend.initialize).not.toHaveBeenCalled();
  });

  it.each(["remove", "external removal", "expired"] as const)("drops cached state after %s and fences a late result", async (change) => {
    await mount();
    backend.read.mockResolvedValueOnce(result("a"));
    await click(row("a"), "PKP 云端配置");
    expectOwnStatus("a");
    const pending = deferred<CloudConfigStatus>();
    backend.read.mockReturnValueOnce(pending.promise);
    await click(row("a"), "PKP 云端配置");
    if (change === "remove") expect(await removeAccount("a")).toBe(true);
    else {
      if (change === "expired") backend.list = backend.list.map((a) => ({ ...a, needsPassword: a.id === "a" }));
      else backend.list = backend.list.filter((a) => a.id !== "a");
      await loadAccounts();
    }
    expect(cloudConfigs.a).toBeUndefined();
    pending.resolve(result("a"));
    await settle();
    expect(cloudConfigs.a).toBeUndefined();
    expect(host.textContent).not.toContain("user-a");
    if (change === "expired") {
      expect(button(row("a"), "PKP cloud configuration").disabled).toBe(true);
      expect(row("a").textContent).toContain(t("需要重新登录"));
    } else expect(host.querySelectorAll(".account-row")).toHaveLength(1);
  });

  it.each(["success", "error"] as const)("does not let a replaced read object accept stale %s", async (outcome) => {
    const old = deferred<CloudConfigStatus>();
    const fresh = deferred<CloudConfigStatus>();
    backend.read.mockReturnValueOnce(old.promise).mockReturnValueOnce(fresh.promise);
    await mount();
    await click(row("a"), "PKP 云端配置");
    const previous = cloudConfigs.a;
    delete cloudConfigs.a;
    await settle();
    await click(row("a"), "PKP 云端配置");
    expect(cloudConfigs.a).not.toBe(previous);
    fresh.resolve(result("a", false));
    await settle();
    if (outcome === "success") old.resolve(result("a"));
    else old.reject(new Error("stale failure"));
    await settle();
    expect(cloudConfigs.a.value).toEqual(result("a", false));
    expect(cloudConfigs.a.error).toBe("");
    expect(cloudConfigs.a.pending).toBe("");
    expect(row("a").textContent).toContain("Not initialized");
    expect(row("a").querySelector('[role="alert"]')).toBeNull();
  });

  it("keeps an account's pending request and cached result across unmount and remount", async () => {
    const pending = deferred<CloudConfigStatus>();
    backend.read.mockReturnValueOnce(pending.promise);
    await mount();
    await click(row("a"), "PKP 云端配置");
    app!.unmount(); app = undefined; host.remove();
    await mount();
    expect(row("a").textContent).toContain("Checking…");
    expect(backend.read).toHaveBeenCalledTimes(1);
    pending.resolve(result("a"));
    await settle();
    expectOwnStatus("a");
    app!.unmount(); app = undefined; host.remove();
    await mount();
    expectOwnStatus("a");
    expect(backend.read).toHaveBeenCalledTimes(1);
    expect(backend.initialize).not.toHaveBeenCalled();
  });

  it.each<Locale>(["zh-Hans", "zh-Hant", "en", "ja", "ko"])("mounts localized accessible controls and row status in %s", async (locale) => {
    applyLanguage(locale, locale);
    await mount();
    const inspect = button(row("a"), t("PKP 云端配置"));
    expect(inspect.getAttribute("aria-label")).toContain("Alpha");
    inspect.focus();
    expect(document.activeElement).toBe(inspect);
    inspect.click();
    await settle();
    expect(row("a").querySelector('[role="status"]')?.textContent).toContain(t("未初始化"));
    const enable = button(row("a"), t("启用云端配置"));
    expect(enable.disabled).toBe(false);
    enable.focus();
    expect(document.activeElement).toBe(enable);
    enable.click();
    await settle();
    expectOwnStatus("a");
    expect(row("a").textContent).toContain("/.pkp/account.json");
  });
});
