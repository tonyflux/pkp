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
  function closeWindow(index: number) {
    for (const handlers of listeners.values()) handlers.splice(index, 1);
  }
  return { listeners, pending, events, deliver, closeWindow };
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
  delete root.dataset.pkpPage;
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

  await language.applyLanguage("ja", "ja");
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

// Each role has an independent native document counter.
let mainPage = 0, playerPage = 0;
async function playbackWindow(url: string) {
  history.replaceState(null, "", url);
  root.dataset.pkpPage = String(url === "/" ? ++mainPage : ++playerPage);
  vi.resetModules();
  return { ...await import("./playbackprefs"), ...await import("./seek") };
}

it.each(["getter", "quota"])("shares live and pre-opening playback choices without echoing (%s)", async (failure) => {
  localStorage.setItem("pkp.resumePolicy", "start");
  localStorage.setItem("pkp.seekInterval", "55");
  if (failure === "getter") Object.defineProperty(window, "localStorage", { configurable: true, get: denied });
  const writes = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
    throw new DOMException("Full", "QuotaExceededError");
  });
  const main = await playbackWindow("/");
  main.setResumePolicy("auto");
  main.setRememberSpeed(true, 1.5);
  main.setSeekInterval(9);
  expect(bridge.pending).toHaveLength(1); // Only the startup request until a player exists.
  bridge.deliver();
  expect(bridge.pending).toHaveLength(0);

  const player = await playbackWindow("/?window=player");
  expect(player.rememberSpeed.value).toBe(false);
  bridge.deliver(); // The new player requests the main window's current values.
  bridge.deliver();
  expect([player.resumePolicy.value, player.rememberSpeed.value, player.savedSpeed.value, player.seekInterval.value]).toEqual(["auto", true, 1.5, 9]);
  expect(bridge.pending).toHaveLength(0);
  expect(writes).toHaveBeenCalledTimes(failure === "getter" ? 0 : 3);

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

  // The surviving player kept a mix of its own and the old main's changes.
  player.setSeekInterval(45);
  bridge.deliver();
  bridge.closeWindow(0);
  const rebuilt = await playbackWindow("/");
  bridge.deliver();
  bridge.deliver();
  expect([rebuilt.resumePolicy.value, rebuilt.rememberSpeed.value, rebuilt.savedSpeed.value, rebuilt.seekInterval.value]).toEqual(["ask", true, 0.75, 45]);
  expect(bridge.pending).toHaveLength(0);
  rebuilt.setSeekInterval(2);
  bridge.deliver();
  expect(player.seekInterval.value).toBe(2);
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
    bridge.pending.push({ name, data: null }, { name, data: { ...data as object, value: "invalid" } },
      { name, data: { ...data as object, revision: 1.5 } });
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
  vi.spyOn(Date, "now").mockReturnValue(1000);
  const main = await playbackWindow("/");
  main.setResumePolicy("auto");
  main.setResumePolicy("ask");
  bridge.deliver();
  const player = await playbackWindow("/?window=player");
  bridge.deliver();
  player.setResumePolicy("start");
  bridge.deliver();
  bridge.deliver(); // The new edit supersedes the old window's higher counter.
  expect([player.resumePolicy.value, main.resumePolicy.value]).toEqual(["start", "start"]);
  expect(bridge.pending).toHaveLength(0);
});

it("keeps an edit made by a reloading main window when a delayed player update overtakes the reply", async () => {
  vi.spyOn(Storage.prototype, "setItem").mockImplementation(denied);
  await playbackWindow("/");
  bridge.deliver();
  const player = await playbackWindow("/?window=player");
  bridge.deliver();
  bridge.deliver();
  player.setSeekInterval(10);
  player.setSeekInterval(11);
  bridge.closeWindow(0);
  const main = await playbackWindow("/");
  main.setSeekInterval(42);
  bridge.deliver();
  expect(main.seekInterval.value).toBe(42);
  bridge.deliver();
  bridge.deliver();
  expect([main.seekInterval.value, player.seekInterval.value]).toEqual([42, 42]);
  expect(bridge.pending).toHaveLength(0);
});

