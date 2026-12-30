import { beforeAll, beforeEach, afterAll, afterEach, describe, expect, it, vi } from "vitest";
import { createApp, nextTick, type App } from "vue";
import type { DownloadTask, DriveStatus, Entry, IndexProgress, UploadTask, ViewerReturnRequest } from "../bindings/github.com/tonyflux/pkp/internal/services";

const backend = vi.hoisted(() => ({
  listeners: new Map<string, (event: { data: unknown }) => void>(),
  destinations: [] as { id: number; target: string; source: string; key: string; viewer?: ViewerReturnRequest }[],
  finished: [] as number[],
  decisions: [] as boolean[],
  refuseRemoval: "",
  onRemove: null as null | (() => void),
  uploads: null as null | (() => Promise<{ revision: number; tasks: UploadTask[] }>),
  downloads: null as null | (() => Promise<{ revision: number; tasks: DownloadTask[] }>),
  stopped: [] as { account: string; ids: string[]; remove: boolean }[],
  rows: [] as unknown[],
  ready: true,
  unread: new Map<string, number[]>(),
  acknowledged: [] as Array<{ account: string; through: number }>,
  listError: false,
  onList: null as null | (() => void),
  pageSize: 200,
  waitList: null as null | ((offset: number) => Promise<void>),
  waitUnread: null as null | ((account: string) => Promise<void>),
  unreadError: false,
  offsets: [] as number[],
  relevantCalls: [] as Array<{ account: string; ids: string[]; category: string; query: string }>,
  relevantError: false,
  relevantNull: false,
  waitRelevant: null as null | (() => Promise<void>),
  waitSearch: null as null | (() => Promise<void>),
}));

const media = vi.hoisted(() => {
  const original = window.matchMedia;
  const handlers = new Set<(event: MediaQueryListEvent) => void>();
  const list = {
    matches: false,
    addEventListener: (_type: string, handler: (event: MediaQueryListEvent) => void) => handlers.add(handler),
    removeEventListener: (_type: string, handler: (event: MediaQueryListEvent) => void) => handlers.delete(handler),
  };
  window.matchMedia = (query) => query === "(max-width: 959px)" ? list as unknown as MediaQueryList : original(query);
  return { original, list, handlers };
});

vi.mock("@wailsio/runtime", () => ({
  Events: { On: (name: string, handler: (event: { data: unknown }) => void) => backend.listeners.set(name, handler), Emit: async () => false },
  Window: { Get: () => ({}) },
  Browser: {}, Clipboard: {}, Dialogs: { OpenFile: async () => ["/picked/file.txt"] },
}));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", () => {
  const service = new Proxy({}, { get: (_target, name) => async (...args: unknown[]) => {
    if (name === "Status") return { configured: false };
    if (name === "NextOpen") return backend.destinations[0] ?? null;
    if (name === "OpenPending") return true;
    if (name === "UploadSnapshot") return backend.uploads?.() ?? { revision: 0, tasks: [] };
    if (name === "DownloadSnapshot") return backend.downloads?.() ?? { revision: 0, tasks: [] };
    if (name === "RemoveUpload" || (name === "StopUploads" && args[2])) backend.onRemove?.();
    if (name === "StopUploads") {
      const [account, ids, remove] = args as [string, string[], boolean];
      backend.stopped.push({ account, ids, remove });
      return ids.map(() => account === backend.refuseRemoval ? "cleanup pending" : "");
    }
    if (name === "UploadFiles") {
      const queued = { id: "fast", state: "queued", account: args[0], name: "file.txt", parentId: args[2] };
      backend.listeners.get("upload:state")!({ data: { ...queued, state: "done", fileId: "finished" } });
      return { tasks: [queued] };
    }
    if (name === "FinishOpen") {
      if (backend.destinations[0]?.id === args[0]) backend.destinations.shift();
      backend.finished.push(Number(args[0]));
      backend.decisions.push(Boolean(args[1]));
      return null;
    }
    if (name === "IndexProgress") return { account: "a", ready: backend.ready, phase: "idle" };
    if (name === "RecentUnread") {
      if (backend.unreadError) throw new Error("offline");
      const ids = backend.unread.get(String(args[0])) ?? [];
      const snapshot = { count: ids.length, through: Math.max(0, ...ids) };
      await backend.waitUnread?.(String(args[0]));
      return snapshot;
    }
    if (name === "AcknowledgeRecent") {
      const account = String(args[0]), through = Number(args[1]);
      backend.acknowledged.push({ account, through });
      backend.unread.set(account, (backend.unread.get(account) ?? []).filter((seq) => seq > through));
      return null;
    }
    if (name === "RelevantRecentIDs") {
      const [account, ids, category, query] = args as [string, string[], string, string];
      backend.relevantCalls.push({ account, ids: [...ids], category, query });
      if (backend.relevantError) throw new Error("offline");
      if (backend.relevantNull) return null;
      const matches = (backend.rows as Entry[]).filter((row) => ids.includes(row.id) && !row.folder &&
        (category === "all" || (category === "other" ? !["video", "image", "document", "audio"].includes(row.category) : row.category === category)) &&
        row.name.toLowerCase().includes(query.trim().toLowerCase())).map((row) => row.id);
      await backend.waitRelevant?.();
      return matches;
    }
    if (name === "ViewerList") return { entries: [], total: 0, offset: 0, live: false, nextPageToken: "" };
    if (name === "SearchIndex") {
      const query = args[1] as { category?: string };
      const hits = (backend.rows as Entry[]).filter((row) => !query.category || row.category === query.category);
      await backend.waitSearch?.();
      return { hits, total: hits.length, aggregate: [], under: "", underMissing: false };
    }
    if (name === "List") {
      if (backend.listError) throw new Error("offline");
      backend.onList?.();
      const request = args[0] as { offset?: number; view?: string; query?: string; category?: string } | undefined;
      const offset = Number(request?.offset ?? 0);
      backend.offsets.push(offset);
      const rows = backend.ready && request?.view === "recent" ? (backend.rows as Entry[]).filter((row) => !row.folder &&
        (!request.query || row.name.toLowerCase().includes(request.query.trim().toLowerCase())) &&
        (!request.category || request.category === "all" || (request.category === "other" ? !["video", "image", "document", "audio"].includes(row.category) : row.category === request.category))) : backend.rows;
      const page = { entries: rows.slice(offset, offset + backend.pageSize), total: rows.length, offset, live: !backend.ready, nextPageToken: "" };
      await backend.waitList?.(offset);
      return page;
    }
    return null;
  } });
  return { DriveService: service, AppearanceService: service, EdgeDockService: service, MenuBarService: service, TelemetryService: service, ExternalOpenService: service };
});

import {
  accounts, activeTaskCount, bootstrap, closeViewer, cloudAdd, collapsePlayer, currentDownloads, drive, expandPlayer, filesPlace,
  loadIndexProgress, loadMore, localSearch, localSearchShown, openSavedSearch, openView, openViewer,
  cancelUploads, loadDownloads, loadUploads, pickAndUpload, player, recentUnread, reload, removeDownload, removeUpload, removeUploads, resolveSavedHistoryLeave, restoreViewer,
  savedHistory, savedHistoryDirty, select, ui, visibleFiles,
} from "./store";
import { fromUpload } from "./transfers";
import { dropAccountSavedSearches, loadSavedSearches, saveSearch } from "./savedsearches";
import FloatingNav from "./components/FloatingNav.vue";

const entry = (id: string) => ({ id, name: `${id}.txt`, parentId: "folder", category: "other" } as Entry);
const task = (state: string, account = "a", id = "upload") => ({ id, account, state, name: `${id}.txt`, parentId: "folder", savedTo: "", error: "" } as UploadTask);
const emit = (name: string, data: unknown) => backend.listeners.get(name)!({ data });
const progress = (phase: string, account = "a") => emit("drive:index", { account, ready: true, phase } as IndexProgress);
const settle = async () => { for (let i = 0; i < 30; i++) await Promise.resolve(); };
const shown = () => drive.entries.map((row) => row.id);
const deferred = () => {
  let resolve!: () => void;
  const promise = new Promise<void>((done) => { resolve = done; });
  return { promise, resolve };
};
const setNarrow = (matches: boolean) => {
  media.list.matches = matches;
  for (const handler of media.handlers) handler({ matches } as MediaQueryListEvent);
};

