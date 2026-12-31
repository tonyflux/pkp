import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";
import type * as Services from "../bindings/github.com/tonyflux/pkp/internal/services";
import type { Account, DriveStatus, LicenseStatus } from "../bindings/github.com/tonyflux/pkp/internal/services";

const backend = vi.hoisted(() => ({
  current: "b",
  list: [] as Account[],
  check: vi.fn<(account: string) => Promise<LicenseStatus>>(),
  activate: vi.fn<(account: string, code: string, saveToCloud: boolean) => Promise<LicenseStatus>>(),
  sync: vi.fn<(account: string) => Promise<LicenseStatus>>(),
  answers: new Map<string, (...args: unknown[]) => unknown>(),
}));

vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", async (importOriginal) => {
  const real = await importOriginal<typeof Services>();
  return {
    ...real,
    DriveService: new Proxy({}, {
      get: (_target, name: string) => {
        if (name === "CheckLicense") return backend.check;
        if (name === "ActivateLicense") return backend.activate;
        if (name === "SyncLicenseToCloud") return backend.sync;
        return (...args: unknown[]) => Promise.resolve(backend.answers.get(name)?.(...args) ?? null);
      },
    }),
  };
});

import SettingsView from "./components/SettingsView.vue";
import {
  accountLicenses, accounts, checkLicense, drive, identityChecks, loadAccounts,
  pendingLicenseCode, removeAccount, settingsFocus, ui,
} from "./store";
import { applyLanguage, t, type Locale } from "./i18n";

function deferred<T>() {
  return (Promise as PromiseConstructor & {
    withResolvers<T>(): { promise: Promise<T>; resolve: (value: T) => void; reject: (reason?: unknown) => void };
  }).withResolvers<T>();
}

async function settle() {
  for (let i = 0; i < 200; i++) await Promise.resolve();
  await nextTick();
}

function status(id = backend.current): DriveStatus {
  return {
    accountId: id, configured: true, licenseConfigured: true, account: `${id}@example.test`, clientId: "", deviceId: id,
    userId: `user-${id}`, apiBaseUrl: "", tokenExpiry: "", configDir: "", needsPassword: false,
  };
}

function account(id: string): Account {
  return {
    id, login: `${id}@example.test`, label: id === "a" ? "Alpha" : "Beta", nickname: "", avatar: "",
    current: id === backend.current, needsPassword: false, usedAt: "", aiConsent: false, aiContentConsent: false,
  };
}

