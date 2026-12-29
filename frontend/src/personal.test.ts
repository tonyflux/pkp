import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createApp, h, nextTick, ref, type App } from "vue";
import type * as Services from "../bindings/github.com/tonyflux/pkp/internal/services";

const api = vi.hoisted(() => ({
  PersonalState: vi.fn(), SetPersonalLogin: vi.fn(), ResumePersonalLogin: vi.fn(),
  BackupPreferences: vi.fn(), RestorePreferences: vi.fn(),
}));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", async (original) => ({
  ...await original<typeof Services>(),
  DriveService: new Proxy(api, {
    get: (target, key) => Reflect.get(target, key) ?? (async () => null),
  }),
}));

import PersonalSheet from "./components/PersonalSheet.vue";
import SettingsView from "./components/SettingsView.vue";
import { accounts, appLock, drive, player, settingsFocus, ui, workspaceActive } from "./store";
import { applyLanguage, LOCALES } from "./i18n";

const blocked = ref(false);
let app: App;
const status = (accountId = "a", choice = "ask", signedIn = false): Services.PersonalStatus => ({ accountId, choice, signedIn, backedUpAt: "" });
const driveStatus = (accountId: string) => ({ accountId, configured: true, needsPassword: false, identityEndpoint: "https://issuer.example.test/edge/v1/identity" }) as Services.DriveStatus;
async function settle() {
  for (let i = 0; i < 12; i++) await Promise.resolve();
  await nextTick();
}
async function mount() {
  const host = document.createElement("div");
  document.body.append(host);
  app = createApp({ render: () => [ui.route === "settings" ? h(SettingsView) : null, h(PersonalSheet, { blocked: blocked.value })] });
  app.mount(host);
  await settle();
}
function deferred<T>() {
  return (Promise as PromiseConstructor & {
    withResolvers<T>(): { promise: Promise<T>; resolve: (value: T) => void };
  }).withResolvers<T>();
}
function button(text: string) {
  const found = Array.from(document.querySelectorAll("button")).find(b => b.textContent?.trim() === text);
  expect(found, text).toBeDefined();
  return found!;
}
const sheet = () => document.querySelector<HTMLElement>('[aria-labelledby="personal-sheet-title"]');
const settings = () => document.querySelector<HTMLElement>('[aria-labelledby="personal-title"]')!;

beforeEach(() => {
  vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
  api.PersonalState.mockImplementation(async (id: string) => status(id));
  api.SetPersonalLogin.mockImplementation(async (id: string, enabled: boolean) => status(id, enabled ? "on" : "off", enabled));
  accounts.list = ["a", "b"].map(id => ({ id, label: id === "a" ? "Alpha" : "Beta", login: `${id}user@example.test`, avatar: "", nickname: "", needsPassword: false }) as Services.Account);
  drive.status = driveStatus("a");
  appLock.state = { locked: false } as Services.AppLockState;
  workspaceActive.value = true;
  blocked.value = false;
  settingsFocus.tab = "accounts";
  Object.assign(ui, { route: "files", message: "", messageTone: "info", themeMode: "system", layout: "grid" });
});
afterEach(() => {
  app.unmount();
  document.body.replaceChildren();
  vi.restoreAllMocks();
  vi.resetAllMocks();
  applyLanguage("zh-Hans", "zh-Hans");
  localStorage.removeItem("pkp.theme");
  localStorage.removeItem("pkp.layout");
  delete document.documentElement.dataset.theme;
  player.index = -1;
  player.playlist = [];
  accounts.switching = "";
  accounts.list = [];
  drive.status = null;
  appLock.state = null;
});