beforeAll(async () => { await bootstrap(); });
afterAll(() => { window.matchMedia = media.original; });
beforeEach(async () => {
  vi.useFakeTimers();
  backend.ready = true;
  backend.destinations = [];
  backend.finished = [];
  backend.decisions = [];
  backend.refuseRemoval = "";
  backend.onRemove = null;
  backend.uploads = null;
  backend.downloads = null;
  backend.stopped = [];
  await loadUploads();
  backend.rows = [entry("existing")];
  backend.unread.clear();
  backend.acknowledged = [];
  backend.listError = false;
  backend.onList = null;
  backend.pageSize = 200;
  backend.waitList = null;
  backend.waitUnread = null;
  backend.unreadError = false;
  backend.offsets = [];
  backend.relevantCalls = [];
  backend.relevantError = false;
  backend.relevantNull = false;
  backend.waitRelevant = null;
  backend.waitSearch = null;
  ui.route = "files"; ui.view = "all";
  setNarrow(false);
  drive.status = { accountId: "a", configured: true } as DriveStatus;
  drive.uploads = [];
  drive.downloads = [];
  drive.trail = [{ id: "folder", name: "目标文件夹" }];
  ui.route = "files";
  ui.view = "all";
  ui.scope = "folder";
  ui.query = ""; ui.category = "all"; ui.workspace = "files";
  drive.picked = []; drive.pickAnchor = ""; drive.selectedId = ""; drive.detail = null;
  Object.defineProperty(document, "visibilityState", { configurable: true, value: "visible" });
  await loadIndexProgress();
  await reload();
});
afterEach(() => { backend.waitList = null; backend.waitUnread = null; backend.waitRelevant = null; backend.waitSearch = null; vi.clearAllTimers(); vi.useRealTimers(); Reflect.deleteProperty(document, "visibilityState"); });

describe("desktop status navigation", () => {
  it("opens transfers for an account that needs to sign in again", async () => {
    drive.status = { accountId: "a", configured: false, needsPassword: true } as DriveStatus;
    backend.destinations.push({ id: 41, target: "transfers", source: "edgedock", key: "" });
    emit("menubar:open", null);
    emit("menubar:open", null);
    await settle();
    expect(ui.route).toBe("transfers");
    expect(backend.finished).toEqual([41]);
  });

  it("holds later destinations until a saved search decision and its navigation finish", async () => {
    loadSavedSearches("a");
    openSavedSearch(saveSearch("a", "Videos", "Ocean", null, "all").id);
    ui.query = "unsaved";
    backend.destinations.push({ id: 51, target: "settings", source: "", key: "" });
    emit("menubar:open", null);
    await settle();
    backend.destinations.push({ id: 52, target: "transfers", source: "", key: "" });
    emit("menubar:open", null);
    await settle();
    expect(savedHistory.dialog?.kind).toBe("leave");
    expect(backend.finished).toEqual([]);
    await resolveSavedHistoryLeave("stay");
    await settle();
    expect(backend.finished).toEqual([51]);
    expect(backend.decisions).toEqual([false]);
    expect(ui.route).toBe("files");
    expect(savedHistoryDirty.value).toBe(true);
    expect(savedHistory.dialog?.kind).toBe("leave");
    await resolveSavedHistoryLeave("discard");
    await settle();
    expect(ui.route).toBe("transfers");
    expect(backend.finished).toEqual([51, 52]);
    expect(backend.decisions).toEqual([false, true]);
    dropAccountSavedSearches("a");
  });

  it("keeps a saved-search edit when a viewer return is withdrawn before discard", async () => {
    loadSavedSearches("a");
    openSavedSearch(saveSearch("a", "Videos", "Ocean", null, "all").id);
    ui.query = "keep this edit";
    backend.destinations.push({ id: 55, target: "viewer", source: "", key: "", viewer: { account: "b", state: { windowId: 15 } } as ViewerReturnRequest });
    emit("menubar:open", null);
    await settle();
    expect(savedHistory.dialog?.kind).toBe("leave");
    const decision = resolveSavedHistoryLeave("discard");
    backend.destinations.shift();
    emit("menubar:withdraw", 55);
    await decision;
    await settle();
    expect(savedHistory.dialog).toBeNull();
    expect(ui.query).toBe("keep this edit");
    expect(savedHistoryDirty.value).toBe(true);
    expect(drive.status?.accountId).toBe("a");
    dropAccountSavedSearches("a");
    await settle();
  });

  it("withdraws only the matching switch prompt and releases the next destination", async () => {
    cloudAdd.draft = "keep editing";
    backend.destinations.push({ id: 53, target: "viewer", source: "", key: "", viewer: { account: "b", state: { windowId: 15 } } as ViewerReturnRequest });
    emit("menubar:open", null);
    await settle();
    const stale = accounts.dialog;
    if (stale?.kind !== "leave") throw new Error("expected viewer confirmation");
    emit("menubar:withdraw", 52);
    expect(accounts.dialog).toBe(stale);
    backend.destinations.shift();
    backend.destinations.push({ id: 54, target: "settings", source: "", key: "" });
    emit("menubar:withdraw", 53);
    emit("menubar:open", null);
    await settle();
    expect(accounts.dialog).toBeNull();
    expect(ui.route).toBe("settings");
    expect(backend.decisions).toEqual([false, true]);
    stale.resolve(true);
    await settle();
    expect(drive.status?.accountId).toBe("a");
    expect(cloudAdd.draft).toBe("keep editing");
    cloudAdd.draft = "";
  });

  it("recovers missed navigation in order after the page boots without a wake", async () => {
    backend.destinations.push({ id: 42, target: "app", source: "", key: "" }, { id: 43, target: "files", source: "", key: "" });
    await bootstrap();
    await settle();
    expect(backend.finished).toEqual([42, 43]);
  });
});

