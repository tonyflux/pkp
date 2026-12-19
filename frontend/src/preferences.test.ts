import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { PlanCard } from "./agent";

// Keep a shared bridge while resetting the frontend module graph for each window.
const bridge = vi.hoisted(() => {
  const listeners = new Map<string, ((event: { data: unknown }) => void)[]>();
  const pending: { name: string; data: unknown }[] = [];
  const events = {
    On(name: string, listener: (event: { data: unknown }) => void) {
      const handlers = listeners.get(name) ?? [];
      handlers.push(listener);
      listeners.set(name, handlers);
    },
    async Emit(name: string, data: unknown) {
      pending.push({ name, data: JSON.parse(JSON.stringify(data)) });
      return false;
    },
  };
  function deliver() {
    for (const { name, data } of pending.splice(0)) {
      for (const handle of listeners.get(name) ?? []) handle({ data });
    }
  }
  return { listeners, pending, events, deliver };
});
vi.mock("@wailsio/runtime", async (original) => ({ ...await original<object>(), Events: bridge.events }));

const originalURL = location.href;
const root = document.documentElement;
const storageDescriptor = Object.getOwnPropertyDescriptor(window, "localStorage")!;
const plan: PlanCard = {
  id: "plan", kind: "plan", title: "Albums", state: "done", note: "", tool: "organize_media",
  planId: "album", scopeId: "photos", scopePath: "Photos", source: "rules", recordId: "record",
  counts: { changes: 1, kept: 0, trash: 0, conflicts: 0 }, sample: { from: "photo", to: "Albums / photo" },
};

// Each test imports a fresh window after configuring storage; static imports would read it too early.
beforeEach(() => { vi.resetModules(); });
afterEach(() => {
  vi.restoreAllMocks();
  history.replaceState(null, "", originalURL);
  bridge.listeners.clear();
  bridge.pending.length = 0;
  Object.defineProperty(window, "localStorage", storageDescriptor);
  localStorage.clear();
  localStorage.setItem("pkp.language", "zh-Hans");
  root.removeAttribute("lang");
  delete root.dataset.theme;
});

function denied(): never { throw new DOMException("Storage blocked", "SecurityError"); }

it.each(["getter", "methods", "missing"])("initializes window state and applies changes in memory with storage blocked (%s)", async (failure) => {
  if (failure === "methods") {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(denied);
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(denied);
    vi.spyOn(Storage.prototype, "removeItem").mockImplementation(denied);
  } else {
    Object.defineProperty(window, "localStorage", { configurable: true, get: failure === "getter" ? denied : () => undefined });
  }

  const [store, language, playback, seek] = await Promise.all([
    import("./store"), import("./i18n"), import("./playbackprefs"), import("./seek"),
  ]);
  expect(language.i18n.pref).toBe("system");
  expect(store.ui).toMatchObject({ layout: "grid", themeMode: "system", contentOpacity: 80 });
  expect(store.viewer.wrap).toBe(true);
  expect(store.cleanup.sort).toBe("waste");
  expect(playback.resumePolicy.value).toBe("ask");
  expect(playback.rememberSpeed.value).toBe(false);
  expect(seek.seekInterval.value).toBe(15);

  language.applyLanguage("ja", "ja");
  store.setThemeMode("dark");
  store.ui.wallpaper = "custom";
  store.forgetWallpaper();
  store.setTextWrap(false);
  playback.setResumePolicy("auto");
  playback.setRememberSpeed(true, 2);
  playback.recordSpeed(1.25);
  seek.setSeekInterval(7);
  expect(root.lang).toBe("ja-JP");
  expect(root.dataset.theme).toBe("dark");
  expect(store.ui.wallpaper).toBe("");
  expect(store.viewer.wrap).toBe(false);
  expect(playback.resumePolicy.value).toBe("auto");
  expect(playback.savedSpeed.value).toBe(1.25);
  expect(seek.seekInterval.value).toBe(7);
});

// Static imports would share one set of refs and capture the first window's URL.
async function playbackWindow(url: string) {
  history.replaceState(null, "", url);
  vi.resetModules();
  return { ...await import("./playbackprefs"), ...await import("./seek") };
}