describe("PKP opt-in", () => {
  it("waits for the visible unlocked workspace, not shortcut playback, higher priority notices or other dialogs", async () => {
    const visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    workspaceActive.value = false;
    await mount();
    workspaceActive.value = true;
    await settle();
    appLock.state!.locked = true;
    visibility.mockReturnValue("visible");
    document.dispatchEvent(new Event("visibilitychange"));
    await settle();
    drive.status!.configured = false;
    appLock.state!.locked = false;
    await settle();
    player.playlist = [{ shortcut: true } as typeof player.playlist[number]];
    player.index = 0;
    drive.status!.configured = true;
    await settle();
    expect(api.PersonalState).not.toHaveBeenCalled();
    blocked.value = true;
    player.index = -1;
    await settle();
    expect(sheet()).toBeNull();
    const other = document.createElement("div");
    other.setAttribute("aria-modal", "true");
    document.body.append(other);
    blocked.value = false;
    await settle();
    expect(sheet()).toBeNull();
    other.remove();
    await settle();
    expect(sheet()?.textContent).toContain("Alpha · au••@example.test");
    expect(document.activeElement).toBe(button("暂不登录"));
    expect(sheet()?.textContent).toContain("冒用");
    expect(sheet()?.textContent).toContain("不会自动同步");
    expect(sheet()?.textContent).toContain("不会删除云盘文件或远端记录");
    expect(sheet()?.textContent).toContain("不会收到原始 PikPak 用户 ID、密码、令牌");
    for (const { value } of LOCALES) {
      applyLanguage(value, value);
      await nextTick();
      for (const token of ["/.pkp/identity.json", "https://issuer.example.test/edge/v1/identity", "24", "/.pkp/login.json", "Cloudflare", "personal.pkpapp.cc", "IP", "30", "/.pkp/preferences-*.json"]) expect(sheet()?.textContent).toContain(token);
      expect(sheet()?.textContent).not.toContain("auser@example.test");
    }
    expect(api.SetPersonalLogin).not.toHaveBeenCalled();
    expect(api.ResumePersonalLogin).not.toHaveBeenCalled();
    expect(api.BackupPreferences).not.toHaveBeenCalled();
    expect(api.RestorePreferences).not.toHaveBeenCalled();
  });

  it.each(["button", "escape", "close", "scrim"])("records %s as off and allows explicit re-opening only", async (method) => {
    await mount();
    if (method === "escape") window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
    else if (method === "close") sheet()!.querySelector<HTMLButtonElement>('[aria-label="关闭"]')!.click();
    else if (method === "scrim") {
      const scrim = sheet()!.parentElement!;
      scrim.dispatchEvent(new MouseEvent("pointerdown", { bubbles: true }));
      scrim.click();
    } else button("暂不登录").click();
    await settle();
    expect(api.SetPersonalLogin).toHaveBeenCalledExactlyOnceWith("a", false);
    expect(sheet()).toBeNull();
    ui.route = "settings";
    await settle();
    expect(sheet()).toBeNull();
    button("登录 PKP").click();
    await settle();
    expect(sheet()?.textContent).toContain("Alpha");
    expect(api.SetPersonalLogin).toHaveBeenCalledOnce();
  });

  it("retains the consent decision on error, allows explicit retry and rejects double submission", async () => {
    api.SetPersonalLogin.mockRejectedValueOnce(new Error("无法登录"));
    await mount();
    const agree = button("同意并登录");
    agree.click();
    agree.click();
    await settle();
    expect(sheet()?.querySelector('[role="alert"]')?.textContent).toBe("无法登录");
    expect(ui.messageTone).not.toBe("success");
    expect(api.SetPersonalLogin).toHaveBeenCalledExactlyOnceWith("a", true);
    button("同意并登录").click();
    await settle();
    expect(sheet()).toBeNull();
    expect(ui.message).toBe("偏好服务已登录");
    expect(api.BackupPreferences).not.toHaveBeenCalled();
    ui.route = "settings";
    await settle();
    button("停用免密登录").click();
    await settle();
    expect(api.SetPersonalLogin).toHaveBeenLastCalledWith("a", false);
    expect(settings().textContent).toContain("未登录");
    expect(drive.status?.configured).toBe(true);
  });

  it("resumes only after opt-in, without looping or recreating credentials, and retries from settings", async () => {
    api.PersonalState.mockResolvedValue(status("a", "on"));
    api.ResumePersonalLogin.mockRejectedValueOnce(new Error("凭据缺失")).mockResolvedValue(status("a", "on", true));
    await mount();
    expect(sheet()).toBeNull();
    ui.route = "settings";
    await settle();
    expect(api.ResumePersonalLogin).toHaveBeenCalledExactlyOnceWith("a");
    expect(api.SetPersonalLogin).not.toHaveBeenCalled();
    expect(settings().textContent).toContain("未登录");
    expect(settings().textContent).toContain("凭据缺失");
    expect(button("停用免密登录").disabled).toBe(false);
    button("重试").click();
    await settle();
    expect(api.ResumePersonalLogin).toHaveBeenCalledTimes(2);
    expect(settings().textContent).toContain("已登录");
    appLock.state!.locked = true;
    appLock.state!.locked = false;
    await settle();
    expect(api.ResumePersonalLogin).toHaveBeenCalledTimes(3);
  });

  it("does not turn a local read failure into consent or a successful sign-in", async () => {
    api.PersonalState.mockRejectedValueOnce(new Error("本机读取失败"));
    await mount();
    expect(sheet()).toBeNull();
    ui.route = "settings";
    await settle();
    expect(settings().textContent).toContain("本机读取失败");
    button("重试").click();
    await settle();
    expect(api.SetPersonalLogin).not.toHaveBeenCalled();
    expect(api.ResumePersonalLogin).not.toHaveBeenCalled();
    button("登录 PKP").click();
    await settle();
    api.SetPersonalLogin.mockResolvedValueOnce(status());
    button("同意并登录").click();
    await settle();
    expect(sheet()?.textContent).toContain("未能登录 PKP");
    expect(ui.messageTone).not.toBe("success");
  });

  it("does not attribute a late login result or toast to the next account", async () => {
    const late = deferred<Services.PersonalStatus>();
    api.SetPersonalLogin.mockReturnValueOnce(late.promise);
    await mount();
    button("同意并登录").click();
    accounts.switching = "b";
    await settle();
    expect(sheet()).toBeNull();
    drive.status = driveStatus("b");
    accounts.switching = "";
    await settle();
    late.resolve(status("a", "on", true));
    await settle();
    expect(sheet()?.textContent).toContain("Beta");
    expect(ui.message).toBe("");
    button("暂不登录").click();
    await settle();
    expect(api.SetPersonalLogin).toHaveBeenLastCalledWith("b", false);
  });
});