describe("folder listing lifecycle", () => {
  it("keeps the initial folder response when index progress arrives first", async () => {
    drive.status = { accountId: "a", configured: true } as DriveStatus;
    drive.indexProgress = null;
    backend.rows = [entry("initial-folder")];
    const page = deferred();
    backend.waitList = () => page.promise;
    const loading = reload(true);
    await loadIndexProgress();
    expect(drive.listLoading).toBe(true);
    page.resolve();
    expect(await loading).toBe(true);
    expect(shown()).toEqual(["initial-folder"]);
  });

  it.each(["all", "starred", "trash"] as const)("filters the pending live %s page when typing before the index is ready", async (view) => {
    backend.ready = false;
    drive.indexProgress = { account: "a", ready: false, phase: "full" } as IndexProgress;
    ui.view = view;
    backend.rows = [entry("match"), entry("other")];
    const page = deferred();
    backend.waitList = () => page.promise;
    const loading = reload(true);
    ui.query = "match";
    page.resolve();
    expect(await loading).toBe(true);
    expect(visibleFiles.value.map((row) => row.id)).toEqual(["match"]);
  });

  it.each(["all", "starred", "trash"] as const)("keeps a delayed %s listing through a condition-only search", async (view) => {
    ui.view = view;
    backend.rows = [{ ...entry("picture"), category: "image" }, entry("document")];
    const page = deferred();
    backend.offsets = [];
    backend.waitList = () => page.promise;
    const loading = reload(true);
    ui.query = "type:image";
    await nextTick();
    expect(localSearchShown.value).toBe(true);
    page.resolve();
    expect(await loading).toBe(true);
    expect(shown()).toEqual(["picture", "document"]);
    ui.query = "";
    await nextTick();
    await vi.advanceTimersByTimeAsync(300);
    expect(localSearchShown.value).toBe(false);
    expect(shown()).toEqual(["picture", "document"]);
    expect(backend.offsets).toEqual([0]);
  });

  it.each(["all", "recent"] as const)("restores the pending %s name query after leaving advanced search", async (view) => {
    if (view === "recent") await openView("recent");
    backend.rows = [entry("picture")];
    const old = deferred();
    backend.offsets = [];
    backend.waitList = () => { backend.waitList = null; return old.promise; };
    ui.query = "picture";
    await nextTick();
    await vi.advanceTimersByTimeAsync(250);
    expect(backend.offsets).toEqual([0]);
    ui.query = "picture type:image";
    await nextTick();
    expect(localSearchShown.value).toBe(true);
    ui.query = "picture";
    await settle();
    expect(localSearchShown.value).toBe(false);
    expect(backend.offsets).toEqual([0, 0]);
    expect(shown()).toEqual(["picture"]);
    old.resolve();
    await settle();
    expect(shown()).toEqual(["picture"]);
    expect(backend.acknowledged.filter((ack) => ack.through > 0)).toEqual([]);
  });

  it.each(["all", "recent"] as const)("restores the latest %s keyword after changing it inside advanced search", async (view) => {
    if (view === "recent") await openView("recent");
    ui.query = "picture type:image";
    await nextTick();
    ui.query = "document type:image";
    await nextTick();
    const stale = deferred();
    backend.waitList = () => { backend.waitList = null; return stale.promise; };
    backend.rows = [entry("stale")];
    await vi.advanceTimersByTimeAsync(250);
    await settle();
    backend.rows = [entry("document")];
    backend.offsets = [];
    ui.query = "document";
    await settle();
    expect(backend.offsets).toEqual([0]);
    expect(shown()).toEqual(["document"]);
    stale.resolve();
    await settle();
    await vi.advanceTimersByTimeAsync(300);
    expect(backend.offsets).toEqual([0]);
    expect(shown()).toEqual(["document"]);
  });

  it("replaces a pending advanced keyword debounce only once on exit", async () => {
    await openView("recent");
    ui.query = "picture type:image";
    await nextTick();
    ui.query = "document type:image";
    await nextTick();
    backend.rows = [entry("document")];
    backend.offsets = [];
    ui.query = "document";
    await settle();
    await vi.advanceTimersByTimeAsync(300);
    expect(backend.offsets).toEqual([0]);
    expect(shown()).toEqual(["document"]);
  });

  it("does not restore an advanced query after changing accounts", async () => {
    await openView("recent");
    ui.query = "picture type:image";
    await nextTick();
    drive.status = { accountId: "b", configured: true } as DriveStatus;
    backend.rows = [entry("b-picture")];
    await reload(true);
    backend.offsets = [];
    ui.query = "picture";
    await nextTick();
    expect(backend.offsets).toEqual([]);
    expect(shown()).toEqual(["b-picture"]);
  });

  it("drops an old folder response when its actual query changes", async () => {
    const page = deferred();
    backend.waitList = () => { backend.waitList = null; return page.promise; };
    backend.rows = [entry("old")];
    const loading = reload(true);
    ui.query = "new";
    backend.rows = [entry("new")];
    page.resolve();
    expect(await loading).toBe(false);
    await nextTick();
    await vi.advanceTimersByTimeAsync(250);
    expect(shown()).toEqual(["new"]);
  });

  it.each(["settings", "player", "viewer"] as const)("keeps a pending folder list while visiting %s", async (route) => {
    backend.rows = [entry("folder-result")];
    const page = deferred();
    backend.waitList = () => page.promise;
    const loading = reload(true);
    ui.route = route;
    page.resolve();
    expect(await loading).toBe(true);
    await openView("all");
    expect(shown()).toEqual(["folder-result"]);
  });

  it("allows a folder refresh completed behind settings to remain visible on return", async () => {
    ui.route = "settings";
    backend.rows = [entry("updated-folder")];
    const loading = reload();
    await loading;
    await openView("all");
    expect(shown()).toEqual(["updated-folder"]);
  });

});

it("keeps ordinary folder query reloads debounced and does not acknowledge recent files", async () => {
  backend.acknowledged = [];
  backend.offsets = [];
  ui.query = "existing";
  await nextTick();
  await vi.advanceTimersByTimeAsync(249);
  expect(backend.offsets).toEqual([]);
  await vi.advanceTimersByTimeAsync(1);
  await settle();
  expect(backend.offsets).toEqual([0]);
  expect(backend.acknowledged).toEqual([]);
});

it("keeps the right account's active download and progress after history removal and refresh", async () => {
  const a = { id: "d1", account: "a", name: "one", state: "downloading", done: 0, size: 100 };
  const b = { ...a, account: "b", name: "two" };
  emit("download:state", b);
  emit("download:state", a);
  expect(activeTaskCount.value).toBe(1);
  emit("download:state", { ...a, done: 40 });
  expect(currentDownloads.value.map(item => item.done)).toEqual([40]);
  expect(drive.downloads[0].done).toBe(0);
  drive.downloads = drive.downloads.slice(1);
  emit("download:state", { ...a, state: "done", done: 100 });
  expect(activeTaskCount.value).toBe(0);
  expect(drive.downloads).toMatchObject([{ account: "a", state: "done", done: 100 }]);
});

it("merges a racing completion without reviving earlier progress or a removed download with the same id on another account", async () => {
  const row = { id: "d41", account: "a", name: "cruise", state: "downloading", done: 20, size: 100, revision: 45 } as DownloadTask;
  const gone = { ...row, account: "b", state: "done", done: 100, revision: 46 };
  const wait = deferred();
  backend.downloads = async () => { await wait.promise; return { revision: 46, tasks: [gone, row] }; };
  const reading = loadDownloads();
  emit("download:state", { ...row, revision: 48, state: "done", done: 100 });
  emit("download:state", { ...row, revision: 47, done: 80 });
  await removeDownload(gone);
  wait.resolve();
  await reading;
  emit("download:state", gone);
  emit("download:state", { ...row, revision: 47 });
  expect(drive.downloads).toMatchObject([{ account: "a", id: "d41", state: "done", done: 100 }]);
  expect(activeTaskCount.value).toBe(0);
});