it.each(["blocked", "quota"])("shares live and pre-opening playback choices without echoing (%s)", async (failure) => {
  localStorage.setItem("pkp.resumePolicy", "start");
  localStorage.setItem("pkp.seekInterval", "55");
  if (failure === "blocked") vi.spyOn(Storage.prototype, "getItem").mockImplementation(denied);
  const writes = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
    if (failure === "blocked") denied();
    throw new DOMException("Full", "QuotaExceededError");
  });
  const main = await playbackWindow("/");
  main.setResumePolicy("auto");
  main.setRememberSpeed(true, 1.5);
  main.setSeekInterval(9);
  bridge.deliver(); // No player window existed for these events.
  expect(bridge.pending).toHaveLength(0);

  const player = await playbackWindow("/?window=player");
  expect(player.rememberSpeed.value).toBe(false);
  bridge.deliver(); // The new player requests the main window's current values.
  bridge.deliver();
  expect([player.resumePolicy.value, player.rememberSpeed.value, player.savedSpeed.value, player.seekInterval.value]).toEqual(["auto", true, 1.5, 9]);
  expect(bridge.pending).toHaveLength(0);
  expect(writes).toHaveBeenCalledTimes(3);

  player.setResumePolicy("start");
  player.setRememberSpeed(false, 1.5);
  player.setSeekInterval(8);
  expect(main.resumePolicy.value).toBe("auto");
  bridge.deliver();
  expect([main.resumePolicy.value, main.rememberSpeed.value, main.savedSpeed.value, main.seekInterval.value]).toEqual(["start", false, 1, 8]);
  expect(bridge.pending).toHaveLength(0);
  player.setRememberSpeed(true, 1.25);
  player.recordSpeed(2);
  player.setSeekInterval(12);
  player.setSeekInterval(120);
  bridge.pending.reverse(); // A slower earlier emit must not undo the latest choice.
  bridge.deliver();
  expect([main.rememberSpeed.value, main.savedSpeed.value, main.seekInterval.value]).toEqual([true, 2, 120]);
  main.recordSpeed(0.75);
  main.setResumePolicy("ask");
  main.setSeekInterval(13);
  bridge.deliver();
  expect([player.savedSpeed.value, player.resumePolicy.value, player.seekInterval.value]).toEqual([0.75, "ask", 13]);
  expect(bridge.pending).toHaveLength(0);
  expect(writes).toHaveBeenCalledTimes(13);
});

it("ignores malformed playback messages and still accepts valid changes from a storage-restricted peer", async () => {
  const main = await playbackWindow("/");
  main.setResumePolicy("auto");
  main.setRememberSpeed(true, 1.5);
  main.setSeekInterval(6);
  bridge.deliver();
  Object.defineProperty(window, "localStorage", { configurable: true, get: denied });
  const player = await playbackWindow("/?window=player");
  bridge.deliver();
  bridge.deliver();
  expect([player.resumePolicy.value, player.savedSpeed.value, player.seekInterval.value]).toEqual(["auto", 1.5, 6]);
  player.setResumePolicy("start");
  player.setRememberSpeed(false, 1);
  player.setSeekInterval(42);
  const updates = bridge.pending.splice(0);
  for (const { name, data } of updates) {
    bridge.pending.push({ name, data: null }, { name, data: { ...data as object, value: "invalid" } });
  }
  bridge.deliver();
  expect([main.resumePolicy.value, main.rememberSpeed.value, main.savedSpeed.value, main.seekInterval.value]).toEqual(["auto", true, 1.5, 6]);
  bridge.pending.push(...updates);
  bridge.deliver();
  expect([main.resumePolicy.value, main.rememberSpeed.value, main.savedSpeed.value, main.seekInterval.value]).toEqual(["start", false, 1, 42]);
  expect(bridge.pending).toHaveLength(0);
});

it("does not let a delayed startup snapshot overwrite a newer player edit", async () => {
  vi.spyOn(Storage.prototype, "setItem").mockImplementation(denied);
  const clock = vi.spyOn(Date, "now").mockReturnValue(1000);
  const main = await playbackWindow("/");
  main.setResumePolicy("auto");
  main.setResumePolicy("ask");
  bridge.deliver();
  const player = await playbackWindow("/?window=player");
  bridge.deliver();
  clock.mockReturnValue(2000);
  player.setResumePolicy("start");
  bridge.deliver();
  expect([player.resumePolicy.value, main.resumePolicy.value]).toEqual(["start", "start"]);
  expect(bridge.pending).toHaveLength(0);
});

it("restores saved preferences and persists later changes and removals", async () => {
  localStorage.setItem("pkp.wallpaper", "custom");
  localStorage.setItem("pkp.layout", "list");
  const store = await import("./store");
  expect(store.ui).toMatchObject({ wallpaper: "custom", layout: "list" });
  store.setLayout("grid");
  store.forgetWallpaper();
  expect(localStorage.getItem("pkp.layout")).toBe("grid");
  expect(localStorage.getItem("pkp.wallpaper")).toBeNull();
});

it("does not replace unreadable rules or announce success when storage is full", async () => {
  const [store, rules] = await Promise.all([import("./store"), import("./assistantux")]);
  const original = store.saveCardAsOrgRule(plan)!;
  expect(store.ui.messageTone).toBe("success");
  const changed = { ...plan, title: "Edited" };
  const damaged = JSON.stringify([original, { id: "partial" }]);
  localStorage.setItem("pkp.ai.rules", damaged);
  expect(store.saveCardAsOrgRule(changed)).toBeNull();
  expect(store.ui.messageTone).toBe("error");
  expect(localStorage.getItem("pkp.ai.rules")).toBe(damaged);
  localStorage.setItem("pkp.ai.rules", JSON.stringify([original]));
  vi.spyOn(Storage.prototype, "getItem").mockImplementationOnce(denied);
  expect(store.saveCardAsOrgRule(changed)).toBeNull();
  expect(store.ui.messageTone).toBe("error");
  expect(rules.loadOrgRules()).toEqual([original]);

  vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new DOMException("Full", "QuotaExceededError"); });
  store.dismiss();
  expect(store.saveCardAsOrgRule(changed)).toBeNull();
  expect(store.ui.message).not.toBe("");
  expect(store.ui.messageTone).toBe("error");
  expect(() => rules.deleteOrgRule(original.id)).toThrow("Full");
  expect(rules.loadOrgRules()).toEqual([original]);
});