it("does not accept an earlier page's startup reply after the player reloads", async () => {
  vi.spyOn(Storage.prototype, "setItem").mockImplementation(denied);
  const main = await playbackWindow("/");
  main.setSeekInterval(6);
  bridge.deliver();
  await playbackWindow("/?window=player");
  bridge.deliver();
  const replies = bridge.pending.splice(0);
  bridge.closeWindow(1);
  main.setSeekInterval(20);
  bridge.deliver();
  const player = await playbackWindow("/?window=player");
  bridge.pending.unshift(...replies);
  bridge.deliver();
  expect(player.seekInterval.value).toBe(15);
  bridge.deliver();
  expect(player.seekInterval.value).toBe(20);
  expect(bridge.pending).toHaveLength(0);
});

it.each([
  ["/", "/?window=player"], ["/?window=player", "/"],
])("rejects the old %s page's request, reply and higher revisions after re-pairing", async (url, other) => {
  vi.spyOn(Date, "now").mockReturnValue(1000);
  const writes = vi.spyOn(Storage.prototype, "setItem");
  vi.spyOn(performance, "now").mockReturnValue(100); // Even if the reload shares a clock tick.
  const survivor = await playbackWindow(other);
  bridge.deliver();
  const old = await playbackWindow(url);
  const request = [...bridge.pending];
  bridge.deliver();
  const reply = [...bridge.pending];
  bridge.deliver();
  old.setSeekInterval(8);
  bridge.deliver();
  for (const n of [9, 10, 11]) old.setSeekInterval(n);
  const late = bridge.pending.splice(0);
  bridge.closeWindow(1);

  const current = await playbackWindow(url);
  bridge.deliver();
  bridge.deliver();
  survivor.setSeekInterval(42);
  bridge.deliver();
  bridge.pending.push(...request, ...reply, ...late.reverse());
  bridge.deliver();
  expect([survivor.seekInterval.value, current.seekInterval.value]).toEqual([42, 42]);
  expect(localStorage.getItem("pkp.seekInterval")).toBe("42");
  expect(writes).toHaveBeenCalledTimes(5);
  expect(bridge.pending).toHaveLength(0);
  current.setSeekInterval(21);
  bridge.deliver();
  expect(survivor.seekInterval.value).toBe(21);
});

it("rejects a late reply to this player's own request after the main window reloads", async () => {
  vi.spyOn(performance, "now").mockReturnValue(100);
  vi.spyOn(Storage.prototype, "setItem").mockImplementation(denied);
  const old = await playbackWindow("/");
  const oldRequest = bridge.pending.splice(0);
  old.setSeekInterval(7);
  old.setSeekInterval(8);
  const player = await playbackWindow("/?window=player");
  bridge.deliver();
  old.setSeekInterval(9);
  const late = bridge.pending.splice(0);
  bridge.closeWindow(0);

  const main = await playbackWindow("/");
  bridge.deliver();
  bridge.deliver();
  player.setSeekInterval(42);
  bridge.pending.push(...oldRequest, ...late);
  bridge.deliver();
  expect([main.seekInterval.value, player.seekInterval.value]).toEqual([42, 42]);
  expect(bridge.pending).toHaveLength(0);
  main.setSeekInterval(55);
  bridge.deliver();
  expect(player.seekInterval.value).toBe(55);
});

it("accepts the live peer's response even when a stale request reached the new listener first", async () => {
  Object.defineProperty(window, "localStorage", { configurable: true, get: denied });
  await playbackWindow("/");
  const stale = bridge.pending.splice(0);
  bridge.closeWindow(0);
  const main = await playbackWindow("/");
  bridge.deliver();
  main.setSeekInterval(41);
  const player = await playbackWindow("/?window=player");
  bridge.pending.unshift(...stale);
  bridge.deliver();
  bridge.deliver();
  expect(player.seekInterval.value).toBe(41);
  player.setSeekInterval(23);
  bridge.deliver();
  expect(main.seekInterval.value).toBe(23);
});