describe("upload completion refresh", () => {
  it("does not roll back a fast completion when the picker reply arrives late", async () => {
    await pickAndUpload("files");
    expect(drive.uploads).toMatchObject([{ id: "fast", state: "done", fileId: "finished" }]);
  });

  it("keeps unconfirmed cleanup and routes later events by account after batch removal", async () => {
    const a = task("cancelled", "a", "u1"), b = task("failed", "b", "u1"), another = task("queued", "a", "u2");
    for (const item of [a, b, another]) emit("upload:state", item);
    backend.refuseRemoval = "b";
    await removeUploads([fromUpload(a), fromUpload(b)]);
    emit("upload:state", { ...b, cleanupPending: true });
    emit("upload:state", { ...another, state: "cancelled" });
    expect(drive.uploads).toMatchObject([
      { account: "b", id: "u1", cleanupPending: true },
      { account: "a", id: "u2", state: "cancelled" },
    ]);
  });

  it("does not roll back completions, reinsert removed rows or lose new events during an account-spanning refresh", async () => {
    const a = { ...task("uploading", "a", "u1"), revision: 5 };
    const b = { ...task("failed", "b", "u1"), revision: 6 };
    const removed = { ...task("done", "a", "u2"), revision: 7 };
    const wait = deferred();
    backend.uploads = async () => { await wait.promise; return { revision: 7, tasks: [a, b, removed] }; };
    const refresh = loadUploads();
    emit("upload:state", { ...a, state: "done", revision: 9 });
    emit("upload:state", { ...a, revision: 8 });
    emit("upload:state", { ...task("queued", "b", "u3"), revision: 10 });
    await removeUpload(removed);
    wait.resolve();
    await refresh;
    emit("upload:state", removed);
    expect(drive.uploads).toMatchObject([
      { account: "a", id: "u1", state: "done" }, { account: "b", id: "u1", state: "failed" }, { account: "b", id: "u3", state: "queued" },
    ]);
  });

  it("ignores an old list even when the new list is empty; accepts a later cleanup failure", async () => {
    const wait = deferred();
    const row = { ...task("cancelled", "a", "u4"), revision: 11 };
    backend.uploads = async () => { await wait.promise; return { revision: 11, tasks: [row] }; };
    const stale = loadUploads();
    await removeUploads([fromUpload(row)]);
    backend.uploads = async () => ({ revision: 12, tasks: [] });
    await loadUploads();
    wait.resolve();
    await stale;
    emit("upload:state", row);
    expect(drive.uploads).toEqual([]);
    emit("upload:state", { ...row, cleanupPending: true, state: "failed", revision: 13 });
    expect(drive.uploads).toMatchObject([{ id: "u4", state: "failed", cleanupPending: true }]);
  });

  it.each([true, false])("keeps a worker's cleanup failure even before the removal reply (batch=%s)", async (batch) => {
    const row = { ...task("uploading", "a", batch ? "u8" : "u9"), revision: 25 };
    emit("upload:state", row);
    expect(drive.uploads).toMatchObject([row]);
    backend.onRemove = () => emit("upload:state", { ...row, state: "failed", cleanupPending: true, revision: 26 });
    if (batch) await removeUploads([fromUpload(row)]);
    else await removeUpload(row);
    expect(drive.uploads).toMatchObject([{ id: row.id, state: "failed", cleanupPending: true }]);
    backend.onRemove = null;
    await removeUpload(drive.uploads[0]);
    expect(drive.uploads).toEqual([]);
  });

  it("keeps a cleanup failure first seen in a snapshot that overtakes its event", async () => {
    const row = { ...task("uploading", "a", "u10"), revision: 31 };
    const failed = { ...row, state: "failed", cleanupPending: true, revision: 32 };
    emit("upload:state", row);
    const wait = deferred();
    backend.uploads = async () => { await wait.promise; return { revision: 32, tasks: [failed] }; };
    const refresh = loadUploads();
    await removeUpload(row);
    expect(drive.uploads).toEqual([]);
    wait.resolve();
    await refresh;
    emit("upload:state", failed);
    expect(drive.uploads).toMatchObject([failed]);
    await removeUpload(failed);
    expect(drive.uploads).toEqual([]);
  });

  it("does not resurrect a removed cleanup failure when its event is delivered twice", async () => {
    const failed = { ...task("failed", "a", "u7"), revision: 23, cleanupPending: true };
    emit("upload:state", failed);
    await removeUpload(failed);
    emit("upload:state", failed);
    expect(drive.uploads).toEqual([]);
    emit("upload:state", { ...failed, revision: 24 });
    expect(drive.uploads).toMatchObject([{ id: "u7", cleanupPending: true }]);
  });

  it("cancels each account's own jobs together, including overlapping queue ids", async () => {
    await cancelUploads([task("queued", "a", "u1"), task("queued", "b", "u1"), task("uploading", "a", "u2")].map((row) => fromUpload(row)));
    expect(backend.stopped).toEqual([{ account: "a", ids: ["u1", "u2"], remove: false }, { account: "b", ids: ["u1"], remove: false }]);
    expect(ui.message).toBe("已取消 3 个上传");
  });

  it("shows uploaded files after the backend index sync, without leaving the folder", async () => {
    emit("upload:state", task("uploading"));
    emit("upload:state", task("done"));
    await settle();
    expect(shown()).toEqual(["existing"]);
    backend.rows.push(entry("uploaded"));
    progress("incremental");
    progress("idle");
    await settle();
    expect(shown()).toEqual(["existing", "uploaded"]);
    expect(drive.trail.map((crumb) => crumb.id)).toEqual(["folder"]);
    expect(ui.route).toBe("files");
  });

  it("refreshes even when the first event seen for a fast upload is done", async () => {
    emit("upload:state", task("done"));
    backend.rows.push(entry("fast"));
    progress("idle");
    await settle();
    expect(shown()).toEqual(["existing", "fast"]);
  });

  it("shows uploads directly from the server before the index is ready", async () => {
    backend.ready = false;
    await loadIndexProgress();
    backend.rows.push(entry("live-upload"));
    emit("upload:state", task("done"));
    await settle();
    expect(shown()).toEqual(["existing", "live-upload"]);
  });

  it("does not let failed or another account's uploads replace the current rows", async () => {
    backend.rows = [entry("unrelated")];
    emit("upload:state", task("failed"));
    emit("upload:state", task("done", "b"));
    progress("incremental", "b");
    progress("idle", "b");
    progress("idle");
    await settle();
    expect(shown()).toEqual(["existing"]);
  });

  it("does not refresh again for duplicate completion events", async () => {
    emit("upload:state", task("done"));
    backend.rows.push(entry("uploaded"));
    progress("idle");
    await settle();
    backend.rows = [entry("later-server-change")];
    emit("upload:state", task("done"));
    progress("idle");
    await settle();
    expect(shown()).toEqual(["existing", "uploaded"]);
  });
});