function license(id: string, active: boolean, over: Partial<LicenseStatus> = {}): LicenseStatus {
  return {
    accountId: id,
    userId: `user-${id}`,
    active,
    source: active ? "cloud" : "",
    licenseId: active ? "lic_0123456789abcdef01234567" : "",
    tier: active ? "pro" : "",
    features: active ? ["custom", "sync"] : [],
    issuedAt: active ? "2026-12-17T00:00:00Z" : "",
    expiresAt: active ? "2027-12-17T00:00:00Z" : "",
    verifiedMode: active ? "online" : "",
    cloudSaved: active,
    cloudError: "",
    deviceCount: active ? 1 : 0,
    maxDevices: active ? 5 : 0,
    ...over,
  };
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

function button(container: HTMLElement, text: string) {
  const found = Array.from(container.querySelectorAll<HTMLButtonElement>("button"))
    .find((element) => element.textContent?.trim() === text);
  expect(found, `button ${text}`).toBeDefined();
  return found!;
}

beforeEach(() => {
  backend.current = "b";
  backend.list = [account("a"), account("b")];
  backend.check.mockReset();
  backend.activate.mockReset();
  backend.sync.mockReset();
  backend.answers = new Map<string, (...args: unknown[]) => unknown>([
    ["Status", () => status()],
    ["Accounts", () => backend.list],
    ["SwitchAccount", (id: unknown) => { backend.current = String(id); return status(backend.current); }],
    ["RemoveAccount", (id: unknown) => {
      backend.list = backend.list.filter((item) => item.id !== id);
      if (backend.current === id) backend.current = backend.list[0]?.id ?? "";
      return status();
    }],
  ]);
  accounts.list = [account("a"), account("b")];
  accounts.dialog = null;
  accounts.switching = "";
  drive.status = status();
  pendingLicenseCode.value = "";
  for (const key of Object.keys(accountLicenses)) delete accountLicenses[key];
  for (const key of Object.keys(identityChecks)) delete identityChecks[key];
  ui.route = "settings";
  applyLanguage("zh-Hans", "zh-Hans");
});

afterEach(() => {
  app?.unmount();
  host?.remove();
  app = undefined;
});

describe("AI extension settings navigation", () => {
  it("opens the appropriate panel and supports keyboard tab navigation", async () => {
    backend.answers.set("AIInspectSkills", () => ({ path: "", skills: [], problems: [] }));
    backend.answers.set("AIMCPServers", () => []);
    await applyLanguage("en", "en");
    await mount(false);
    button(host, t("AI 扩展")).click();
    await settle();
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

describe("account PKP license in Settings", () => {
  it("hides license controls when this build has no verification key", async () => {
    backend.answers.set("Status", () => ({ ...status(), licenseConfigured: false }));
    drive.status = { ...status(), licenseConfigured: false };
    await mount();
    expect(row("a").textContent).not.toContain(t("PKP 许可证"));
    expect(row("b").querySelector(".license-panel")).toBeNull();
  });

  it.each(["config", "refused", "service", "offline", "drive"])("does not blame the cloud file for %s failures", async (pkpState) => {
    backend.list[0].pkpState = pkpState;
    backend.list[1].pkpState = "invalid";
    accounts.list = backend.list;
    await mount();
    const msg = row("a").querySelector(".pkp-state")!.textContent;
    expect(msg).toContain(pkpState === "config" ? "PKP_IDENTITY_API" : "自动重试");
    if (pkpState === "drive") expect(msg).toContain("PikPak 云盘请求失败");
    expect(msg).not.toContain("identity.json");
    expect(row("b").querySelector(".pkp-state")!.textContent).toContain("identity.json");
  });
  it("distinguishes a directory conflict from a damaged credential", async () => {
    backend.list[0].pkpState = "conflict";
    accounts.list = backend.list;
    await mount();
    const msg = row("a").querySelector(".pkp-state")!.textContent;
    expect(msg).toContain("/.pkp");
    expect(msg).toContain("冲突");
    expect(msg).not.toContain("identity.json");
  });
  it("rechecks only the affected signed-in account and follows its actual identity state", async () => {
    const gate = deferred<void>();
    const recheck = vi.fn().mockReturnValueOnce(gate.promise);
    backend.answers.set("RecheckPKPIdentity", recheck);
    backend.list[0].pkpState = "conflict";
    backend.list[1].pkpState = "invalid";
    accounts.list = backend.list;
    drive.status!.licenseConfigured = false;
    await mount();
    const trigger = button(row("a"), "重新检查身份");
    expect(trigger.getAttribute("aria-label")).toContain("Alpha");
    trigger.click(); trigger.click(); await settle();
    expect(recheck).toHaveBeenCalledExactlyOnceWith("a");
    expect(trigger.disabled).toBe(true);
    expect(button(row("b"), "重新检查身份").disabled).toBe(false);
    backend.list = [{ ...backend.list[0], pkpState: "pending" }, { ...backend.list[1], needsPassword: true }];
    gate.resolve(); await settle();
    expect(row("a").textContent).toContain("PKP 登录中");
    expect(host.textContent).not.toContain("重新检查身份");
    backend.list = [{ ...backend.list[0], pkpState: "ready", pkpId: "id-01234567" }, backend.list[1]];
    await loadAccounts(); await settle();
    expect(row("a").textContent).toContain("PKP 已登录 · 01234567");
    expect(drive.status?.accountId).toBe("b");
  });
  it("offers retry on rejection and drops stale recheck errors after a session ends", async () => {
    const gate = deferred<void>();
    const recheck = vi.fn().mockRejectedValueOnce(new Error("检查失败")).mockReturnValueOnce(gate.promise);
    backend.answers.set("RecheckPKPIdentity", recheck);
    backend.list[1].pkpState = "invalid";
    accounts.list = backend.list;
    await mount();
    expect(row("a").textContent).not.toContain("重新检查身份");
    button(row("b"), "重新检查身份").click(); await settle();
    expect(row("b").querySelector('[role="alert"]')?.textContent).toContain("检查失败");
    button(row("b"), "重新检查身份").click(); await settle();
    expect(row("b").querySelector('[role="alert"]')).toBeNull();
    backend.list = [backend.list[0], { ...backend.list[1], needsPassword: true }];
    await loadAccounts(); await settle();
    backend.list = [backend.list[0], { ...backend.list[1], needsPassword: false }];
    await loadAccounts(); await settle();
    gate.reject(new Error("旧会话")); await settle();
    expect(row("b").textContent).not.toContain("旧会话");
    expect(button(row("b"), "重新检查身份").disabled).toBe(false);
  });
  it("does not check licenses automatically on mount", async () => {
    await mount();
    expect(backend.check).not.toHaveBeenCalled();
    expect(backend.activate).not.toHaveBeenCalled();
  });

  it("checks free state and activates with optional cloud roaming", async () => {
    backend.check.mockResolvedValueOnce(license("a", false));
    backend.activate.mockResolvedValueOnce(license("a", true, { source: "cloud", cloudSaved: true, verifiedMode: "online" }));

    await mount();
    button(row("a"), t("PKP 许可证")).click();
    await settle();

    expect(backend.check).toHaveBeenCalledWith("a");
    expect(row("a").textContent).toContain(t("未激活（免费版）"));

    const input = row("a").querySelector<HTMLInputElement>(".license-input")!;
    input.value = "PKP-ABCD-1234";
    input.dispatchEvent(new Event("input"));
    await settle();

    button(row("a"), t("激活许可证")).click();
    await settle();

    expect(backend.activate).toHaveBeenCalledWith("a", "PKP-ABCD-1234", true);
    expect(row("a").textContent).toContain(t("已激活（{tier}）", { tier: "pro" }));
    expect(row("a").textContent).toContain(t("在线验证"));
    expect(row("a").textContent).toContain(t("已启用云端漫游"));
  });

  it("supports activating locally without saving /.pkp/license.json and syncing later", async () => {
    backend.check.mockResolvedValueOnce(license("a", false));
    backend.activate.mockResolvedValueOnce(license("a", true, {
      source: "local",
      cloudSaved: false,
      cloudError: "云端 PKP 许可证尚未确认完成，请稍后重新检查",
      verifiedMode: "online",
    }));
    backend.sync.mockResolvedValueOnce(license("a", true, { source: "cloud", cloudSaved: true, cloudError: "" }));

    await mount();
    button(row("a"), t("PKP 许可证")).click();
    await settle();

    const checkbox = row("a").querySelector<HTMLInputElement>(".license-roam input[type='checkbox']")!;
    checkbox.checked = false;
    checkbox.dispatchEvent(new Event("change"));

    const input = row("a").querySelector<HTMLInputElement>(".license-input")!;
    input.value = "PKP-LOCAL-9999";
    input.dispatchEvent(new Event("input"));
    await settle();

    button(row("a"), t("激活许可证")).click();
    await settle();

    expect(backend.activate).toHaveBeenCalledWith("a", "PKP-LOCAL-9999", false);
    expect(row("a").textContent).toContain(t("仅本机保存"));
    expect(row("a").querySelector('[role="alert"]')?.textContent).toContain("尚未确认完成");

    button(row("a"), t("同步到云盘")).click();
    await settle();
    expect(backend.sync).toHaveBeenCalledWith("a");
    expect(row("a").textContent).toContain(t("已启用云端漫游"));
  });

  it("keeps activation after a canceled upload and clears each warning when its save succeeds", async () => {
    backend.check.mockResolvedValueOnce(license("a", false)).mockResolvedValueOnce(license("a", true));
    backend.activate.mockResolvedValueOnce(license("a", true, {
      source: "local", cloudSaved: false, cloudError: "请求已取消", localSaveFailed: true,
    }));
    backend.sync.mockResolvedValueOnce(license("a", true, { localSaveFailed: true }));
    await mount();
    await checkLicense("a");
    await settle();
    const panel = row("a");
    const input = panel.querySelector<HTMLInputElement>(".license-input")!;
    input.value = "PKP-ONCE-1234";
    input.dispatchEvent(new Event("input"));
    await settle();
    button(panel, "激活许可证").click();
    await settle();
    expect(panel.textContent).toContain("已激活");
    expect(panel.querySelector(".license-input")).toBeNull();
    expect(panel.textContent).toContain("云端漫游：请求已取消");
    expect(panel.textContent).toContain("未能在本机保存");
    button(panel, "同步到云盘").click();
    await settle();
    expect(panel.textContent).toContain("已启用云端漫游");
    expect(panel.textContent).not.toContain("请求已取消");
    expect(panel.textContent).toContain("未能在本机保存");
    button(panel, "刷新状态").click();
    await settle();
    expect(panel.querySelector('[role="alert"]')).toBeNull();
    expect(backend.activate).toHaveBeenCalledTimes(1);
  });

  it("retains verified status on a failed upload but removes it on a subsequent denial", async () => {
    backend.check.mockResolvedValueOnce(license("a", true, { source: "local", cloudSaved: false }));
    backend.sync.mockResolvedValueOnce(license("a", true, { source: "local", cloudSaved: false, cloudError: "上传未完成" }))
      .mockRejectedValueOnce(new Error("PKP 许可证已被吊销"));
    await mount();
    await checkLicense("a");
    await settle();
    button(row("a"), "同步到云盘").click();
    await settle();
    expect(row("a").textContent).toContain("上传未完成");
    expect(row("a").textContent).toContain("已激活");
    button(row("a"), "同步到云盘").click();
    await settle();
    expect(row("a").textContent).toContain("已被吊销");
    expect(row("a").textContent).not.toContain("已激活");
    expect(row("a").querySelector(".license-input")).not.toBeNull();
  });

  it("keeps activation form visible on check/activate errors and overwrites input on deeplink", async () => {
    backend.check.mockRejectedValueOnce(new Error("PKP 许可证已过期"));
    await mount();
    button(row("b"), t("PKP 许可证")).click();
    await settle();

    // Even when CheckLicense rejects (e.g. expired cloud license), the activation form remains accessible.
    expect(row("b").querySelector('[role="alert"]')?.textContent).toContain("PKP 许可证已过期");
    const input = row("b").querySelector<HTMLInputElement>(".license-input")!;
    expect(input).not.toBeNull();

    // Typing a typo and failing ActivateLicense keeps the form and alert visible for immediate retry.
    input.value = "PKP-TYPO-0000";
    input.dispatchEvent(new Event("input"));
    await settle();
    backend.activate.mockRejectedValueOnce(new Error("激活码无效"));
    button(row("b"), t("激活许可证")).click();
    await settle();

    expect(row("b").querySelector('[role="alert"]')?.textContent).toContain("激活码无效");
    expect(row("b").querySelector<HTMLInputElement>(".license-input")?.value).toBe("PKP-TYPO-0000");

    // Incoming pkp://activate deeplink overwrites the old typo text and consumes pendingLicenseCode.
    pendingLicenseCode.value = "PKP-DEEPLINK-8888";
    await settle();
    expect(row("b").querySelector<HTMLInputElement>(".license-input")?.value).toBe("PKP-DEEPLINK-8888");
    expect(pendingLicenseCode.value).toBe("");
  });

  it("surfaces errors with retry and fences removed accounts", async () => {
    const pending = deferred<LicenseStatus>();
    backend.check.mockReturnValueOnce(pending.promise);
    const run = checkLicense("a");
    await Promise.resolve();
    expect(accountLicenses.a?.pending).toBe("check");

    await removeAccount("a");
    pending.resolve(license("a", true));
    await run;
    expect(accountLicenses.a).toBeUndefined();

    backend.check.mockRejectedValueOnce(new Error("云端或本地 PKP 许可证无效，签名校验未通过"));
    await checkLicense("b");
    expect(accountLicenses.b?.error).toContain("签名校验未通过");

    backend.list = [account("b")];
    await loadAccounts();
    expect(accountLicenses.b).toBeDefined();
  });

  it.each<Locale>(["zh-Hans", "zh-Hant", "en", "ja", "ko"])("renders localized license controls in %s", async (locale) => {
    await applyLanguage(locale, locale);
    backend.check.mockResolvedValueOnce(license("a", false));
    await mount();

    const trigger = button(row("a"), t("PKP 许可证"));
    expect(trigger.getAttribute("aria-label")).toBe(t("「{account}」的 PKP 许可证", { account: "Alpha" }));
    trigger.click();
    await settle();

    const panel = row("a").querySelector(".license-panel")!;
    expect(panel.textContent).toContain(t("未激活（免费版）"));
    expect(panel.textContent).toContain(t("激活许可证"));
  });
});