it("keeps a pre-pair edit through a replayed request and live edits overtaking the snapshot", async () => {
  vi.spyOn(performance, "now").mockReturnValue(100);
  vi.spyOn(Storage.prototype, "setItem").mockImplementation(denied);
  const player = await playbackWindow("/?window=player");
  const request = bridge.pending.splice(0);
  player.setSeekInterval(9);
  player.setSeekInterval(10);
  const main = await playbackWindow("/");
  main.setSeekInterval(42);
  bridge.deliver();
  expect(bridge.pending).toHaveLength(1);
  player.setSeekInterval(11);
  player.setResumePolicy("auto");
  bridge.pending.reverse();
  bridge.deliver();
  expect([main.seekInterval.value, main.resumePolicy.value]).toEqual([42, "auto"]);
  expect(bridge.pending).toHaveLength(1);
  bridge.pending.unshift(...request);
  bridge.deliver();
  expect(player.seekInterval.value).toBe(42);
  expect(bridge.pending).toHaveLength(0);
});

it("resolves crossed startup edits even when both listeners start in the same clock tick", async () => {
  vi.spyOn(performance, "now").mockReturnValue(100);
  const player = await playbackWindow("/?window=player");
  player.setSeekInterval(8);
  const main = await playbackWindow("/");
  main.setSeekInterval(9);
  bridge.deliver();
  bridge.deliver();
  expect([main.seekInterval.value, player.seekInterval.value]).toEqual([9, 9]);
  expect(bridge.pending).toHaveLength(0);
});

it("discards in-flight changes in both directions when both pages reload without storage", async () => {
  Object.defineProperty(window, "localStorage", { configurable: true, get: denied });
  const oldMain = await playbackWindow("/");
  const oldPlayer = await playbackWindow("/?window=player");
  bridge.deliver();
  bridge.deliver();
  oldMain.setSeekInterval(17);
  oldPlayer.setResumePolicy("auto");
  bridge.closeWindow(1);
  bridge.closeWindow(0);
  const main = await playbackWindow("/");
  const player = await playbackWindow("/?window=player");
  bridge.deliver();
  bridge.deliver();
  for (const window of [main, player]) {
    expect([window.seekInterval.value, window.resumePolicy.value]).toEqual([15, "ask"]);
  }
  expect(bridge.pending).toHaveLength(0);
});

it("uses the saved setting if only the later window can read storage", async () => {
  localStorage.setItem("pkp.seekInterval", "25");
  const writes = vi.spyOn(Storage.prototype, "setItem");
  const getter = vi.spyOn(Storage.prototype, "getItem").mockImplementation(denied);
  const main = await playbackWindow("/");
  bridge.deliver();
  getter.mockRestore();
  const player = await playbackWindow("/?window=player");
  bridge.deliver();
  bridge.deliver();
  bridge.deliver();
  expect([main.seekInterval.value, player.seekInterval.value]).toEqual([25, 25]);
  expect(bridge.pending).toHaveLength(0);
  expect(writes).not.toHaveBeenCalled();
});

it.each([true, false])("resolves concurrent edits per setting, including the saved value (reverse=%s)", async (reverse) => {
  vi.spyOn(Date, "now").mockReturnValue(1000);
  const main = await playbackWindow("/");
  bridge.deliver();
  const player = await playbackWindow("/?window=player");
  bridge.deliver();
  bridge.deliver();
  const writes = vi.spyOn(Storage.prototype, "setItem");
  main.setSeekInterval(8);
  player.setSeekInterval(30);
  player.setRememberSpeed(true, 2);
  main.setResumePolicy("auto");
  if (reverse) bridge.pending.reverse();
  bridge.deliver();
  expect(bridge.pending).toHaveLength(0);
  for (const page of [main, player]) {
    expect([page.seekInterval.value, page.savedSpeed.value, page.resumePolicy.value]).toEqual([8, 2, "auto"]);
  }
  expect(localStorage.getItem("pkp.seekInterval")).toBe("8");
  expect(writes).toHaveBeenCalledTimes(5); // Four edits and one repair of the losing write.
  player.setSeekInterval(31);
  bridge.deliver();
  expect([main.seekInterval.value, player.seekInterval.value]).toEqual([31, 31]);
});