describe("recently added refresh and unread badge", () => {
  let app: App | undefined;
  let host: HTMLElement | undefined;

  afterEach(() => {
    app?.unmount();
    host?.remove();
    app = undefined;
    host = undefined;
    ui.navCompact = false;
  });

  it("shows unseen additions after a sync and clears the badge when opened", async () => {
    host = document.createElement("div");
    document.body.append(host);
    app = createApp(FloatingNav);
    app.mount(host);
    backend.unread.set("a", [1, 2]);
    backend.rows = [entry("new"), entry("existing")];
    progress("incremental"); progress("idle");
    await settle(); await nextTick();
    expect(recentUnread.value).toBe(2);
    const button = host.querySelector<HTMLButtonElement>('[aria-label="最近添加，2 个新文件"]')!;
    expect(button.querySelector("em")?.textContent).toBe("2");
    ui.navCompact = true;
    await nextTick();
    expect(host.querySelector('[aria-label="最近添加，2 个新文件"] em')?.textContent).toBe("2");
    button.click();
    await settle(); await nextTick();
    expect(ui.view).toBe("recent");
    expect(shown()).toEqual(["new", "existing"]);
    expect(recentUnread.value).toBe(0);
    expect(backend.acknowledged).toEqual([{ account: "a", through: 2 }]);
  });

  it("does not publish or acknowledge a recent page after entering condition-only search", async () => {
    await openView("recent");
    backend.acknowledged = [];
    backend.unread.set("a", [1]);
    backend.rows = [entry("new"), entry("existing")];
    const page = deferred();
    backend.waitList = () => { backend.waitList = null; return page.promise; };
    progress("incremental"); progress("idle");
    await settle();
    ui.query = "type:image";
    page.resolve();
    await settle();
    expect(localSearchShown.value).toBe(true);
    expect(shown()).toEqual(["existing"]);
    expect(backend.acknowledged).toEqual([]);
    ui.query = "";
    await settle();
    expect(localSearchShown.value).toBe(false);
    expect(shown()).toEqual(["new", "existing"]);
    expect(backend.acknowledged).toEqual([{ account: "a", through: 1 }]);
  });

  it("refreshes the open page after a background sync without missing newer arrivals", async () => {
    await openView("recent");
    backend.acknowledged = [];
    backend.unread.set("a", [1]);
    backend.rows = [entry("new"), entry("existing")];
    backend.onList = () => { backend.onList = null; backend.unread.set("a", [1, 2]); };
    progress("incremental"); progress("idle");
    await settle();
    expect(shown()).toEqual(["new", "existing"]);
    expect(backend.acknowledged).toEqual([{ account: "a", through: 1 }]);
    expect(recentUnread.value).toBe(1);
  });

  it("acknowledges once after clearing a search even when the first page outlasts the debounce", async () => {
    await openView("recent");
    ui.query = "existing";
    await nextTick();
    await vi.advanceTimersByTimeAsync(250);
    await settle();
    backend.acknowledged = [];
    backend.unread.set("a", [1]);
    backend.rows = [entry("new"), entry("existing")];
    const page = deferred();
    backend.offsets = [];
    backend.waitList = () => { backend.waitList = null; return page.promise; };
    ui.query = "";
    await settle();
    expect(backend.offsets).toEqual([0]);
    await vi.advanceTimersByTimeAsync(300);
    expect(backend.offsets).toEqual([0]);
    expect(backend.acknowledged).toEqual([]);
    page.resolve();
    await settle();
    expect(shown()).toEqual(["new", "existing"]);
    expect(backend.acknowledged).toEqual([{ account: "a", through: 1 }]);
    expect(recentUnread.value).toBe(0);
  });

  it("confirms once when clearing the category while its old request is still pending", async () => {
    backend.rows = [{ ...entry("image"), category: "image" }, entry("other")];
    await openView("recent");
    backend.acknowledged = [];
    backend.unread.set("a", [1]);
    const page = deferred();
    backend.offsets = [];
    backend.waitList = () => { backend.waitList = null; return page.promise; };
    ui.category = "image";
    await settle();
    ui.category = "all";
    await settle();
    expect(backend.offsets).toEqual([0, 0]);
    page.resolve();
    await settle();
    expect(shown()).toEqual(["image", "other"]);
    expect(backend.acknowledged).toEqual([{ account: "a", through: 1 }]);
  });

  it("does not let a query debounce supersede a later manual reload", async () => {
    await openView("recent");
    backend.acknowledged = [];
    ui.query = "existing";
    await nextTick();
    backend.offsets = [];
    await reload(false);
    await vi.advanceTimersByTimeAsync(300);
    await settle();
    expect(backend.offsets).toEqual([0]);
    expect(backend.acknowledged).toEqual([]);
  });

  it("keeps unread additions when a search changes again before debounce", async () => {
    await openView("recent");
    backend.acknowledged = [];
    backend.unread.set("a", [1]);
    ui.query = "existing";
    await nextTick();
    ui.query = "missing";
    await nextTick();
    backend.offsets = [];
    await vi.advanceTimersByTimeAsync(300);
    await settle();
    expect(backend.offsets).toEqual([0]);
    expect(shown()).toEqual([]);
    expect(backend.acknowledged).toEqual([]);
  });

  it("retains loaded pages when the automatic refresh inserts newer files", async () => {
    backend.pageSize = 2;
    backend.rows = [entry("a"), entry("b"), entry("c"), entry("d"), entry("e")];
    await openView("recent");
    await loadMore();
    expect(shown()).toEqual(["a", "b", "c", "d"]);
    backend.rows.unshift(entry("new"));
    backend.unread.set("a", [1]);
    progress("incremental"); progress("idle");
    await settle();
    expect(shown()).toEqual(["new", "a", "b", "c"]);
    expect(drive.offset).toBe(4);
    await loadMore();
    expect(shown()).toEqual(["new", "a", "b", "c", "d", "e"]);
  });

  it("does not acknowledge when filtered or when loading fails", async () => {
    ui.category = "video";
    backend.unread.set("a", [1]);
    await openView("recent");
    expect(recentUnread.value).toBe(1);
    expect(backend.acknowledged).toEqual([]);
    backend.listError = true;
    ui.category = "all";
    await settle();
    expect(backend.acknowledged).toEqual([]);
    expect(recentUnread.value).toBe(1);
  });

  it("retains unread additions while the window is hidden and clears them when shown", async () => {
    await openView("recent");
    backend.acknowledged = [];
    Object.defineProperty(document, "visibilityState", { configurable: true, value: "hidden" });
    backend.unread.set("a", [1]);
    backend.rows.unshift(entry("new"));
    progress("incremental"); progress("idle");
    await settle();
    expect(recentUnread.value).toBe(1);
    expect(backend.acknowledged).toEqual([]);
    Object.defineProperty(document, "visibilityState", { configurable: true, value: "visible" });
    document.dispatchEvent(new Event("visibilitychange"));
    await settle();
    expect(shown()[0]).toBe("new");
    expect(recentUnread.value).toBe(0);
  });

  it("keeps other accounts' additions separate", async () => {
    backend.unread.set("b", [1, 2, 3]);
    progress("incremental", "b"); progress("idle", "b");
    await settle();
    expect(recentUnread.value).toBe(0);
    drive.status = { accountId: "b", configured: true } as DriveStatus;
    progress("incremental", "b"); progress("idle", "b");
    await settle();
    expect(recentUnread.value).toBe(3);
  });
  it("publishes refreshed pages together and queues paging against the new offsets", async () => {
    backend.rows = Array.from({ length: 605 }, (_, i) => entry(`file-${i}`));
    await openView("recent");
    await loadMore();
    select(drive.entries[200]);
    await settle();
    drive.detail = { id: "file-200" } as typeof drive.detail;
    const detail = drive.detail;
    backend.rows.unshift(entry("new"));
    const page = deferred();
    backend.offsets = [];
    backend.waitList = (offset) => offset === 200 ? page.promise : Promise.resolve();
    progress("incremental"); progress("idle");
    await settle();
    expect(drive.listLoading).toBe(true);
    expect(shown()[0]).toBe("file-0");
    expect(drive.picked).toEqual(["file-200"]);
    const more = loadMore();
    expect(drive.loadingMore).toBe(true);
    page.resolve();
    await more;
    await settle();
    expect(backend.offsets).toEqual([0, 200, 400]);
    expect(shown()).toEqual(backend.rows.slice(0, 600).map((row) => (row as Entry).id));
    expect(drive.picked).toEqual(["file-200"]);
    expect(drive.pickAnchor).toBe("file-200");
    expect(drive.selectedId).toBe("file-200");
    expect(drive.detail).toEqual(detail);
    expect(drive.listLoading).toBe(false);
  });

  it("keeps a selection and scroll anchor shifted beyond the loaded boundary", async () => {
    backend.rows = Array.from({ length: 605 }, (_, i) => entry(`file-${i}`));
    await openView("recent");
    await loadMore();
    select(drive.entries[399]);
    await settle();
    drive.detail = { id: "file-399" } as typeof drive.detail;
    const detail = drive.detail;
    const anchor = { id: "file-398", offset: 5, top: 200 };
    const save = filesPlace.save, restore = filesPlace.restore;
    const restored = vi.fn();
    filesPlace.save = () => anchor;
    filesPlace.restore = restored;
    try {
      backend.offsets = [];
      backend.rows.unshift(entry("new"));
      progress("incremental"); progress("idle");
      await settle();
      expect(backend.offsets).toEqual([0, 200, 400]);
      expect(shown()).toEqual(backend.rows.slice(0, 600).map((row) => (row as Entry).id));
      expect(drive.picked).toEqual(["file-399"]);
      expect(drive.pickAnchor).toBe("file-399");
      expect(drive.selectedId).toBe("file-399");
      expect(drive.detail).toEqual(detail);
      expect(restored).toHaveBeenCalledWith(anchor);
      expect(drive.offset).toBe(600);
    } finally {
      filesPlace.save = save;
      filesPlace.restore = restore;
    }
  });

  it("continues to a displaced scroll anchor even when the selection is earlier", async () => {
    backend.rows = Array.from({ length: 605 }, (_, i) => entry(`file-${i}`));
    await openView("recent");
    await loadMore();
    select(drive.entries[10]);
    const anchor = { id: "file-399", offset: 0, top: 100 };
    const save = filesPlace.save, restore = filesPlace.restore;
    filesPlace.save = () => anchor;
    filesPlace.restore = vi.fn();
    try {
      backend.offsets = [];
      backend.rows.unshift(entry("new"));
      progress("incremental"); progress("idle");
      await settle();
      expect(backend.offsets).toEqual([0, 200, 400]);
      expect(shown()).toContain("file-399");
      expect(filesPlace.restore).toHaveBeenCalledWith(anchor);
      expect(drive.picked).toEqual(["file-10"]);
    } finally {
      filesPlace.save = save;
      filesPlace.restore = restore;
    }
  });

  it.each([
    { inserted: 450, removed: 450, label: "additions offset by deletions" },
    { inserted: 1201, removed: 0, label: "over 1000 newer files" },
  ])("preserves a shifted selection with $label", async ({ inserted, removed }) => {
    backend.rows = Array.from({ length: 2005 }, (_, i) => entry(`file-${i}`));
    await openView("recent");
    await loadMore();
    select(drive.entries[399]);
    await settle();
    drive.detail = { id: "file-399" } as typeof drive.detail;
    const detail = drive.detail;
    backend.rows.splice(backend.rows.length - removed, removed);
    backend.rows.unshift(...Array.from({ length: inserted }, (_, i) => entry(`new-${i}`)));
    backend.offsets = [];
    progress("incremental"); progress("idle");
    await settle(); await settle(); await nextTick();
    const pages = Math.floor((inserted + 399) / 200) + 1;
    expect(backend.offsets).toEqual(Array.from({ length: pages }, (_, i) => i * 200));
    expect(shown()).toEqual(backend.rows.slice(0, pages * 200).map((row) => (row as Entry).id));
    expect(drive.picked).toEqual(["file-399"]);
    expect(drive.pickAnchor).toBe("file-399");
    expect(drive.selectedId).toBe("file-399");
    expect(drive.detail).toEqual(detail);
  });

  it("cancels an old recent page when the index becomes unavailable", async () => {
    await openView("recent");
    const page = deferred();
    backend.waitList = () => { backend.waitList = null; return page.promise; };
    backend.rows = [entry("obsolete")];
    progress("incremental"); progress("idle");
    await settle();
    drive.indexProgress = { account: "a", ready: false, phase: "full" } as IndexProgress;
    page.resolve();
    await settle();
    expect(shown()).not.toContain("obsolete");
    expect(drive.listLoading).toBe(false);
  });

  it.each(["viewer", "player"] as const)("completes a filtered recent request while %s is open", async (route) => {
    const image = { ...entry("picture"), name: "picture.jpg", category: "image", preview: "image" } as Entry;
    const document = entry("document");
    backend.rows = [image, document];
    await openView("recent");
    backend.acknowledged = [];
    backend.unread.set("a", [1]);
    const page = deferred();
    backend.waitList = () => { backend.waitList = null; return page.promise; };
    ui.category = "image";
    await nextTick();
    expect(drive.listLoading).toBe(true);
    if (route === "viewer") await openViewer(image);
    else {
      select(image);
      player.returnRoute = "files";
      ui.route = "player";
    }
    page.resolve();
    await settle();
    expect(shown()).toEqual(["picture"]);
    expect(drive.picked).toEqual(["picture"]);
    if (route === "viewer") closeViewer();
    else collapsePlayer();
    await settle();
    expect(ui.route).toBe("files");
    expect(ui.category).toBe("image");
    expect(drive.status?.accountId).toBe("a");
    expect(shown()).toEqual(["picture"]);
    expect(drive.picked).toEqual(["picture"]);
    expect(backend.acknowledged).toEqual([]);
  });

  it.each(["viewer", "player"] as const)("preserves a hidden scroll anchor during %s refresh", async (route) => {
    const images = Array.from({ length: 805 }, (_, i) => ({ ...entry(`image-${i}`), name: `image-${i}.jpg`, category: "image", preview: "image" } as Entry));
    backend.rows = images.slice();
    await openView("recent");
    ui.category = "image";
    await settle();
    await loadMore();
    const anchor = { id: "image-399", offset: 12, top: 700 };
    const save = filesPlace.save, restore = filesPlace.restore;
    const restored = vi.fn();
    filesPlace.save = () => ui.route === "files" ? anchor : null;
    filesPlace.restore = restored;
    try {
      if (route === "viewer") await openViewer(images[10]);
      else {
        player.presentation = "bar";
        expandPlayer();
      }
      backend.rows.unshift(...Array.from({ length: 200 }, (_, i) => ({ ...entry(`new-${i}`), category: "image" } as Entry)));
      backend.offsets = [];
      emit("upload:state", task("done", "a", `anchor-${route}`));
      progress("incremental"); progress("idle");
      await settle(); await settle();
      expect(backend.offsets).toEqual([0, 200, 400]);
      expect(shown()).toContain(anchor.id);
      expect(restored).not.toHaveBeenCalled();
      if (route === "viewer") closeViewer();
      else collapsePlayer();
      await nextTick();
      expect(restored).toHaveBeenCalledWith(anchor);
    } finally {
      filesPlace.save = save;
      filesPlace.restore = restore;
    }
  });

  it("retains the latest recent anchor when a detached viewer returns", async () => {
    const images = Array.from({ length: 805 }, (_, i) => ({ ...entry(`image-${i}`), name: `image-${i}.jpg`, category: "image", preview: "image" } as Entry));
    backend.rows = images.slice();
    await openView("recent");
    ui.category = "image";
    await settle();
    await loadMore();
    const anchor = { id: "image-399", offset: 8, top: 500 };
    const save = filesPlace.save, restore = filesPlace.restore;
    const restored = vi.fn();
    filesPlace.save = () => ui.route === "files" ? anchor : null;
    filesPlace.restore = restored;
    try {
      const request = { account: "a", state: { windowId: 10, entry: images[10], siblings: [images[10]], source: "", sort: "name", asc: true, comic: false } } as ViewerReturnRequest;
      await restoreViewer(request, request.state.windowId);
      backend.rows.unshift(...Array.from({ length: 200 }, (_, i) => ({ ...entry(`new-${i}`), category: "image" } as Entry)));
      backend.offsets = [];
      emit("upload:state", task("done", "a", "detached-anchor"));
      progress("incremental"); progress("idle");
      await settle(); await settle();
      expect(backend.offsets).toEqual([0, 200, 400]);
      expect(shown()).toContain(anchor.id);
      expect(restored).not.toHaveBeenCalled();
      closeViewer();
      await nextTick();
      expect(restored).toHaveBeenCalledWith(anchor);
    } finally {
      filesPlace.save = save;
      filesPlace.restore = restore;
    }
  });

  it("retains an existing anchor when a modal hides the list during detached handoff", async () => {
    const image = { ...entry("picture"), name: "picture.jpg", category: "image", preview: "image" } as Entry;
    backend.rows = [image];
    await openView("recent");
    ui.category = "image";
    await settle();
    const anchor = { id: image.id, offset: 5, top: 80 };
    const save = filesPlace.save, restore = filesPlace.restore;
    const restored = vi.fn();
    let obscured = false;
    filesPlace.save = () => ui.route === "files" && !obscured ? anchor : null;
    filesPlace.restore = restored;
    try {
      await openViewer(image);
      closeViewer();
      obscured = true;
      const request = { account: "a", state: { windowId: 11, entry: image, siblings: [image], source: "", sort: "name", asc: true, comic: false } } as ViewerReturnRequest;
      await restoreViewer(request, request.state.windowId);
      emit("upload:state", task("done", "a", "modal-anchor"));
      progress("incremental"); progress("idle");
      await settle();
      obscured = false;
      closeViewer();
      await nextTick();
      expect(restored).toHaveBeenCalledWith(anchor);
    } finally {
      filesPlace.save = save;
      filesPlace.restore = restore;
    }
  });

  it("does not restore an overlay anchor after switching accounts", async () => {
    const image = { ...entry("picture"), name: "picture.jpg", category: "image", preview: "image" } as Entry;
    backend.rows = [image];
    await openView("recent");
    ui.category = "image";
    await settle();
    const anchor = { id: image.id, offset: 12, top: 700 };
    const save = filesPlace.save, restore = filesPlace.restore;
    const restored = vi.fn();
    filesPlace.save = () => ui.route === "files" ? anchor : null;
    filesPlace.restore = restored;
    try {
      await openViewer(image);
      emit("upload:state", task("done", "a", "anchor-account"));
      progress("incremental"); progress("idle");
      await settle();
      drive.status = { accountId: "b", configured: true } as DriveStatus;
      closeViewer();
      await nextTick();
      expect(restored).not.toHaveBeenCalled();
    } finally {
      filesPlace.save = save;
      filesPlace.restore = restore;
    }
  });

  it.each(["viewer", "player"] as const)("atomically refreshes loaded recent pages after upload while %s is open", async (route) => {
    const images = Array.from({ length: 405 }, (_, i) => ({ ...entry(`image-${i}`), name: `image-${i}.jpg`, category: "image", preview: "image" } as Entry));
    backend.rows = images.slice();
    await openView("recent");
    ui.category = "image";
    await settle();
    await loadMore();
    const picked = images[250];
    if (route === "viewer") await openViewer(picked);
    else {
      select(picked);
      player.returnRoute = "files";
      ui.route = "player";
    }
    await settle();
    drive.detail = { id: picked.id } as typeof drive.detail;
    const detail = drive.detail;
    backend.acknowledged = [];
    backend.unread.set("a", [1]);
    backend.rows.unshift({ ...entry("new"), name: "new.jpg", category: "image", preview: "image" } as Entry);
    backend.offsets = [];
    const page = deferred();
    backend.waitList = (offset) => offset === 200 ? page.promise : Promise.resolve();
    emit("upload:state", task("done", "a", `overlay-${route}`));
    progress("incremental"); progress("idle");
    await settle();
    expect(backend.offsets).toEqual([0, 200]);
    expect(shown()).toEqual(images.slice(0, 400).map((row) => row.id));
    expect(drive.picked).toEqual([picked.id]);
    page.resolve();
    await settle();
    expect(shown()).toEqual((backend.rows as Entry[]).slice(0, 400).map((row) => row.id));
    expect(drive.picked).toEqual([picked.id]);
    expect(drive.pickAnchor).toBe(picked.id);
    expect(drive.detail).toEqual(detail);
    expect(backend.acknowledged).toEqual([]);
    if (route === "viewer") closeViewer();
    else collapsePlayer();
    await settle();
    expect(ui.category).toBe("image");
    expect(drive.picked).toEqual([picked.id]);
    expect(drive.entries).toHaveLength(400);
    expect(backend.acknowledged).toEqual([]);
  });

  it("does not reload a recent list behind an unrelated page after an upload", async () => {
    backend.rows = Array.from({ length: 405 }, (_, i) => entry(`file-${i}`));
    await openView("recent");
    await loadMore();
    select(drive.entries[250]);
    ui.route = "settings";
    const before = shown();
    backend.rows.unshift(entry("new"));
    backend.offsets = [];
    backend.acknowledged = [];
    emit("upload:state", task("done", "a", "settings-upload"));
    progress("incremental"); progress("idle");
    await settle();
    expect(backend.offsets).toEqual([]);
    expect(shown()).toEqual(before);
    expect(drive.picked).toEqual(["file-250"]);
    expect(backend.acknowledged).toEqual([]);
  });

  it("discards an overlay refresh if the user moves to an unrelated page", async () => {
    const image = { ...entry("picture"), name: "picture.jpg", category: "image", preview: "image" } as Entry;
    backend.rows = [image];
    await openView("recent");
    ui.category = "image";
    await settle();
    await openViewer(image);
    backend.rows = [{ ...entry("new"), category: "image" }];
    const page = deferred();
    backend.waitList = () => page.promise;
    emit("upload:state", task("done", "a", "depart-upload"));
    progress("incremental"); progress("idle");
    await settle();
    ui.route = "settings";
    page.resolve();
    await settle();
    expect(shown()).toEqual(["picture"]);
    expect(drive.listLoading).toBe(false);
  });

  it("completes a pending plain search behind the viewer without clearing it", async () => {
    const image = { ...entry("picture"), name: "picture.jpg", category: "image", preview: "image" } as Entry;
    backend.rows = [image, entry("document")];
    await openView("recent");
    backend.acknowledged = [];
    const page = deferred();
    backend.waitList = () => { backend.waitList = null; return page.promise; };
    ui.query = "picture";
    await nextTick();
    await vi.advanceTimersByTimeAsync(250);
    await openViewer(image);
    page.resolve();
    await settle();
    closeViewer();
    await settle();
    expect(ui.query).toBe("picture");
    expect(shown()).toEqual(["picture"]);
    expect(drive.picked).toEqual(["picture"]);
    expect(backend.acknowledged).toEqual([]);
  });

  it("keeps advanced search results and selection when returning from the viewer", async () => {
    const image = { ...entry("picture"), name: "picture.jpg", category: "image", preview: "image" } as Entry;
    backend.rows = [image, entry("document")];
    await openView("recent");
    backend.acknowledged = [];
    const result = deferred();
    backend.waitSearch = () => result.promise;
    ui.query = "type:image";
    await nextTick();
    await vi.advanceTimersByTimeAsync(250);
    await openViewer(image);
    result.resolve();
    await settle();
    closeViewer();
    await settle();
    expect(ui.query).toBe("type:image");
    expect(localSearch.result?.hits?.map((row) => row.id)).toEqual(["picture"]);
    expect(drive.picked).toEqual(["picture"]);
    expect(backend.acknowledged).toEqual([]);
  });

  it("drops a filtered overlay request after changing accounts", async () => {
    const image = { ...entry("picture"), name: "picture.jpg", category: "image", preview: "image" } as Entry;
    backend.rows = [image];
    await openView("recent");
    const page = deferred();
    backend.waitList = () => { backend.waitList = null; return page.promise; };
    ui.category = "image";
    await nextTick();
    await openViewer(image);
    drive.status = { accountId: "b", configured: true } as DriveStatus;
    backend.rows = [{ ...entry("b-image"), category: "image" }];
    await reload(true);
    page.resolve();
    await settle();
    closeViewer();
    await settle();
    expect(drive.status?.accountId).toBe("b");
    expect(shown()).toEqual(["b-image"]);
    expect(backend.acknowledged.filter((ack) => ack.account === "b")).toEqual([]);
  });

  it("does not acknowledge twice when a background refresh finishes after viewer return", async () => {
    const image = { ...entry("picture"), name: "picture.jpg", category: "image", preview: "image" } as Entry;
    backend.rows = [image];
    await openView("recent");
    backend.acknowledged = [];
    backend.unread.set("a", [1]);
    const page = deferred();
    backend.waitList = () => { backend.waitList = null; return page.promise; };
    progress("incremental"); progress("idle");
    await settle();
    await openViewer(image);
    closeViewer();
    await settle();
    page.resolve();
    await settle();
    expect(backend.acknowledged).toEqual([{ account: "a", through: 1 }]);
  });

  it("does not acknowledge a background recent refresh hidden behind the viewer", async () => {
    const image = { ...entry("picture"), name: "picture.jpg", category: "image", preview: "image" } as Entry;
    backend.rows = [image];
    await openView("recent");
    backend.acknowledged = [];
    backend.unread.set("a", [1]);
    const page = deferred();
    backend.waitList = () => { backend.waitList = null; return page.promise; };
    progress("incremental"); progress("idle");
    await settle();
    await openViewer(image);
    page.resolve();
    await settle();
    expect(backend.acknowledged).toEqual([]);
    closeViewer();
    await settle();
    expect(backend.acknowledged).toEqual([{ account: "a", through: 1 }]);
  });

  it("keeps the recent first page when only whitespace is entered", async () => {
    const page = deferred();
    backend.waitList = () => page.promise;
    const opening = openView("recent");
    await settle();
    expect(drive.listLoading).toBe(true);
    ui.query = "   ";
    page.resolve();
    await opening;
    await settle();
    expect(shown()).toEqual(["existing"]);
    expect(drive.listLoading).toBe(false);
  });

  it("keeps a pending recent query when its surrounding whitespace changes", async () => {
    await openView("recent");
    ui.query = "existing";
    await nextTick();
    await vi.advanceTimersByTimeAsync(250);
    const page = deferred();
    backend.waitList = () => page.promise;
    const loading = reload(true);
    ui.query = "  existing  ";
    page.resolve();
    expect(await loading).toBe(true);
    expect(shown()).toEqual(["existing"]);
  });

  it("uses the complete recent query and category when checking displaced selections", async () => {
    backend.rows = Array.from({ length: 605 }, (_, i) => ({ ...entry(`file-${i}`), category: "video" }));
    await openView("recent");
    backend.acknowledged = [];
    ui.query = "file";
    ui.category = "video";
    await nextTick();
    await vi.advanceTimersByTimeAsync(250);
    await settle();
    expect(shown()).toEqual((backend.rows as Entry[]).slice(0, 200).map((row) => row.id));
    await loadMore();
    select(drive.entries[399]);
    backend.rows.unshift(...Array.from({ length: 200 }, (_, i) => ({ ...entry(`file-new-${i}`), category: "video" })));
    backend.offsets = [];
    progress("incremental"); progress("idle");
    await settle(); await settle(); await nextTick();
    expect(backend.relevantCalls).toEqual([{ account: "a", ids: ["file-399"], category: "video", query: "file" }]);
    expect(backend.offsets).toEqual([0, 200, 400]);
    expect(drive.picked).toEqual(["file-399"]);
    expect(backend.acknowledged).toEqual([]);
  });

  it("does not read further when a displaced file no longer matches the recent filter", async () => {
    backend.rows = Array.from({ length: 605 }, (_, i) => ({ ...entry(`file-${i}`), category: "video" }));
    await openView("recent");
    ui.query = "file";
    ui.category = "video";
    await nextTick();
    await vi.advanceTimersByTimeAsync(250);
    await settle();
    expect(shown()).toEqual((backend.rows as Entry[]).slice(0, 200).map((row) => row.id));
    await loadMore();
    select(drive.entries[399]);
    backend.rows.splice(399, 1, { ...entry("renamed"), id: "file-399", category: "video" });
    backend.offsets = [];
    progress("incremental"); progress("idle");
    await settle(); await settle(); await nextTick();
    expect(backend.offsets).toEqual([0, 200]);
    expect(backend.relevantCalls).toEqual([{ account: "a", ids: ["file-399"], category: "video", query: "file" }]);
    expect(drive.picked).toEqual([]);
  });

  it("checks missing selected ids in chunks and continues for existing rows", async () => {
    backend.rows = Array.from({ length: 1005 }, (_, i) => entry(`file-${i}`));
    await openView("recent");
    await loadMore();
    drive.picked = drive.entries.slice(100, 400).map((row) => row.id);
    drive.pickAnchor = "file-399";
    backend.rows.unshift(...Array.from({ length: 400 }, (_, i) => entry(`new-${i}`)));
    backend.offsets = [];
    progress("incremental"); progress("idle");
    await settle(); await settle(); await nextTick();
    expect(backend.relevantCalls.map((call) => call.ids.length)).toEqual([200, 100]);
    expect(backend.relevantCalls.every((call) => call.account === "a" && call.category === "all" && call.query === "")).toBe(true);
    expect(backend.offsets).toEqual([0, 200, 400, 600]);
    expect(drive.picked).toEqual(Array.from({ length: 300 }, (_, i) => `file-${i + 100}`));
    expect(drive.pickAnchor).toBe("file-399");
  });

  it.each(["error", "null"])("keeps the old list and selection on identity lookup %s", async (failure) => {
    backend.rows = Array.from({ length: 1005 }, (_, i) => entry(`file-${i}`));
    await openView("recent");
    await loadMore();
    select(drive.entries[399]);
    await settle();
    drive.detail = { id: "file-399" } as typeof drive.detail;
    const detail = drive.detail;
    const before = shown();
    backend.rows.splice(399, 1);
    backend.relevantError = failure === "error";
    backend.relevantNull = failure === "null";
    backend.offsets = [];
    backend.acknowledged = [];
    backend.unread.set("a", [1]);
    progress("incremental"); progress("idle");
    await settle(); await nextTick();
    expect(backend.offsets).toEqual([0, 200]);
    expect(shown()).toEqual(before);
    expect(drive.picked).toEqual(["file-399"]);
    expect(drive.pickAnchor).toBe("file-399");
    expect(drive.detail).toEqual(detail);
    expect(drive.listError).toBe(true);
    expect(backend.acknowledged).toEqual([]);
  });

  it("ignores an identity result after an account switch", async () => {
    backend.rows = Array.from({ length: 605 }, (_, i) => entry(`file-${i}`));
    await openView("recent");
    await loadMore();
    select(drive.entries[399]);
    backend.rows.unshift(entry("new"));
    const result = deferred();
    backend.waitRelevant = () => result.promise;
    progress("incremental"); progress("idle");
    await settle();
    expect(backend.relevantCalls[0].account).toBe("a");
    drive.status = { accountId: "b", configured: true } as DriveStatus;
    backend.rows = [entry("b-file")];
    await reload(true);
    result.resolve();
    await settle();
    expect(shown()).toEqual(["b-file"]);
  });

  it("stops at the loaded boundary when the selected file was deleted", async () => {
    backend.rows = Array.from({ length: 1205 }, (_, i) => entry(`file-${i}`));
    await openView("recent");
    await loadMore();
    select(drive.entries[399]);
    backend.rows.splice(399, 1);
    backend.offsets = [];
    progress("incremental"); progress("idle");
    await settle(); await settle(); await nextTick();
    expect(backend.offsets).toEqual([0, 200]);
    expect(backend.relevantCalls).toEqual([{ account: "a", ids: ["file-399"], category: "all", query: "" }]);
    expect(drive.picked).toEqual([]);
    expect(drive.listLoading).toBe(false);
  });

  it("finishes an in-flight manual page before collecting a background refresh", async () => {
    backend.rows = Array.from({ length: 605 }, (_, i) => entry(`file-${i}`));
    await openView("recent");
    const page = deferred();
    backend.offsets = [];
    backend.waitList = (offset) => offset === 200 ? page.promise : Promise.resolve();
    const more = loadMore();
    await settle();
    backend.rows.unshift(entry("new"));
    progress("incremental"); progress("idle");
    await settle();
    expect(backend.offsets).toEqual([200]);
    backend.waitList = null;
    page.resolve();
    await more;
    await settle();
    expect(backend.offsets).toEqual([200, 0, 200]);
    expect(shown()).toEqual(backend.rows.slice(0, 400).map((row) => (row as Entry).id));
  });

  it("keeps the old list and selection when a later refreshed page fails", async () => {
    backend.rows = Array.from({ length: 405 }, (_, i) => entry(`file-${i}`));
    await openView("recent");
    await loadMore();
    select(drive.entries[200]);
    const old = shown();
    backend.unread.set("a", [1]);
    backend.rows.unshift(entry("new"));
    backend.waitList = async (offset) => { if (offset === 200) throw new Error("offline"); };
    progress("incremental"); progress("idle");
    await settle();
    expect(shown()).toEqual(old);
    expect(drive.picked).toEqual(["file-200"]);
    expect(drive.listError).toBe(true);
    expect(backend.acknowledged.filter((ack) => ack.through === 1)).toEqual([]);
  });

  it("does not let an older unread snapshot replace a later refresh", async () => {
    await openView("recent");
    backend.acknowledged = [];
    backend.unread.set("a", [1]);
    const old = deferred();
    backend.waitUnread = () => { backend.waitUnread = null; return old.promise; };
    backend.rows = [entry("old-result")];
    progress("incremental"); progress("idle");
    await settle();
    backend.unread.set("a", [1, 2]);
    backend.rows = [entry("new-result")];
    progress("incremental"); progress("idle");
    await settle();
    expect(shown()).toEqual(["new-result"]);
    old.resolve();
    await settle();
    expect(shown()).toEqual(["new-result"]);
    expect(backend.acknowledged).toEqual([{ account: "a", through: 2 }]);
  });

  it("shows the listing without acknowledging if the unread query fails", async () => {
    backend.unreadError = true;
    backend.rows = [entry("visible")];
    await openView("recent");
    expect(shown()).toEqual(["visible"]);
    expect(backend.acknowledged).toEqual([]);
    expect(drive.listLoading).toBe(false);
  });

  it("drops an old page after a filter change or account switch", async () => {
    await openView("recent");
    backend.unread.set("a", [1]);
    const page = deferred();
    backend.waitList = () => { backend.waitList = null; return page.promise; };
    backend.rows = [entry("old-account")];
    progress("incremental"); progress("idle");
    await settle();
    ui.category = "video";
    drive.status = { accountId: "b", configured: true } as DriveStatus;
    backend.rows = [{ ...entry("new-account"), category: "video" }];
    await reload();
    page.resolve();
    await settle();
    expect(shown()).toEqual(["new-account"]);
    expect(backend.acknowledged.filter((ack) => ack.through === 1)).toEqual([]);
  });

  it("discards a delayed page when the query changes before its debounce", async () => {
    await openView("recent");
    backend.acknowledged = [];
    backend.unread.set("a", [1]);
    const page = deferred();
    backend.waitList = () => { backend.waitList = null; return page.promise; };
    backend.rows = [entry("obsolete")];
    progress("incremental"); progress("idle");
    await settle();
    ui.query = "other";
    page.resolve();
    await settle();
    expect(shown()).toEqual(["existing"]);
    expect(backend.acknowledged).toEqual([]);
  });

  it("discards a delayed unread snapshot after leaving the recent page", async () => {
    await openView("recent");
    backend.acknowledged = [];
    backend.unread.set("a", [1]);
    const snapshot = deferred();
    backend.waitUnread = () => { backend.waitUnread = null; return snapshot.promise; };
    progress("incremental"); progress("idle");
    await settle();
    backend.rows = [entry("folder")];
    await openView("all");
    snapshot.resolve();
    await settle();
    expect(shown()).toEqual(["folder"]);
    expect(backend.acknowledged).toEqual([]);
  });

  it("acknowledges on widening an info page without mounting a component", async () => {
    setNarrow(true);
    ui.workspace = "info";
    backend.unread.set("a", [7]);
    await openView("recent");
    expect(recentUnread.value).toBe(1);
    expect(backend.acknowledged).toEqual([]);
    setNarrow(false);
    await settle();
    expect(backend.acknowledged).toEqual([{ account: "a", through: 7 }]);
    expect(recentUnread.value).toBe(0);
    expect(ui.workspace).toBe("info");
  });

});
