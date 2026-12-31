import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createApp, h, nextTick, ref, type App } from "vue";
import type * as Services from "../bindings/github.com/tonyflux/pkp/internal/services";

const api = vi.hoisted(() => ({
  PersonalState: vi.fn(), SetPersonalLogin: vi.fn(), ResumePersonalLogin: vi.fn(),
  BackupPreferences: vi.fn(), RestorePreferences: vi.fn(),
  SetPersonalRoaming: vi.fn(), SyncPersonal: vi.fn(), RecoverPersonal: vi.fn(), SyncPlaybackHistory: vi.fn(), RecordPersonalChanges: vi.fn(),
  PlayShortcut: vi.fn(), PlaybackPosition: vi.fn(), ShortcutPlaylist: vi.fn(),
  SwitchAccount: vi.fn(),
}));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", async (original) => ({
  ...await original<typeof Services>(),
  PlayerService: { OpenWindow: async () => 1 },
  DriveService: new Proxy(api, {
    get: (target, key) => Reflect.get(target, key) ?? (async () => null),
  }),
}));

import PersonalSheet from "./components/PersonalSheet.vue";
import { usePersonalLogin } from "./personal";
import { roamingEditKey } from "./preferences";
import { syncPersonalNow } from "./roaming";
import SettingsView from "./components/SettingsView.vue";
import { accounts, appLock, clearPlayHistory, drive, play, playbackRoaming, player, settingsFocus, setContentOpacity, switchAccount, ui, workspaceActive } from "./store";
import { applyLanguage, LOCALES } from "./i18n";
import { rememberSpeed, resumePolicy, savedSpeed, setRememberSpeed, setResumePolicy } from "./playbackprefs";
import { seekInterval, setSeekInterval } from "./seek";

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
  app = createApp({ setup: usePersonalLogin, render: () => [ui.route === "settings" ? h(SettingsView) : null, h(PersonalSheet, { blocked: blocked.value })] });
  app.mount(host);
  await settle();
}
function deferred<T>() {
  return (Promise as PromiseConstructor & {
    withResolvers<T>(): { promise: Promise<T>; resolve: (value: T) => void; reject: (reason: unknown) => void };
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
  api.SwitchAccount.mockImplementation(async (id: string) => driveStatus(id));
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
  localStorage.removeItem("pkp.roamingClock");
  playbackRoaming.clear();
  for (const id of ["a", "b"]) localStorage.removeItem(roamingEditKey(id));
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
    expect(sheet()?.textContent).toContain("自动同步界面和播放器偏好");
    expect(sheet()?.textContent).toContain("清除记录也会同步");
    expect(sheet()?.textContent).toContain("不会删除云盘文件或远端记录");
    expect(sheet()?.textContent).toContain("不会收到原始 PikPak 用户 ID、密码、令牌");
    for (const { value } of LOCALES) {
      await applyLanguage(value, value);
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

  it.each(["凭据缺失", "PikPak 云盘请求失败"])("retries %s from settings without automatically recreating credentials", async (message) => {
    api.PersonalState.mockResolvedValue(status("a", "on"));
    api.ResumePersonalLogin.mockRejectedValueOnce(new Error(message)).mockResolvedValue(status("a", "on", true));
    await mount();
    expect(sheet()).toBeNull();
    ui.route = "settings";
    await settle();
    expect(api.ResumePersonalLogin).toHaveBeenCalledExactlyOnceWith("a");
    expect(api.SetPersonalLogin).not.toHaveBeenCalled();
    expect(settings().textContent).toContain("未登录");
    expect(settings().textContent).toContain(message);
    expect(settings().textContent).not.toContain("创建新身份");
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

describe("automatic personal sync", () => {
  const linked = { ...status("a", "on", true), roaming: true };
  const syncToggle = () => document.querySelector<HTMLButtonElement>('[role="switch"][aria-label="自动同步偏好与播放历史"]')!;
  beforeEach(() => {
    vi.useFakeTimers();
    ui.route = "settings";
    api.RecordPersonalChanges.mockResolvedValue(undefined);
    api.PersonalState.mockImplementation(async (id: string) => id === "a" ? { ...linked } : status(id, "off"));
    api.SyncPersonal.mockImplementation(async (_: string, preferences: Record<string, string>) => ({ status: { ...linked }, preferences }));
  });
  afterEach(() => {
    appLock.state = null;
    vi.useRealTimers();
    player.owner = "";
    player.presentation = "off";
    player.state.paused = false;
    ui.sortAsc = false;
    setContentOpacity(80);
    setRememberSpeed(false, 1);
    setResumePolicy("ask");
    setSeekInterval(15);
  });
  it("requires a second approval for old logins and doesn't opt out of sign-in when cancelling", async () => {
    api.PersonalState.mockResolvedValueOnce(status("a", "on", true));
    api.SetPersonalRoaming.mockImplementation(async (id: string, on: boolean) => ({ ...status(id, "on", true), roaming: on }));
    await mount();
    await vi.advanceTimersByTimeAsync(300_000);
    expect(api.SyncPersonal).not.toHaveBeenCalled();
    syncToggle().click(); await settle();
    expect(sheet()?.textContent).toContain("文件名、文件 ID");
    button("取消").click(); await settle();
    expect(api.SetPersonalLogin).not.toHaveBeenCalled();
    expect(api.SetPersonalRoaming).not.toHaveBeenCalled();
    syncToggle().click(); await settle();
    button("开启自动同步").click(); await settle();
    await vi.advanceTimersByTimeAsync(0);
    expect(api.SyncPersonal).toHaveBeenCalledOnce();
    expect(syncToggle().getAttribute("aria-checked")).toBe("true");
    syncToggle().click(); await settle();
    ui.layout = "list";
    await vi.advanceTimersByTimeAsync(300_000);
    expect(api.RecordPersonalChanges).not.toHaveBeenCalled();
    expect(api.SyncPersonal).toHaveBeenCalledOnce();
    expect(settings().textContent).toContain("偏好服务已登录");
  });
  it("persists an incoming player profile without feedback, protects newer edits, and retries offline", async () => {
    const gate = deferred<Services.PersonalSyncResult>();
    api.SyncPersonal.mockReturnValueOnce(gate.promise).mockRejectedValueOnce(new Error("offline"));
    await mount(); await vi.advanceTimersByTimeAsync(0);
    const before = api.SyncPersonal.mock.calls[0][1];
    expect(before).not.toHaveProperty("wallpaper");
    expect(before).not.toHaveProperty("volume");
    ui.layout = "list";
    gate.resolve({ status: { ...linked }, historyChanged: false, preferences: { ...before, theme: "dark", layout: "grid", speed: "1.5", resume: "auto", seek: "9" } });
    await settle();
    expect(ui).toMatchObject({ layout: "list", themeMode: "dark" });
    expect([rememberSpeed.value, savedSpeed.value, resumePolicy.value, seekInterval.value]).toEqual([true, 1.5, "auto", 9]);
    expect(JSON.parse(localStorage.getItem("pkp.speedPreference")!)).toEqual({ remember: true, speed: 1.5 });
    expect(api.RecordPersonalChanges).toHaveBeenCalledExactlyOnceWith("a", { layout: "list" }, "", { layout: expect.any(Number) });
    await vi.advanceTimersByTimeAsync(2000);
    expect(document.body.textContent).toContain("offline");
    window.dispatchEvent(new Event("online")); await vi.advanceTimersByTimeAsync(0);
    expect(api.SyncPersonal).toHaveBeenCalledTimes(3);
    expect(document.body.textContent).not.toContain("offline");
    expect(api.SyncPersonal.mock.calls[2][1]).toMatchObject({ layout: "list", theme: "dark", speed: "1.5", resume: "auto", seek: "9" });
  });
  it("refreshes a failed automatic login locally, preserves the cause and waits for backoff", async () => {
    api.PersonalState.mockResolvedValueOnce({ ...linked }).mockResolvedValue({ ...linked, signedIn: false });
    api.SyncPersonal.mockRejectedValueOnce(new Error("凭据冲突"));
    await mount();
    expect(settings().textContent).toContain("偏好服务已登录");
    await vi.advanceTimersByTimeAsync(14_999);
    expect(settings().textContent).toContain("偏好服务未登录");
    expect(settings().textContent).not.toContain("备份偏好");
    expect(document.body.textContent).toContain("凭据冲突");
    expect(api.SyncPersonal).toHaveBeenCalledOnce();
    expect(api.ResumePersonalLogin).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    expect(settings().textContent).toContain("偏好服务已登录");
    expect(document.body.textContent).not.toContain("凭据冲突");
  });
  it("keeps the original manual sync error if the local refresh fails", async () => {
    await mount(); await vi.advanceTimersByTimeAsync(0);
    api.RecoverPersonal.mockRejectedValueOnce(new Error("无法同步"));
    api.PersonalState.mockRejectedValueOnce(new Error("无法读取"));
    button("立即同步").click(); await settle();
    expect(document.body.textContent).toContain("无法同步");
    expect(document.body.textContent).not.toContain("无法读取");
    expect(settings().textContent).toContain("偏好服务已登录");
    expect(button("立即同步").disabled).toBe(false);
  });
  it("does not apply a late local refresh to a new session of the same account", async () => {
    const old = deferred<Services.PersonalStatus>();
    api.PersonalState.mockResolvedValueOnce({ ...linked }).mockReturnValueOnce(old.promise);
    api.SyncPersonal.mockRejectedValueOnce(new Error("旧会话失效"));
    await mount(); await vi.advanceTimersByTimeAsync(0);
    expect(api.PersonalState).toHaveBeenCalledTimes(2);
    drive.status = { ...driveStatus("a"), sessionGeneration: 2 };
    await settle();
    old.resolve({ ...linked, signedIn: false });
    await settle();
    expect(settings().textContent).toContain("偏好服务已登录");
    expect(document.body.textContent).not.toContain("旧会话失效");
  });
  it("refreshes the current account after a history-only failure and dismisses stale restore consent", async () => {
    await mount(); await vi.advanceTimersByTimeAsync(0);
    button("恢复最新备份").click(); await settle();
    expect(sheet()).not.toBeNull();
    api.SyncPlaybackHistory.mockRejectedValueOnce(new Error("播放记录同步失败"));
    api.PersonalState.mockResolvedValueOnce({ ...linked, signedIn: false });
    await clearPlayHistory();
    await vi.advanceTimersByTimeAsync(500);
    expect(api.SyncPlaybackHistory).toHaveBeenCalledExactlyOnceWith("a");
    expect(sheet()).toBeNull();
    expect(settings().textContent).toContain("偏好服务未登录");
    expect(document.body.textContent).toContain("播放记录同步失败");
    expect(api.ResumePersonalLogin).not.toHaveBeenCalled();
  });
  it("keeps the final local choice even after returning to the pre-sync value", async () => {
    const gate = deferred<Services.PersonalSyncResult>();
    api.SyncPersonal.mockReturnValueOnce(gate.promise);
    await mount(); await vi.advanceTimersByTimeAsync(0);
    const before = api.SyncPersonal.mock.calls[0][1];
    ui.layout = "list";
    ui.layout = "grid";
    gate.resolve({ status: { ...linked }, historyChanged: false, preferences: { ...before, layout: "list" } });
    await settle();
    expect(ui.layout).toBe("grid");
    expect(api.RecordPersonalChanges).toHaveBeenLastCalledWith("a", { layout: "grid" }, "", { layout: expect.any(Number) });
  });
  it("syncs a cold shortcut's player preferences without mounting the workspace or asking for consent", async () => {
    workspaceActive.value = false;
    accounts.list[0].roaming = true;
    ui.route = "files";
    vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    api.PlaybackPosition.mockResolvedValue({ available: true, position: 32, duration: 210, playedAt: "2026-10-22T08:00:00Z" });
    api.PlayShortcut.mockResolvedValue(1);
    api.ShortcutPlaylist.mockResolvedValue([]);
    api.SyncPersonal.mockImplementationOnce(async (_id, web) => ({ status: { ...linked }, preferences: { ...web, resume: "auto", speed: "1.5", seek: "8" } }));
    await mount();
    expect(api.SyncPersonal).not.toHaveBeenCalled();
    expect(await play({ id: "film", name: "film.mp4", category: "video", account: "a", shortcut: true, parentId: "" } as Parameters<typeof play>[0])).toBe("opened");
    expect(api.PlayShortcut).toHaveBeenCalledWith("a", "film", "", "video", 32, 1.5, false);
    expect(seekInterval.value).toBe(8);
    expect(api.PersonalState).not.toHaveBeenCalled();
    expect(api.SetPersonalLogin).not.toHaveBeenCalled();
    expect(workspaceActive.value).toBe(false);
    setSeekInterval(21);
    setRememberSpeed(true, 2);
    setResumePolicy("start");
    await vi.advanceTimersByTimeAsync(2000);
    expect(api.SyncPersonal.mock.calls[1][1]).toMatchObject({ speed: "2", resume: "start", seek: "21" });
    expect(Object.assign({}, ...api.RecordPersonalChanges.mock.calls.map(args => args[1]))).toEqual({ speed: "2", resume: "start", seek: "21" });
    expect(sheet()).toBeNull();
  });
  it.each(["both", "only profile", "only history", "profile offline", "history offline"])("independently checks the workspace and shortcut owner: %s", async kind => {
    workspaceActive.value = false;
    accounts.list[0].roaming = kind !== "only history";
    accounts.list[1].roaming = kind !== "only profile";
    ui.route = "files";
    vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    api.PlaybackPosition.mockResolvedValue({ available: true, position: 32, duration: 210, playedAt: "2026-10-22T08:00:00Z" });
    api.PlayShortcut.mockResolvedValue(2);
    api.ShortcutPlaylist.mockResolvedValue([]);
    api.SyncPersonal.mockImplementation(async (_id, web) => {
      if (kind === "profile offline") throw new Error("offline");
      return { status: { ...linked }, preferences: { ...web, speed: "1.5" } };
    });
    if (kind === "history offline") api.SyncPlaybackHistory.mockRejectedValue(new Error("offline"));
    else api.SyncPlaybackHistory.mockResolvedValue({ historyChanged: false });
    await mount();
    const outcome = await play({ id: "film", name: "film.mp4", category: "video", account: "b", shortcut: true, parentId: "" } as Parameters<typeof play>[0]);
    expect(outcome).toBe("opened");
    expect(api.SyncPersonal.mock.calls.map(call => call[0])).toEqual(kind === "only history" ? [] : ["a"]);
    expect(api.SyncPlaybackHistory.mock.calls).toEqual(kind === "only profile" ? [] : [["b"]]);
    expect(api.PlayShortcut).toHaveBeenCalledWith("b", "film", "", "video", 32, kind === "only history" || kind === "profile offline" ? 1 : 1.5, kind === "history offline");
    expect(workspaceActive.value).toBe(false);
    expect(api.PersonalState).not.toHaveBeenCalled();
  });

  it("gives two stalled shortcut syncs one common deadline", async () => {
    workspaceActive.value = false;
    accounts.list.forEach(a => { a.roaming = true; });
    api.SyncPersonal.mockReturnValue(deferred<Services.PersonalSyncResult>().promise);
    api.SyncPlaybackHistory.mockReturnValue(deferred<Services.PlaybackSyncResult>().promise);
    api.PlaybackPosition.mockResolvedValue(null);
    api.PlayShortcut.mockResolvedValue(3);
    api.ShortcutPlaylist.mockResolvedValue([]);
    await mount();
    const opening = play({ id: "song", name: "song.mp3", category: "audio", account: "b", shortcut: true, parentId: "" } as Parameters<typeof play>[0]);
    await vi.advanceTimersByTimeAsync(2499);
    expect(api.SyncPersonal).toHaveBeenCalledOnce();
    expect(api.SyncPlaybackHistory).toHaveBeenCalledExactlyOnceWith("b");
    expect(api.PlayShortcut).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    expect(await opening).toBe("opened");
    expect(api.PlayShortcut).toHaveBeenCalledWith("b", "song", "", "audio", 0, 1, true);
  });

  it("rechecks a recent successful profile sync before opening another device's latest position", async () => {
    let position = 10;
    await mount(); await vi.advanceTimersByTimeAsync(0);
    await vi.advanceTimersByTimeAsync(5000);
    api.SyncPersonal.mockImplementationOnce(async (_, preferences) => {
      position = 45;
      return { status: linked, preferences, historyChanged: true };
    });
    api.PlaybackPosition.mockImplementation(async () => ({ available: true, position, duration: 210, playedAt: "2026-10-22T08:00:00Z" }));
    api.PlayShortcut.mockResolvedValue(4);
    api.ShortcutPlaylist.mockResolvedValue([]);
    await play({ id: "film", name: "film.mp4", category: "video", account: "a", shortcut: true, parentId: "" } as Parameters<typeof play>[0]);
    expect(api.PlayShortcut).toHaveBeenCalledWith("a", "film", "", "video", 45, 1, false);
    expect(api.SyncPlaybackHistory).not.toHaveBeenCalled();
  });

  it("does not trust a recent success after a profile refresh failed", async () => {
    await mount(); await vi.advanceTimersByTimeAsync(0);
    api.SyncPersonal.mockRejectedValue(new Error("offline"));
    api.RecoverPersonal.mockRejectedValue(new Error("offline"));
    syncPersonalNow(); await settle();
    api.PlaybackPosition.mockResolvedValue(null);
    api.PlayShortcut.mockResolvedValue(4);
    api.ShortcutPlaylist.mockResolvedValue([]);
    await play({ id: "film", name: "film.mp4", category: "video", account: "a", shortcut: true, parentId: "" } as Parameters<typeof play>[0]);
    expect(api.RecoverPersonal).toHaveBeenCalledOnce();
    expect(api.SyncPersonal).toHaveBeenCalledTimes(2);
    expect(api.PlayShortcut).toHaveBeenCalledWith("a", "film", "", "video", 0, 1, true);
  });

  it("replays the saved final value in a fresh coordinator without any teardown or in-memory edits", async () => {
    await mount(); await vi.advanceTimersByTimeAsync(0);
    setContentOpacity(33);
    setContentOpacity(81);
    expect(api.RecordPersonalChanges).not.toHaveBeenCalled();
    const staged = localStorage.getItem(roamingEditKey("a"));
    const stored = localStorage.getItem("pkp.contentOpacity");
    expect(staged).toBeTruthy();
    expect(stored).toBe("81");
    app.unmount(); await settle(); document.body.replaceChildren();
    // Recreate precisely the storage present at interruption, before any pagehide handler.
    localStorage.setItem(roamingEditKey("a"), staged!);
    api.RecordPersonalChanges.mockClear();
    api.SyncPersonal.mockClear();
    const ack = deferred<void>();
    api.RecordPersonalChanges.mockReturnValueOnce(ack.promise);
    await mount(); await vi.advanceTimersByTimeAsync(0);
    expect(api.RecordPersonalChanges).toHaveBeenCalledExactlyOnceWith("a", { opacity: stored }, "", JSON.parse(staged!).versions);
    expect(api.SyncPersonal).not.toHaveBeenCalled();
    ack.resolve(); await settle();
    expect(api.SyncPersonal.mock.calls[0][1].opacity).toBe("81");
    expect(localStorage.getItem(roamingEditKey("a"))).toBeNull();
  });

  it("recovers the final drag on restart even if the old WebView never received its receipt", async () => {
    await mount(); await vi.advanceTimersByTimeAsync(0);
    setContentOpacity(32); setContentOpacity(58); setSeekInterval(36);
    expect(api.RecordPersonalChanges).not.toHaveBeenCalled();
    const interrupted = localStorage.getItem(roamingEditKey("a"));
    expect(JSON.parse(interrupted!).changes).toEqual({ opacity: "58", seek: "36" });
    const old = deferred<void>();
    api.RecordPersonalChanges.mockReturnValueOnce(old.promise);
    app.unmount(); document.body.replaceChildren();
    localStorage.setItem(roamingEditKey("b"), JSON.stringify({ layout: "grid" }));
    const recovered = deferred<void>();
    api.RecordPersonalChanges.mockReturnValueOnce(recovered.promise);
    await mount(); await vi.advanceTimersByTimeAsync(0);
    expect(api.RecordPersonalChanges).toHaveBeenLastCalledWith("a", { opacity: "58", seek: "36" }, "", JSON.parse(interrupted!).versions);
    expect(api.SyncPersonal).toHaveBeenCalledOnce();
    setContentOpacity(73);
    old.resolve(); await settle();
    expect(JSON.parse(localStorage.getItem(roamingEditKey("a"))!).changes.opacity).toBe("73");
    recovered.resolve(); await vi.advanceTimersByTimeAsync(2000);
    expect(api.SyncPersonal.mock.calls.at(-1)?.[1]).toMatchObject({ opacity: "73", seek: "36" });
    expect(localStorage.getItem(roamingEditKey("a"))).toBeNull();
    expect(localStorage.getItem(roamingEditKey("b"))).not.toBeNull();
  });

  it("does not clear an identical later edit before the intervening write is superseded", async () => {
    await mount(); await vi.advanceTimersByTimeAsync(0);
    const first = deferred<void>(), last = deferred<void>();
    api.RecordPersonalChanges.mockReturnValueOnce(first.promise).mockResolvedValueOnce(undefined).mockReturnValueOnce(last.promise);
    ui.layout = "list"; ui.layout = "grid"; ui.layout = "list";
    first.resolve(); await settle();
    expect(api.RecordPersonalChanges).toHaveBeenCalledTimes(3);
    expect(JSON.parse(localStorage.getItem(roamingEditKey("a"))!).changes).toEqual({ layout: "list" });
    last.resolve(); await settle();
    expect(localStorage.getItem(roamingEditKey("a"))).toBeNull();
  });

  it("recovers only known edits belonging to the active account after a fresh page load", async () => {
    localStorage.setItem(roamingEditKey("a"), JSON.stringify({ layout: "grid", opacity: "wrong", proxy: "secret" }));
    localStorage.setItem(roamingEditKey("b"), JSON.stringify({ theme: "system" }));
    await mount(); await vi.advanceTimersByTimeAsync(0);
    expect(api.RecordPersonalChanges).toHaveBeenCalledExactlyOnceWith("a", { layout: "grid" }, "", { layout: 1 });
    expect(localStorage.getItem(roamingEditKey("a"))).toBeNull();
    expect(localStorage.getItem(roamingEditKey("b"))).not.toBeNull();
  });

  it("recovers A's failed edit even after B has replaced the shared settings", async () => {
    const profile = (id: string) => ({ ...linked, accountId: id, roamingEpoch: `grant-${id}` });
    api.PersonalState.mockImplementation(async (id: string) => profile(id));
    api.SyncPersonal.mockImplementation(async (id: string, prefs) => ({ status: profile(id), preferences: { ...prefs, opacity: id === "b" ? "60" : "82" } }));
    await mount(); await vi.advanceTimersByTimeAsync(0);
    api.RecordPersonalChanges.mockRejectedValue(new Error("disk full"));
    setContentOpacity(71);
    await vi.advanceTimersByTimeAsync(180);
    const key = roamingEditKey("a");
    const saved = localStorage.getItem(key);
    expect(JSON.parse(saved!)).toMatchObject({ epoch: "grant-a", changes: { opacity: "71" } });
    expect(await switchAccount("b")).toBe(true);
    await vi.advanceTimersByTimeAsync(0);
    expect(ui.contentOpacity).toBe(60);
    expect(api.RecordPersonalChanges.mock.calls.some(([owner]) => owner === "b")).toBe(false);
    expect(localStorage.getItem(key)).toBe(saved);
    api.RecordPersonalChanges.mockClear();
    const ack = deferred<void>();
    api.RecordPersonalChanges.mockReturnValueOnce(ack.promise);
    api.SyncPersonal.mockImplementationOnce(async (_id, prefs) => ({ status: profile("a"), preferences: { ...prefs, opacity: "71" } }));
    expect(await switchAccount("a")).toBe(true);
    await vi.advanceTimersByTimeAsync(0);
    expect(api.RecordPersonalChanges).toHaveBeenCalledExactlyOnceWith("a", { opacity: "71" }, "grant-a", JSON.parse(saved!).versions);
    expect(localStorage.getItem(key)).toBe(saved);
    ack.resolve(); await settle();
    expect(ui.contentOpacity).toBe(71);
    expect(localStorage.getItem(key)).toBeNull();
  });

  it("a receipt from an old page cannot retire an identical edit after a second page started", async () => {
    const old = deferred<void>(), current = deferred<void>();
    api.RecordPersonalChanges.mockReturnValueOnce(old.promise);
    await mount(); await vi.advanceTimersByTimeAsync(0);
    setContentOpacity(61);
    app.unmount(); document.body.replaceChildren();
    api.RecordPersonalChanges.mockReturnValueOnce(current.promise);
    await mount(); await vi.advanceTimersByTimeAsync(0);
    setContentOpacity(62); setContentOpacity(61);
    const staged = localStorage.getItem(roamingEditKey("a"));
    old.resolve(); await settle();
    expect(localStorage.getItem(roamingEditKey("a"))).toBe(staged);
    current.resolve(); await settle();
    expect(JSON.parse(localStorage.getItem(roamingEditKey("a"))!).changes.opacity).toBe("61");
    await vi.advanceTimersByTimeAsync(180);
    expect(localStorage.getItem(roamingEditKey("a"))).toBeNull();
  });

  it("never submits a queued batch from a revoked grant, including after re-enabling", async () => {
    const first = deferred<void>();
    const fresh = { ...linked, roamingEpoch: "fresh" };
    api.PersonalState.mockResolvedValue({ ...linked, roamingEpoch: "old" });
    api.SyncPersonal.mockImplementation(async (_, preferences) => ({ status: { ...linked, roamingEpoch: "old" }, preferences }));
    api.RecordPersonalChanges.mockReturnValueOnce(first.promise);
    api.SetPersonalRoaming.mockImplementation(async (_, on) => on ? fresh : { ...linked, roaming: false });
    await mount(); await vi.advanceTimersByTimeAsync(0);
    ui.layout = "list"; ui.themeMode = "dark";
    expect(api.RecordPersonalChanges).toHaveBeenCalledExactlyOnceWith("a", { layout: "list" }, "old", { layout: expect.any(Number) });
    syncToggle().click(); await settle();
    syncToggle().click(); await settle();
    api.SyncPersonal.mockImplementation(async (_, preferences) => ({ status: fresh, preferences }));
    button("开启自动同步").click(); await settle(); await vi.advanceTimersByTimeAsync(0);
    ui.layout = "grid";
    first.resolve(); await settle();
    expect(api.RecordPersonalChanges.mock.calls).toEqual([["a", { layout: "list" }, "old", { layout: expect.any(Number) }], ["a", { layout: "grid" }, "fresh", { layout: expect.any(Number) }]]);
    expect(localStorage.getItem(roamingEditKey("a"))).toBeNull();
  });

  it("ignores an older grant and validates a current journal independently of shared preferences", async () => {
    const key = roamingEditKey("a");
    const profile = { ...linked, roamingEpoch: "current" };
    api.PersonalState.mockResolvedValue(profile);
    api.SyncPersonal.mockImplementation(async (_, preferences) => ({ status: profile, preferences }));
    localStorage.setItem(key, JSON.stringify({ epoch: "old", version: "1", changes: { layout: "grid" } }));
    await mount(); await vi.advanceTimersByTimeAsync(0);
    expect(api.RecordPersonalChanges).not.toHaveBeenCalled();
    appLock.state!.locked = true;
    localStorage.setItem(key, JSON.stringify({ epoch: "current", version: "2", changes: { layout: "list", theme: "dark", asc: "0", opacity: "101", seek: "00", speed: "3", mode: "invalid", proxy: "private" } }));
    appLock.state!.locked = false; await settle(); await vi.advanceTimersByTimeAsync(0);
    expect(api.RecordPersonalChanges).toHaveBeenCalledExactlyOnceWith("a", { layout: "list", theme: "dark" }, "current", { layout: 1, theme: 1 });
  });
  it("falls back to immediate journaling if a drag cannot be staged locally", async () => {
    await mount(); await vi.advanceTimersByTimeAsync(0);
    const blocked = vi.spyOn(Storage.prototype, "setItem").mockImplementationOnce(() => { throw new DOMException("quota"); });
    setContentOpacity(45);
    expect(api.RecordPersonalChanges).toHaveBeenCalledExactlyOnceWith("a", { opacity: "45" }, "", { opacity: expect.any(Number) });
    blocked.mockRestore();
    await settle();
    expect(localStorage.getItem("pkp.contentOpacity")).toBe("45");
  });

  it("does not replay unsent edits after opt-out and reauthorization", async () => {
    api.SetPersonalRoaming.mockImplementation(async (_: string, on: boolean) => ({ ...linked, roaming: on }));
    await mount(); await vi.advanceTimersByTimeAsync(0);
    api.RecordPersonalChanges.mockRejectedValue(new Error("disabled"));
    setContentOpacity(63);
    syncToggle().click(); await settle();
    expect(localStorage.getItem(roamingEditKey("a"))).toBeNull();
    api.RecordPersonalChanges.mockClear();
    syncToggle().click(); await settle();
    button("开启自动同步").click(); await settle(); await vi.advanceTimersByTimeAsync(0);
    expect(api.RecordPersonalChanges).not.toHaveBeenCalled();
  });

  it("batches continuous changes, flushes on page hide and journals against the departing owner", async () => {
    await mount(); await vi.advanceTimersByTimeAsync(0);
    for (let n = 5; n <= 95; n++) setContentOpacity(n);
    setSeekInterval(42);
    expect(api.RecordPersonalChanges).not.toHaveBeenCalled();
    window.dispatchEvent(new Event("pagehide"));
    await settle();
    expect(api.RecordPersonalChanges).toHaveBeenCalledExactlyOnceWith("a", { opacity: "95", seek: "42" }, "", { opacity: expect.any(Number), seek: expect.any(Number) });
    setContentOpacity(17);
    expect(await switchAccount("b")).toBe(true);
    await vi.advanceTimersByTimeAsync(250);
    expect(api.RecordPersonalChanges).toHaveBeenLastCalledWith("a", { opacity: "17" }, "", { opacity: expect.any(Number) });
    expect(api.RecordPersonalChanges).toHaveBeenCalledTimes(2);
  });
  it("keeps a failed local journal ahead of the cloud and retries only the newest choice", async () => {
    await mount(); await vi.advanceTimersByTimeAsync(0);
    const failed = deferred<void>();
    api.RecordPersonalChanges.mockReturnValueOnce(failed.promise);
    ui.layout = "list";
    ui.layout = "grid";
    failed.reject(new Error("full"));
    await vi.advanceTimersByTimeAsync(2000);
    expect(api.RecordPersonalChanges).toHaveBeenCalledTimes(2);
    expect(api.RecordPersonalChanges).toHaveBeenLastCalledWith("a", { layout: "grid" }, "", { layout: expect.any(Number) });
    api.RecordPersonalChanges.mockRejectedValue(new Error("full"));
    ui.layout = "list";
    await vi.advanceTimersByTimeAsync(2000);
    expect(document.body.textContent).toContain("full");
    expect(api.SyncPersonal).toHaveBeenCalledTimes(2);
    api.RecordPersonalChanges.mockResolvedValue(undefined);
    await vi.advanceTimersByTimeAsync(15_000);
    expect(api.SyncPersonal.mock.calls[2][1].layout).toBe("list");
    expect(document.body.textContent).not.toContain("full");
  });
  it("retries failed local writes even when the in-memory value already matches", async () => {
    api.SyncPersonal.mockImplementation(async (_id, web) => ({ status: { ...linked }, preferences: { ...web, theme: "dark", asc: "true", speed: "2", seek: "63" } }));
    const blocked = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new DOMException("full"); });
    await mount(); await vi.advanceTimersByTimeAsync(0);
    expect(document.body.textContent).toContain("同步未完成");
    expect(document.body.textContent).not.toContain("上次同步：");
    expect(ui.sortAsc).toBe(true);
    expect(seekInterval.value).toBe(63);
    blocked.mockRestore();
    await vi.advanceTimersByTimeAsync(15_000);
    expect(document.body.textContent).toContain("上次同步：");
    expect(localStorage.getItem("pkp.theme")).toBe("dark");
    expect(localStorage.getItem("pkp.sortAsc")).toBe("1");
    expect(localStorage.getItem("pkp.seekInterval")).toBe("63");
    expect(JSON.parse(localStorage.getItem("pkp.speedPreference")!)).toMatchObject({ remember: true, speed: 2 });
    expect(api.RecordPersonalChanges).not.toHaveBeenCalled();
    ui.sortAsc = false; await settle();
    expect(api.RecordPersonalChanges).toHaveBeenCalledExactlyOnceWith("a", { asc: "false" }, "", { asc: expect.any(Number) });
  });
  it("recovers each field at its original time and retires a receipt when removeItem fails", async () => {
    const key = roamingEditKey("a");
    const versions = { layout: 1700000000000000, theme: 1700000000000001 };
    localStorage.setItem(key, JSON.stringify({ epoch: "", version: "old", versions, changes: { layout: "list", theme: "dark", seek: "18" } }));
    const denied = vi.spyOn(Storage.prototype, "removeItem").mockImplementationOnce(() => { throw new DOMException("denied"); });
    await mount(); await vi.advanceTimersByTimeAsync(0);
    expect(api.RecordPersonalChanges).toHaveBeenCalledExactlyOnceWith("a", { layout: "list", theme: "dark" }, "", versions);
    expect(JSON.parse(localStorage.getItem(key)!).changes).toEqual({});
    denied.mockRestore();
    appLock.state!.locked = true; appLock.state!.locked = false;
    await settle(); await vi.advanceTimersByTimeAsync(0);
    expect(api.RecordPersonalChanges).toHaveBeenCalledOnce();
  });

  it("orders a new choice after a previous page's receipt despite clock rollback", async () => {
    const previous = (Date.now() + 60_000) * 1000;
    localStorage.setItem("pkp.roamingClock", String(previous));
    await mount(); await vi.advanceTimersByTimeAsync(0);
    ui.layout = "list";
    await settle();
    const version = api.RecordPersonalChanges.mock.calls[0][3].layout;
    expect(version).toBeGreaterThan(previous);
    expect(localStorage.getItem("pkp.roamingClock")).toBe(String(version));
    expect(localStorage.getItem(roamingEditKey("a"))).toBeNull();
  });

  it("preserves field versions across queued same-tick changes and a local retry", async () => {
    await mount(); await vi.advanceTimersByTimeAsync(0);
    api.RecordPersonalChanges.mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error("offline"));
    ui.layout = "list"; ui.layout = "grid";
    await settle();
    const first = api.RecordPersonalChanges.mock.calls[0][3].layout;
    const last = api.RecordPersonalChanges.mock.calls[1][3].layout;
    expect(last).toBeGreaterThan(first);
    await vi.advanceTimersByTimeAsync(2000);
    expect(api.RecordPersonalChanges.mock.calls[2]).toEqual(["a", {layout: "grid"}, "", {layout: last}]);
  });

  it.each(["pause", "clear", "in-flight"])("hands off %s to the departing owner's history only", async reason => {
    accounts.list[0].roaming = true;
    accounts.keepPlaying = true;
    api.SyncPlaybackHistory.mockResolvedValue({historyChanged: false});
    const active = deferred<Services.PersonalSyncResult>();
    if (reason === "in-flight") api.SyncPersonal.mockReturnValueOnce(active.promise);
    if (reason === "pause") { player.owner = "a"; player.presentation = "bar"; }
    try {
      await mount(); await vi.advanceTimersByTimeAsync(0);
      if (reason === "pause") player.state.paused = true;
      if (reason === "clear") expect(await clearPlayHistory()).toBe(true);
      await nextTick();
      await switchAccount("b");
      if (reason === "in-flight") active.resolve({status: linked, preferences: {}, historyChanged: false});
      await vi.advanceTimersByTimeAsync(2500);
      expect(api.SyncPlaybackHistory).toHaveBeenCalledExactlyOnceWith("a");
      expect(api.SyncPersonal).toHaveBeenCalledOnce();
      expect(drive.status!.accountId).toBe("b");
    } finally { accounts.keepPlaying = false; }
  });

  it("can stop a long manual verification without disabling sync or showing a cancellation stack", async () => {
    await mount(); await vi.advanceTimersByTimeAsync(0);
    const manual = deferred<Services.PersonalSyncResult>();
    const cancel = vi.fn(() => manual.reject(new Error("native cancellation")));
    api.RecoverPersonal.mockReturnValueOnce(Object.assign(manual.promise, { cancel }));
    button("立即同步").click(); await settle();
    const card = document.querySelector('[aria-labelledby="roaming-title"]')!;
    card.querySelector<HTMLButtonElement>(".cloud-config button")!.click(); await settle();
    expect(cancel).toHaveBeenCalledOnce();
    expect(card.textContent).toContain("已取消");
    expect(card.textContent).not.toContain("native cancellation");
    expect(api.PersonalState).toHaveBeenCalledOnce();
    expect(syncToggle().getAttribute("aria-checked")).toBe("true");
    expect(button("立即同步").disabled).toBe(false);
  });

  it("uses the long verification budget only for a manual sync", async () => {
    await mount(); await vi.advanceTimersByTimeAsync(0);
    const manual = deferred<Services.PersonalSyncResult>();
    api.RecoverPersonal.mockReturnValueOnce(manual.promise);
    button("立即同步").click(); await settle();
    expect(document.body.textContent).toContain("正在核对云端记录");
    manual.resolve({ status: linked, preferences: { ...api.SyncPersonal.mock.calls[0][1], layout: "list" }, historyChanged: false });
    await settle();
    expect(ui.layout).toBe("list");
    expect(document.body.textContent).toContain("上次同步：");
    expect(api.SyncPersonal).toHaveBeenCalledOnce();
    expect(api.RecoverPersonal).toHaveBeenCalledOnce();
  });

  it("reduces periodic writes during continuous playback and flushes on pause", async () => {
    player.owner = "a";
    player.state.paused = false;
    await mount(); await vi.advanceTimersByTimeAsync(299_999);
    expect(api.SyncPersonal).toHaveBeenCalledOnce();
    await vi.advanceTimersByTimeAsync(1);
    expect(api.SyncPersonal).toHaveBeenCalledTimes(2);
    player.state.paused = true;
    await vi.advanceTimersByTimeAsync(500);
    expect(api.SyncPersonal).toHaveBeenCalledTimes(3);
  });
  it.each(["switch", "lock", "disable"])("discards a sync finishing after %s", async reason => {
    const gate = deferred<Services.PersonalSyncResult>();
    api.SyncPersonal.mockReturnValue(gate.promise);
    api.SetPersonalRoaming.mockResolvedValue(status("a", "on", true));
    await mount(); await vi.advanceTimersByTimeAsync(0);
    if (reason === "switch") drive.status = driveStatus("b");
    else if (reason === "lock") appLock.state!.locked = true;
    else syncToggle().click();
    gate.resolve({ status: { ...linked }, historyChanged: true, preferences: { ...api.SyncPersonal.mock.calls[0][1], theme: "light", speed: "2" } });
    await settle(); await vi.advanceTimersByTimeAsync(300_000);
    expect(ui.themeMode).toBe("system");
    expect(rememberSpeed.value).toBe(false);
    expect(api.SyncPersonal).toHaveBeenCalledOnce();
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
