import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { Account, DriveStatus, DupCopy, DupGroup, DupQuery, IndexProgress, RemoveReport } from "../bindings/github.com/tonyflux/pkp/internal/services";

const backend = vi.hoisted(() => ({
  listeners: new Map<string, (event: { data: unknown }) => void>(),
  groups: [] as DupGroup[],
  queries: [] as Array<{ account: string; query: DupQuery }>,
  removals: [] as Array<{ account: string; ids: string[]; permanent: boolean }>,
  onScan: null as null | ((query: DupQuery) => Promise<void>),
  onRemove: null as null | ((ids: string[]) => Promise<RemoveReport>),
  onStop: null as null | (() => Promise<void>),
  stops: 0,
}));

vi.mock("@wailsio/runtime", () => ({
  Events: { On: (name: string, handler: (event: { data: unknown }) => void) => { backend.listeners.set(name, handler); return () => {}; }, Emit: async () => false },
  Window: { Get: () => ({}) }, Browser: {}, Clipboard: {}, Dialogs: {},
}));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", () => {
  const service = new Proxy({}, { get: (_target, method) => async (...args: unknown[]) => {
    if (method === "Status") return { configured: false, accountId: "a" };
    if (method === "ScanDuplicates") {
      const [account, query] = args as [string, DupQuery];
      backend.queries.push({ account, query: { ...query } });
      await backend.onScan?.(query);
      const groups = backend.groups.filter((g) => g.count > 1 && g.size >= query.minSize && (!query.sameFolder || g.sameFolder));
      return {
        groups: groups.slice(query.offset, query.offset + query.limit), total: groups.length,
        copies: groups.reduce((n, g) => n + g.waste / g.size, 0), waste: groups.reduce((n, g) => n + g.waste, 0),
        offset: query.offset, small: 0, smallWaste: 0, syncedAt: "2026-12-10T00:00:00Z",
      };
    }
    if (method === "RemoveDuplicates") {
      const [account, ids, permanent] = args as [string, string[], boolean];
      backend.removals.push({ account, ids: [...ids], permanent });
      return backend.onRemove!(ids);
    }
    if (method === "StopRemove") { backend.stops++; return backend.onStop?.(); }
    if (method === "ScanEmptyFolders") return { folders: [], total: 0, syncedAt: "" };
    if (method === "RemoveEmptyFolders") return { removed: args[1], failed: [], freed: 0, stopped: false };
    return null;
  } });
  return Object.fromEntries([
    "AppLockService", "AppearanceService", "DriveService", "EdgeDockService", "ExternalOpenService", "MenuBarService",
    "NotifyService", "PlayerService", "TelemetryService",
  ].map((name) => [name, service]));
});

import {
  accounts, bootstrap, cleanup, closeCleanupConfirm, drive, dupLock, dupSelection, enterCleanupTab, keepDupCopy,
  openCleanupConfirm, removeDuplicates, removeEmptyFolders, scanDuplicates, setCleanupPermanent,
  setDupMinSize, setDupSameFolder, stopCleanup, toggleDupCopy,
} from "./store";
import { dismissFileTask, enqueueFileTask, fileTasks, settleFileTask, stopFileTask, taskCounts } from "./filetasks";

function recount(g: DupGroup): DupGroup {
  const copies = g.copies ?? [];
  g.count = copies.length;
  g.waste = g.size * Math.max(0, copies.length - Math.max(1, copies.filter((c) => c.starred).length));
  return g;
}
function group(id: string, copies = 2, size = 10, stars = 0): DupGroup {
  return recount({
    hash: id, name: id, category: "other", thumbnail: "", size, count: copies, waste: 0, sameFolder: true,
    copies: Array.from({ length: copies }, (_, i) => ({
      id: `${id}-${i}`, name: `${id}-${i}.txt`, size, keep: i === 0, starred: i < stars,
      parentId: "folder", path: "folder", depth: 1, played: false, createdTime: "", modifiedTime: "",
    } as DupCopy)),
  });
}
function removeIDs(ids: string[]): RemoveReport {
  const removed = new Set(ids);
  for (const g of backend.groups) {
    g.copies = (g.copies ?? []).filter((c) => !removed.has(c.id));
    recount(g);
  }
  return { removed: ids, failed: [], freed: ids.length * 10, stopped: false };
}
function gate() {
  let resolve!: () => void;
  // TypeScript 4.9 has no Promise.withResolvers declaration.
  const promise = new Promise<void>((done) => { resolve = done; });
  return { promise, resolve };
}
const tick = async () => { for (let i = 0; i < 20; i++) await Promise.resolve(); };
const sentIDs = () => backend.removals.flatMap((call) => call.ids);
const currentTask = () => fileTasks.items.find((task) => task.id === cleanup.taskId)!;

