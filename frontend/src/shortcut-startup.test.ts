import { expect, it, vi } from "vitest";

const backend = vi.hoisted(() => {
  const calls: string[] = [];
  const events = new Map<string, (event?: { data: unknown }) => void>();
  const tasks = vi.fn();
  const service = new Proxy({}, { get: (_, key: string) => async (...args: unknown[]) => {
    calls.push(key);
    if (key === "Status") return { accountId: "a", configured: true };
    if (key === "Accounts") return [{ id: "a", roaming: true }];
    if (key === "SyncPlaybackHistory") return { historyChanged: true };
    if (key === "PlaybackPosition") return { available: true, position: 43, duration: 100, playedAt: "2026-10-22T08:00:00Z" };
    if (key === "PlayShortcut") { expect(args[4]).toBe(43); return 1; }
    if (key === "OpenWindow") return 42;
    if (key === "List") return { entries: [], total: 0 };
    if (key === "Tasks") return tasks(...args);
    return null;
  } });
  return { calls, events, tasks, service };
});
vi.mock("@wailsio/runtime", () => ({
  Events: { On: (name: string, fn: (event?: { data: unknown }) => void) => backend.events.set(name, fn), Emit: async () => false },
  Window: { Get: () => ({}) }, Browser: {}, Clipboard: {}, Dialogs: {},
}));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", () => ({
  DriveService: backend.service, AppearanceService: backend.service, PlayerService: backend.service,
  AppLockService: backend.service, MenuBarService: backend.service, EdgeDockService: backend.service,
  TelemetryService: backend.service, ExternalOpenService: backend.service, NotifyService: backend.service,
}));

it("keeps the workspace dormant after shortcut close and preserves progressive results across repeated wakes", async () => {
  // Exercise the module-load boundary: native page identity is read once.
  document.documentElement.dataset.pkpPage = "1";
  const { bootstrap, currentTasks, workspaceActive, loadTasks, play, player } = await import("./store");
  delete document.documentElement.dataset.pkpPage;
  let unlock!: () => void;
  const startup = bootstrap(new Promise<void>(resolve => { unlock = resolve; }));
  await Promise.resolve();
  expect(backend.calls).not.toContain("Accounts");
  unlock();
  await startup;
  const movie = { id: "movie", account: "a", category: "video", name: "Movie.mp4", parentId: "", shortcut: true } as Parameters<typeof play>[0];
  expect(await play(movie)).toBe("opened");
  expect(backend.calls).toContain("SyncPlaybackHistory");
  expect(backend.calls.indexOf("SyncPlaybackHistory")).toBeLessThan(backend.calls.indexOf("PlaybackPosition"));
  expect(backend.calls).not.toContain("SyncPersonal");
  backend.events.get("player:window-closed")!({ data: 42 });
  await vi.waitFor(() => expect(player.presentation).toBe("off"));
  expect(backend.calls).toContain("StopPlayback");
  expect(backend.calls).not.toContain("Open");
  expect(backend.calls).not.toContain("Quit");
  expect(backend.calls.filter(name => /^(Pause|Stop|Cancel).*(Upload|Download|Sync)/.test(name))).toEqual([]);
  const reads = ["List", "Quota", "UploadSnapshot", "Downloads", "IndexProgress", "RecentPlays", "Profile", "Arrivals", "Tasks"];
  expect(backend.calls.filter(name => reads.includes(name))).toEqual([]);
  expect(workspaceActive.value).toBe(false);
  let finish!: (page: unknown) => void;
  const second = new Promise(resolve => { finish = resolve; });
  backend.tasks.mockResolvedValueOnce({ tasks: [{ id: "one" }], nextPageToken: "p2" }).mockReturnValueOnce(second);
  const wake = backend.events.get("menubar:open")!;
  wake({ data: 0 });
  await vi.waitFor(() => expect(backend.tasks).toHaveBeenCalledWith("a", "p2"));
  expect(currentTasks.value.map(t => t.id)).toEqual(["one"]);
  wake({ data: 0 });
  finish({ tasks: [{ id: "two" }], nextPageToken: "" });
  await loadTasks();
  expect(currentTasks.value.map(t => t.id)).toEqual(["one", "two"]);
  for (const read of reads) expect(backend.calls.filter(name => name === read), read).toHaveLength(read === "Tasks" ? 2 : 1);
});