it("ignores reordered Wails duplicates and storage notifications without republishing or resaving", async () => {
  const main = await playbackWindow("/");
  bridge.deliver();
  const player = await playbackWindow("/?window=player");
  bridge.deliver();
  bridge.deliver();
  const writes = vi.spyOn(Storage.prototype, "setItem");
  main.setSeekInterval(8);
  main.setRememberSpeed(true, 1.5);
  main.setResumePolicy("start");
  const old = [...bridge.pending];
  expect(old).toHaveLength(3);
  bridge.deliver();
  player.setSeekInterval(9);
  player.recordSpeed(2);
  player.setResumePolicy("auto");
  expect(bridge.pending).toHaveLength(3);
  bridge.deliver();
  for (let n = 0; n < 2; n++) {
    bridge.pending.push(...old);
    bridge.deliver();
    for (const [key, newValue] of [["pkp.seekInterval", "8"], ["pkp.speedPreference", '{"remember":true,"speed":1.5}'], ["pkp.resumePolicy", "start"], [null, null]]) {
      window.dispatchEvent(new StorageEvent("storage", { key, newValue }));
    }
  }
  for (const page of [main, player]) {
    expect([page.seekInterval.value, page.savedSpeed.value, page.resumePolicy.value]).toEqual([9, 2, "auto"]);
    page.setSeekInterval(9);
    page.setRememberSpeed(true, 2);
    page.recordSpeed(2);
    page.setResumePolicy("auto");
  }
  expect(writes).toHaveBeenCalledTimes(6);
  expect(bridge.pending).toHaveLength(0);
});

it("keeps startup traffic to one request per playback window and ignores other windows", async () => {
  await playbackWindow("/?window=viewer");
  expect(bridge.pending).toHaveLength(0);
  await playbackWindow("/");
  expect(bridge.pending).toHaveLength(1);
  bridge.deliver();
  expect(bridge.pending).toHaveLength(0);
  await playbackWindow("/?window=player");
  expect(bridge.pending).toHaveLength(1);
  bridge.pending.push(bridge.pending[0]); // Redelivery must not start another handshake.
  bridge.deliver();
  expect(bridge.pending).toHaveLength(1);
  bridge.deliver();
  expect(bridge.pending).toHaveLength(0);
});

it("retries a detached player's unsuccessful save from the main page after the player closes", async () => {
  const main = await playbackWindow("/");
  // Capture the main page's module before playbackWindow resets the graph.
  const { preferences } = await import("./preferences");
  bridge.deliver();
  const player = await playbackWindow("/?window=player");
  bridge.deliver(); bridge.deliver();
  const blocked = vi.spyOn(Storage.prototype, "setItem").mockImplementation(denied);
  player.setSeekInterval(26);
  player.setRememberSpeed(true, 1.5);
  player.setResumePolicy("auto");
  bridge.deliver();
  expect([main.seekInterval.value, main.savedSpeed.value, main.resumePolicy.value]).toEqual([26, 1.5, "auto"]);
  expect(preferences.portableSaved).toBe(false);
  bridge.closeWindow(1);
  blocked.mockRestore();
  main.setSeekInterval(34);
  preferences.retryPortable();
  expect(localStorage.getItem("pkp.seekInterval")).toBe("34");
  expect(localStorage.getItem("pkp.resumePolicy")).toBe("auto");
  expect(JSON.parse(localStorage.getItem("pkp.speedPreference")!)).toEqual({ remember: true, speed: 1.5 });
  expect(preferences.portableSaved).toBe(true);
});

it("stores the player's edit in the main renderer when the player cannot persist it", async () => {
  await playbackWindow("/"); bridge.deliver();
  const player = await playbackWindow("/?window=player");
  bridge.deliver(); bridge.deliver();
  vi.spyOn(Storage.prototype, "setItem").mockImplementationOnce(denied);
  player.setSeekInterval(63); bridge.deliver();
  expect(localStorage.getItem("pkp.seekInterval")).toBe("63");
  expect(bridge.pending).toHaveLength(0);
});

it("normalizes obsolete portable enumerations before a profile can be submitted", async () => {
  localStorage.setItem("pkp.layout", "tiles");
  localStorage.setItem("pkp.sortKey", "created");
  localStorage.setItem("pkp.playMode", "random");
  // The store reads these keys once, at module load.
  const store = await import("./store");
  expect(store.ui).toMatchObject({ layout: "grid", sortKey: "modified" });
  expect(store.player.mode).toBe("sequential");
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