beforeAll(async () => { await bootstrap(); });
beforeEach(async () => {
  vi.useFakeTimers();
  backend.groups = [group("one")];
  backend.queries = [];
  backend.removals = [];
  backend.stops = 0;
  backend.onScan = null;
  backend.onStop = null;
  backend.onRemove = async (ids) => removeIDs(ids);
  drive.status = { configured: true, accountId: "a" } as DriveStatus;
  drive.indexProgress = { account: "a", ready: true, phase: "idle" } as IndexProgress;
  accounts.list = [{ id: "a", label: "Account A", login: "", nickname: "", avatar: "", current: true, needsPassword: false, usedAt: "", aiConsent: false, aiContentConsent: false } satisfies Account];
  cleanup.running = "";
  cleanup.confirming = "";
  cleanup.account = "";
  cleanup.minSize = 0;
  cleanup.tab = "dup";
  await scanDuplicates();
});
afterEach(() => {
  closeCleanupConfirm();
  backend.onScan = null;
  backend.onRemove = null;
  backend.onStop = null;
  for (const task of [...fileTasks.items]) dismissFileTask(task.id);
  vi.clearAllTimers();
  vi.useRealTimers();
});

describe("cleanup of all scan results", () => {
  it("prepares every result page before confirmation and deletes unvisited groups", async () => {
    backend.groups = Array.from({ length: 501 }, (_, i) => group(`g${i}`));
    await scanDuplicates();
    expect(cleanup.dup.page!.groups).toHaveLength(50);
    expect(dupSelection.value).toEqual({ count: 501, bytes: 5010 });
    await openCleanupConfirm("dup");
    expect(backend.removals).toEqual([]);
    expect(backend.queries.slice(-2).map(({ query }) => query.offset)).toEqual([0, 500]);
    expect(cleanup.dup.plan!.entries.map((copy) => copy.id)).toEqual(backend.groups.map((g) => `${g.hash}-1`));
    await removeDuplicates();
    expect(sentIDs()).toEqual(Array.from({ length: 501 }, (_, i) => `g${i}-1`));
    expect(cleanup.dup.receipt).toMatchObject({ removed: 501, failed: [], bytes: 5010, remaining: { count: 0, bytes: 0 } });
    expect(backend.groups.every((g) => g.copies?.[0].id === `${g.hash}-0` && g.count === 1)).toBe(true);
  });

  it("preserves starred files and manual keeps across pages and filters", async () => {
    backend.groups = Array.from({ length: 51 }, (_, i) => group(`g${i}`));
    backend.groups[0] = group("protected", 4, 10, 2);
    backend.groups[50] = group("manual", 3);
    await scanDuplicates();
    const protectedGroup = cleanup.dup.page!.groups[0];
    expect(dupLock(protectedGroup, "protected-1")).toBe("星标文件不能删除");
    keepDupCopy(protectedGroup, "protected-2");
    await scanDuplicates(50);
    const manual = cleanup.dup.page!.groups[0];
    keepDupCopy(manual, "manual-2");
    expect(dupLock(manual, "manual-2")).toBe("每组至少保留一份");
    toggleDupCopy(manual, "manual-1", false);
    setDupSameFolder(true);
    await tick();
    setDupMinSize(1);
    await tick();
    expect(dupSelection.value).toEqual({ count: 51, bytes: 510 });
    await openCleanupConfirm("dup");
    expect(cleanup.dup.plan!.entries).toHaveLength(51);
    await removeDuplicates();
    expect(sentIDs()).not.toContain("protected-0");
    expect(sentIDs()).not.toContain("protected-1");
    expect(sentIDs()).not.toContain("protected-2");
    expect(sentIDs()).not.toContain("manual-1");
    expect(sentIDs()).not.toContain("manual-2");
    expect(sentIDs()).toContain("manual-0");
    expect(cleanup.dup.receipt!.remaining).toEqual({ count: 0, bytes: 0 });
  });

  it("never removes files or new copies added after the confirmation snapshot", async () => {
    await openCleanupConfirm("dup");
    const plan = cleanup.dup.plan!;
    backend.groups[0].copies!.push({ ...backend.groups[0].copies![1], id: "later-copy" });
    recount(backend.groups[0]);
    backend.groups.push(group("later-group"));
    await removeDuplicates();
    expect(sentIDs()).toEqual(plan.entries.map((copy) => copy.id));
    expect(sentIDs()).toEqual(["one-1"]);
    expect(cleanup.dup.receipt!.remaining).toEqual({ count: 2, bytes: 20 });
  });

  it("handles more than 5000 selected files and keeps progress cumulative across chunks", async () => {
    backend.groups = [group("many", 6002)];
    await scanDuplicates();
    await openCleanupConfirm("dup");
    expect(cleanup.dup.plan!.entries).toHaveLength(6001);
    let cumulative = 0;
    let progress = { done: 0, total: 0 };
    backend.onRemove = async (ids) => {
      if (backend.removals.length === 2) {
        backend.listeners.get("drive:remove")!({ data: { account: "a", done: 100, total: ids.length, phase: "trash" } });
        cumulative = currentTask().processed;
        progress = { ...cleanup.progress };
      }
      return removeIDs(ids);
    };
    await removeDuplicates();
    expect(backend.removals.map((call) => call.ids.length)).toEqual([5000, 1001]);
    expect(cumulative).toBe(5100);
    expect(progress).toMatchObject({ done: 5100, total: 6001 });
    expect(new Set(sentIDs()).size).toBe(6001);
    expect(cleanup.dup.receipt).toMatchObject({ removed: 6001, remaining: { count: 0, bytes: 0 } });
    expect(taskCounts(currentTask())).toMatchObject({ done: 6001, unknown: 0, unprocessed: 0 });
  });

  it("stops after the in-flight chunk without submitting the remaining snapshot", async () => {
    backend.groups = [group("many", 6002)];
    await scanDuplicates();
    await openCleanupConfirm("dup");
    const held = gate();
    backend.onRemove = async (ids) => { await held.promise; return removeIDs(ids); };
    const work = removeDuplicates();
    try {
      await tick();
      stopCleanup();
      await tick();
      expect(backend.stops).toBe(1);
    } finally {
      held.resolve();
      await work;
    }
    expect(backend.removals).toHaveLength(1);
    expect(cleanup.dup.receipt).toMatchObject({ removed: 5000, failed: [], stopped: true, remaining: { count: 1001, bytes: 10010 } });
    expect(taskCounts(currentTask())).toMatchObject({ done: 5000, unprocessed: 1001, unknown: 0 });
  });

  it("does not start a later chunk when stopping the current batch fails", async () => {
    backend.groups = [group("many", 6002)];
    await scanDuplicates();
    await openCleanupConfirm("dup");
    const held = gate();
    backend.onRemove = async (ids) => { await held.promise; return removeIDs(ids); };
    backend.onStop = async () => { throw new Error("stop reply lost"); };
    const work = removeDuplicates();
    try {
      await tick();
      stopCleanup();
      await tick();
    } finally {
      held.resolve();
      await work;
    }
    expect(backend.removals).toHaveLength(1);
    expect(cleanup.dup.receipt).toMatchObject({ removed: 5000, stopped: true, remaining: { count: 1001, bytes: 10010 } });
  });

  it("honours a failed stop request from the background task panel", async () => {
    backend.groups = [group("many", 6002)];
    await scanDuplicates();
    await openCleanupConfirm("dup");
    const held = gate();
    backend.onRemove = async (ids) => { await held.promise; return removeIDs(ids); };
    backend.onStop = async () => { throw new Error("stop reply lost"); };
    const work = removeDuplicates();
    try {
      await tick();
      await stopFileTask(cleanup.taskId);
    } finally {
      held.resolve();
      await work;
    }
    expect(backend.removals).toHaveLength(1);
    expect(cleanup.dup.receipt).toMatchObject({ removed: 5000, stopped: true, remaining: { count: 1001, bytes: 10010 } });
  });

  it("keeps failures in the remaining amount instead of reporting a full cleanup", async () => {
    backend.groups = [group("three", 3)];
    await scanDuplicates();
    await openCleanupConfirm("dup");
    backend.onRemove = async ([first, failed]) => ({ ...removeIDs([first]), failed: [{ id: failed, name: failed, error: "permission denied", state: "failed" }] });
    await removeDuplicates();
    expect(cleanup.dup.receipt).toMatchObject({ removed: 1, bytes: 10, failed: [{ id: "three-2", state: "failed" }], remaining: { count: 1, bytes: 10 } });
    expect(currentTask().phase).toBe("partial");
  });

  it("does not replay an ambiguous chunk and still settles later chunks", async () => {
    backend.groups = [group("many", 5003)];
    await scanDuplicates();
    await openCleanupConfirm("dup");
    backend.onRemove = async (ids) => {
      if (backend.removals.length === 1) throw new Error("reply lost");
      return removeIDs(ids);
    };
    await removeDuplicates();
    expect(backend.removals.map((call) => call.ids.length)).toEqual([5000, 2]);
    expect(cleanup.dup.receipt!.removed).toBe(2);
    expect(cleanup.dup.receipt!.failed).toHaveLength(5000);
    expect(cleanup.dup.receipt!.failed.every((item) => item.state === "unknown")).toBe(true);
    expect(cleanup.dup.receipt!.remaining).toEqual({ count: 5000, bytes: 50000 });
  });

  it("uses trash by default and freezes an explicitly confirmed permanent method", async () => {
    expect(cleanup.permanent).toBe(false);
    setCleanupPermanent(true);
    await openCleanupConfirm("dup");
    expect(cleanup.dup.plan!.permanent).toBe(true);
    setCleanupPermanent(false);
    await removeDuplicates();
    expect(backend.removals[0].permanent).toBe(true);
  });

  it("never opens a partial plan when preparing a later page fails", async () => {
    backend.groups = Array.from({ length: 501 }, (_, i) => group(`g${i}`));
    await scanDuplicates();
    backend.onScan = async (query) => { if (query.offset === 500) throw new Error("index read failed"); };
    await openCleanupConfirm("dup");
    expect(cleanup.confirming).toBe("");
    expect(cleanup.dup.plan).toBeNull();
    expect(cleanup.dup.preparing).toBe(false);
    expect(cleanup.dup.error).toBe("发生了意外错误");
    await removeDuplicates();
    expect(backend.removals).toEqual([]);
  });

  it("cancels a preparation on leaving and never opens its delayed confirmation", async () => {
    const held = gate();
    backend.onScan = async () => { await held.promise; };
    const preparing = openCleanupConfirm("dup");
    expect(cleanup.dup.preparing).toBe(true);
    closeCleanupConfirm();
    held.resolve();
    await preparing;
    expect(cleanup.confirming).toBe("");
    expect(cleanup.dup.plan).toBeNull();
    expect(backend.removals).toEqual([]);
  });

  it("switches accounts while preparing without exposing the old account's plan", async () => {
    const held = gate();
    backend.onScan = async () => { await held.promise; };
    const preparing = openCleanupConfirm("dup");
    drive.status = { configured: true, accountId: "b" } as DriveStatus;
    enterCleanupTab("empty");
    held.resolve();
    await preparing;
    expect(cleanup.account).toBe("b");
    expect(cleanup.confirming).toBe("");
    expect(cleanup.dup.plan).toBeNull();
    expect(backend.removals).toEqual([]);
  });

  it("does not present a failed remaining-space refresh as zero remaining", async () => {
    await openCleanupConfirm("dup");
    backend.onRemove = async (ids) => {
      const result = removeIDs(ids);
      backend.onScan = async () => { throw new Error("refresh failed"); };
      return result;
    };
    await removeDuplicates();
    expect(cleanup.dup.stage).toBe("receipt");
    expect(cleanup.dup.receipt).toMatchObject({ removed: 1, remaining: null });
    expect(cleanup.dup.error).toBe("发生了意外错误");
  });

  it("can stop a queued full cleanup before any IDs are sent", async () => {
    const held = gate();
    const earlier = enqueueFileTask({
      account: "a", accountName: "A", action: "star", label: "earlier", items: [{ id: "other", name: "other" }],
      errorText: String, run: async (task) => { await held.promise; settleFileTask(task, [{ id: "other", state: "done" }]); },
    });
    await openCleanupConfirm("dup");
    const work = removeDuplicates();
    stopCleanup();
    await work;
    held.resolve();
    await earlier.finished;
    expect(backend.removals).toEqual([]);
    expect(cleanup.dup.receipt).toMatchObject({ removed: 0, failed: [], stopped: true, remaining: { count: 1, bytes: 10 } });
  });

  it("keeps empty-folder removal on its existing confirmation path", async () => {
    cleanup.empty.page = { folders: [{ id: "empty", name: "empty", nested: 0 }], total: 1 } as typeof cleanup.empty.page;
    cleanup.empty.picked = { empty: true };
    await openCleanupConfirm("empty");
    await removeEmptyFolders();
    expect(cleanup.empty.receipt).toMatchObject({ permanent: false, removed: 1, failed: [], remaining: null });
    expect(cleanup.empty.page!.folders).toEqual([]);
  });
});