describe("manual preference backup", () => {
  beforeEach(() => {
    api.PersonalState.mockImplementation(async (id: string) => status(id, "on", true));
    ui.route = "settings";
  });
  it("stops locally after a failed opt-out write and allows a save retry without login", async () => {
    await mount();
    api.SetPersonalLogin.mockRejectedValueOnce(new Error("未能保存"));
    api.PersonalState.mockResolvedValueOnce({ ...status("a", "off"), disableWarning: "未能保存" });
    button("停用免密登录").click();
    await settle();
    expect(settings().textContent).toContain("未能保存");
    expect(settings().textContent).toContain("未登录");
    button("重试").click();
    await settle();
    expect(api.SetPersonalLogin).toHaveBeenLastCalledWith("a", false);
    expect(settings().textContent).not.toContain("未能保存");
    expect(ui.message).toBe("已停用 PKP 免密登录");
    expect(api.ResumePersonalLogin).not.toHaveBeenCalled();
  });

  it("recovers the unsaved refusal after locking mid-logout, without attributing it to another account", async () => {
    await mount();
    const late = deferred<Services.PersonalStatus>();
    api.SetPersonalLogin.mockReturnValueOnce(late.promise);
    api.PersonalState.mockImplementation(async (id: string) => id === "a" ? { ...status(id, "off"), disableWarning: "停用未保存" } : status(id, "off"));
    button("停用免密登录").click();
    appLock.state!.locked = true;
    late.resolve(status("a", "off"));
    await settle();
    appLock.state!.locked = false;
    await settle();
    expect(settings().textContent).toContain("停用未保存");
    drive.status = driveStatus("b");
    await settle();
    expect(settings().textContent).not.toContain("重试");
    drive.status = driveStatus("a");
    await settle();
    button("重试").click();
    await settle();
    expect(settings().textContent).not.toContain("停用未保存");
    expect(api.SetPersonalLogin).toHaveBeenLastCalledWith("a", false);
    expect(api.ResumePersonalLogin).not.toHaveBeenCalled();
  });

  it("refreshes preferences once on live reauthentication, not each profile refresh", async () => {
    await mount();
    const late = deferred<Services.PersonalPreferences>();
    api.RestorePreferences.mockReturnValueOnce(late.promise);
    button("恢复最新备份").click();
    await nextTick();
    button("恢复并覆盖").click();
    api.PersonalState.mockResolvedValueOnce(status("a", "on"));
    api.ResumePersonalLogin.mockResolvedValueOnce({ ...status("a", "on", true), backedUpAt: "2026-12-28T09:00:00Z" });
    drive.status = { ...driveStatus("a"), sessionGeneration: 2 };
    late.resolve({ theme: "dark", layout: "grid" });
    await settle();
    drive.status = { ...driveStatus("a"), sessionGeneration: 2, tokenExpiry: "2026-12-30T10:00:00Z" };
    await settle();
    expect(api.ResumePersonalLogin).toHaveBeenCalledExactlyOnceWith("a");
    expect(api.PersonalState).toHaveBeenCalledTimes(2);
    expect(settings().textContent).toContain("上次备份");
    expect(ui.themeMode).toBe("system");
  });

  it("expires the displayed session and dismisses pending restore without polling", async () => {
    vi.useFakeTimers();
    try {
      api.PersonalState.mockResolvedValueOnce({ ...status("a", "on", true), expiresAt: Math.floor(Date.now() / 1000) + 2 });
      await mount();
      button("恢复最新备份").click();
      await settle();
      expect(sheet()).not.toBeNull();
      await vi.advanceTimersByTimeAsync(2000);
      expect(sheet()).toBeNull();
      expect(settings().textContent).toContain("未登录");
      expect(api.PersonalState).toHaveBeenCalledOnce();
      expect(api.ResumePersonalLogin).not.toHaveBeenCalled();
    } finally { vi.useRealTimers(); }
  });

  it("backs up only the unresolved theme mode and file layout, once per click", async () => {
    api.BackupPreferences.mockResolvedValue({ ...status("a", "on", true), backedUpAt: "2026-12-01T10:00:00Z" });
    await mount();
    expect(settings().textContent).toContain("保留旧版本");
    expect(settings().textContent).toContain("仅支持恢复最新一份");
    ui.layout = "list";
    const backup = button("备份偏好");
    backup.click();
    backup.click();
    await settle();
    expect(api.BackupPreferences).toHaveBeenCalledExactlyOnceWith("a", { theme: "system", layout: "list" });
    expect(settings().textContent).toContain("上次备份");
    expect(ui.messageTone).toBe("success");
  });
  it("confirms a device-wide overwrite even with no known backup date and persists both choices", async () => {
    api.RestorePreferences.mockResolvedValue({ theme: "dark", layout: "list" });
    await mount();
    expect(settings().textContent).not.toContain("上次备份");
    button("恢复最新备份").click();
    await settle();
    expect(sheet()?.textContent).toContain("本机所有账号共用的主题模式和文件视图");
    expect(document.activeElement).toBe(button("取消"));
    button("取消").click();
    await settle();
    expect(api.RestorePreferences).not.toHaveBeenCalled();
    expect(api.SetPersonalLogin).not.toHaveBeenCalled();
    button("恢复最新备份").click();
    await settle();
    api.PersonalState.mockResolvedValueOnce({ ...status("a", "on", true), backedUpAt: "2026-12-25T00:00:00Z" });
    button("恢复并覆盖").click();
    await settle();
    expect(api.RestorePreferences).toHaveBeenCalledExactlyOnceWith("a");
    expect(settings().textContent).toContain("上次备份");
    expect(ui).toMatchObject({ themeMode: "dark", layout: "list", messageTone: "success" });
    expect(document.documentElement.dataset.theme).toBe("dark");
    expect(localStorage.getItem("pkp.theme")).toBe("dark");
    expect(localStorage.getItem("pkp.layout")).toBe("list");
  });
  it("shows a failed renewal without silently signing back in or overwriting local choices", async () => {
    api.RestorePreferences.mockRejectedValueOnce(new Error("凭据缺失"));
    await mount();
    api.PersonalState.mockResolvedValueOnce(status("a", "on"));
    button("恢复最新备份").click();
    await settle();
    button("恢复并覆盖").click();
    await settle();
    expect(settings().textContent).toContain("未登录");
    expect(settings().textContent).toContain("凭据缺失");
    expect(ui).toMatchObject({ themeMode: "system", layout: "grid", messageTone: "error" });
    expect(api.ResumePersonalLogin).not.toHaveBeenCalled();
    expect(api.SetPersonalLogin).not.toHaveBeenCalled();
    expect(button("停用免密登录").disabled).toBe(false);
  });
  it("validates both settings before applying either one", async () => {
    api.RestorePreferences.mockResolvedValueOnce({ theme: "dark", layout: "unknown" });
    await mount();
    button("恢复最新备份").click();
    await settle();
    button("恢复并覆盖").click();
    await settle();
    expect(ui).toMatchObject({ themeMode: "system", layout: "grid", messageTone: "error" });
    expect(localStorage.getItem("pkp.theme")).toBeNull();
    expect(settings().textContent).toContain("备份格式无效");
  });
  it("reports failed local persistence without skipping application of the second preference", async () => {
    api.RestorePreferences.mockResolvedValue({ theme: "light", layout: "list" });
    await mount();
    button("恢复最新备份").click();
    await settle();
    vi.spyOn(Storage.prototype, "setItem").mockImplementationOnce(() => { throw new DOMException("full"); });
    button("恢复并覆盖").click();
    await settle();
    expect(ui).toMatchObject({ themeMode: "light", layout: "list", messageTone: "error" });
    expect(localStorage.getItem("pkp.layout")).toBe("list");
    expect(settings().textContent).toContain("重启后可能丢失");
  });
  it.each(["switch", "lock", "sign-out"])("drops a restore that finishes after %s", async method => {
    const late = deferred<Services.PersonalPreferences>();
    api.RestorePreferences.mockReturnValueOnce(late.promise);
    await mount();
    button("恢复最新备份").click();
    await settle();
    button("恢复并覆盖").click();
    if (method === "switch") drive.status = driveStatus("b");
    else if (method === "lock") appLock.state!.locked = true;
    else drive.status!.configured = false;
    await settle();
    if (method === "lock") appLock.state!.locked = false;
    else drive.status = driveStatus("a");
    late.resolve({ theme: "dark", layout: "list" });
    await settle();
    expect(ui).toMatchObject({ themeMode: "system", layout: "grid", message: "" });
    expect(localStorage.getItem("pkp.theme")).toBeNull();
    expect(button("恢复最新备份").disabled).toBe(false);
  });
});
