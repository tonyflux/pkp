import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { createApp, h, nextTick, type App } from "vue";
import type { Account, DriveStatus } from "../bindings/github.com/tonyflux/pkp/internal/services";

const backend = vi.hoisted(() => ({
  IncompleteTasks: vi.fn(), ActiveTasks: vi.fn(), Tasks: vi.fn(), RequestSync: vi.fn(),
  AddOfflineTasks: vi.fn(), RemoveTasks: vi.fn(), PreviewLink: vi.fn(),
  Status: vi.fn(), Accounts: vi.fn(), List: vi.fn(),
  DownloadSnapshot: vi.fn(), UploadSnapshot: vi.fn(),
}));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", async (original) => ({
  ...await original<Record<string, unknown>>(),
  DriveService: new Proxy(backend, { get: (target, name) => Reflect.get(target, name) ?? (async () => null) }),
}));

import AccountDialogs from "./components/AccountDialogs.vue";
import AssistantLinkPreviews from "./components/AssistantLinkPreviews.vue";
import PanelOverview from "./components/PanelOverview.vue";
import TransfersView from "./components/TransfersView.vue";
import { accounts, activeTaskCount, addOffline, cloudOf, currentIncompleteTasks, currentTasks, drive, linkCloudStatus, loadAccounts, loadIncompleteTasks, loadTasks, removeTask, transferFocus, transfers, ui, useBackgroundCleanup, useTaskHistory } from "./store";
import { fromTask } from "./transfers";

const hash = "DEADBEEF".repeat(5);
const url = `magnet:?xt=urn:btih:${hash}`;
const base = { account: "a", savedTo: "", fileSize: 100, fileId: "", category: "other", errorDetail: "", message: "", updatedTime: "", createdTime: "", progress: 0 };
const running = { ...base, id: "moving", name: "Saving", phase: "PHASE_TYPE_RUNNING", progress: 10, hash };
const failed = { ...base, id: "failure", name: "Failed", phase: "PHASE_TYPE_ERROR", message: "timeout" };
const complete = { ...base, id: "done", name: "Historical", phase: "PHASE_TYPE_COMPLETE", fileId: "saved", hash };
const page = (...tasks: unknown[]) => ({ tasks, nextPageToken: "", expiresIn: 4 });
const defer = (Promise as PromiseConstructor & {
  withResolvers(): { promise: Promise<unknown>; resolve: (page: unknown) => void };
}).withResolvers.bind(Promise);
let app: App | undefined;

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.resetAllMocks();
  backend.RequestSync.mockResolvedValue(undefined);
  accounts.list = ["a", "b"].map(id => ({ id, label: id, login: `${id}@example.com` } as Account));
  accounts.dialog = null;
  drive.status = { accountId: "a", configured: true } as DriveStatus;
  transfers.cloud = {};
  drive.uploads = [];
  drive.downloads = [];
  ui.route = "files";
});

afterEach(() => {
  app?.unmount();
  app = undefined;
  document.body.replaceChildren();
  vi.clearAllTimers();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("activates another account without fetching its history or showing late rows from the previous one", async () => {
  backend.Status.mockResolvedValue({ accountId: "b", configured: true });
  backend.Accounts.mockResolvedValue(accounts.list);
  backend.List.mockResolvedValue({ entries: [], total: 0 });
  const late = defer();
  backend.IncompleteTasks.mockReturnValueOnce(late.promise).mockResolvedValueOnce(page({ ...failed, account: "b" }));
  const first = loadIncompleteTasks();
  await loadAccounts();
  late.resolve(page(running));
  await first;
  expect(backend.IncompleteTasks).toHaveBeenLastCalledWith("b");
  expect(backend.Tasks).not.toHaveBeenCalled();
  expect(currentTasks.value.map(task => task.account)).toEqual(["b"]);
  expect(activeTaskCount.value).toBe(0);
});

it("polls only moving rows and syncs a completion without opening history on the file page", async () => {
  const paused = { ...running, id: "paused", phase: "PHASE_TYPE_PAUSED" };
  const pending = { ...running, id: "waiting", phase: "PHASE_TYPE_PENDING" };
  backend.IncompleteTasks.mockResolvedValueOnce(page(running, failed, pending, paused)).mockResolvedValueOnce(page(failed, paused));
  backend.ActiveTasks.mockResolvedValueOnce(page({ ...running, progress: 61 }, pending)).mockResolvedValueOnce(page());
  await loadIncompleteTasks();
  app = createApp(PanelOverview);
  app.mount(document.body);
  expect(activeTaskCount.value).toBe(3);
  expect(document.querySelector("#ov-active .badge")?.textContent).toBe("3");
  expect(document.querySelector(".attention")?.textContent).toContain("1 项需要处理");
  await vi.advanceTimersByTimeAsync(4000);
  expect(document.querySelector("[role=progressbar]")?.getAttribute("aria-valuenow")).toBe("61");
  await vi.advanceTimersByTimeAsync(16000);
  expect(backend.ActiveTasks).toHaveBeenCalledTimes(2);
  expect(backend.RequestSync).toHaveBeenCalledWith("a");
  expect(currentIncompleteTasks.value.map(task => task.id)).toEqual(["failure", "paused"]);
  expect(activeTaskCount.value).toBe(1);
  expect(backend.Tasks).not.toHaveBeenCalled();
});

it("checks another account's removal warning without loading completed rows or changing the active badge", async () => {
  backend.IncompleteTasks.mockResolvedValueOnce(page({ ...running, account: "b" }, { ...failed, account: "b" }));
  accounts.dialog = { kind: "remove", account: "b" };
  app = createApp(AccountDialogs);
  app.mount(document.body.appendChild(document.createElement("div")));
  await vi.advanceTimersByTimeAsync(0);
  expect(document.querySelector(".account-scrim [role=status]")?.textContent).toContain("仍有 1 个云添加任务");
  expect(backend.IncompleteTasks).toHaveBeenCalledWith("b");
  expect(backend.Tasks).not.toHaveBeenCalled();
  expect(activeTaskCount.value).toBe(0);
});

it("syncs a completion discovered by a foreground refresh even when a stale poll arrives later", async () => {
  const old = defer();
  backend.IncompleteTasks.mockResolvedValueOnce(page(running));
  backend.ActiveTasks.mockReturnValueOnce(old.promise);
  backend.Tasks.mockResolvedValueOnce(page({ ...complete, id: running.id }));
  await loadIncompleteTasks();
  await vi.advanceTimersByTimeAsync(4000);
  await loadTasks();
  old.resolve(page(running));
  await vi.advanceTimersByTimeAsync(12000);
  expect(backend.RequestSync).toHaveBeenCalledWith("a");
  expect(linkCloudStatus(url)).toMatchObject({ state: "done", fileId: "saved" });
  expect(backend.ActiveTasks).toHaveBeenCalledTimes(1);
  expect(activeTaskCount.value).toBe(0);
});

it("shares a demand walk between link cards, follows a completion, and keeps completed history after a summary refresh", async () => {
  backend.PreviewLink.mockResolvedValue({ name: "Movie", screenshots: [] });
  backend.Tasks.mockResolvedValueOnce(page(running)).mockResolvedValueOnce(page({ ...complete, id: running.id }));
  backend.ActiveTasks.mockResolvedValueOnce(page());
  app = createApp({ render: () => [h(AssistantLinkPreviews, { links: [url] }), h(AssistantLinkPreviews, { links: [url] })] });
  app.mount(document.body);
  await vi.advanceTimersByTimeAsync(0);
  expect(document.querySelectorAll(".task-active")).toHaveLength(2);
  await vi.advanceTimersByTimeAsync(4000);
  expect(document.querySelectorAll(".task-done")).toHaveLength(2);
  expect(backend.Tasks).toHaveBeenCalledTimes(2);
  app.unmount();
  app = undefined;
  backend.IncompleteTasks.mockResolvedValueOnce(page(failed));
  await loadIncompleteTasks();
  expect(linkCloudStatus(url)).toMatchObject({ state: "done", fileId: "saved" });
  expect(currentIncompleteTasks.value.map(task => task.id)).toEqual(["failure"]);
  expect(backend.Tasks).toHaveBeenCalledTimes(2);
});

it("retains a later-page failure while opening history and exposes completed rows to search and details", async () => {
  backend.IncompleteTasks.mockResolvedValueOnce(page(running, failed));
  await loadIncompleteTasks();
  const last = defer();
  backend.Tasks.mockResolvedValueOnce({ ...page(running, complete), nextPageToken: "more" }).mockReturnValueOnce(last.promise);
  ui.route = "transfers";
  transferFocus.source = "upload";
  app = createApp(TransfersView);
  app.mount(document.body);
  await nextTick();
  expect(backend.Tasks).not.toHaveBeenCalled();
  document.querySelector<HTMLButtonElement>("[role=tab]")!.click();
  await vi.advanceTimersByTimeAsync(0);
  expect(document.querySelectorAll("[data-row]")).toHaveLength(3);
  expect(document.querySelector('[data-row="cloud:a:failure"]')).not.toBeNull();
  const history = loadTasks();
  last.resolve(page(complete, failed));
  await history;
  ui.transferQuery = "historical";
  await nextTick();
  expect(document.querySelectorAll("[data-row]")).toHaveLength(1);
  document.querySelector<HTMLElement>('[data-row="cloud:a:done"]')!.click();
  await nextTick();
  expect(document.querySelector(".detail h2")?.textContent).toBe(complete.name);
  expect(backend.Tasks).toHaveBeenCalledTimes(2);
});

it("opens completed local records on demand, releases late history, and keeps paused and failed rows on leaving", async () => {
  const held = defer();
  const photo = { ...base, state: "done", name: "Past.jpg", id: "u1", size: 100, revision: 1, path: "", error: "" };
  const movie = { ...photo, id: "d1", name: "Past.mkv" };
  backend.Tasks.mockResolvedValue(page());
  backend.UploadSnapshot.mockResolvedValue({ revision: 2, tasks: [photo, { ...photo, id: "u2", state: "failed" }] });
  backend.DownloadSnapshot.mockReturnValueOnce(held.promise);
  ui.route = "transfers";
  transferFocus.source = "cloud";
  app = createApp(TransfersView);
  app.mount(document.body);
  await vi.advanceTimersByTimeAsync(0);
  const tabs = document.querySelectorAll<HTMLButtonElement>("[role=tab]");
  expect(backend.UploadSnapshot).not.toHaveBeenCalled();
  expect(backend.DownloadSnapshot).not.toHaveBeenCalled();
  tabs[1].click();
  await vi.advanceTimersByTimeAsync(0);
  expect(backend.DownloadSnapshot).not.toHaveBeenCalled();
  document.querySelector<HTMLElement>('[data-row="upload:a:u1"]')!.click();
  await nextTick();
  expect(document.querySelector(".detail h2")?.textContent).toBe("Past.jpg");
  tabs[2].click();
  await nextTick();
  expect(document.querySelector(".ghosts")).not.toBeNull();
  tabs[1].click();
  await nextTick();
  expect(document.querySelector('[data-row="upload:a:u1"]')).not.toBeNull();
  expect(backend.UploadSnapshot).toHaveBeenCalledTimes(1);
  app.unmount();
  app = undefined;
  held.resolve({ revision: 3, tasks: [movie, { ...movie, id: "d2", state: "paused" }] });
  await vi.advanceTimersByTimeAsync(0);
  expect(drive.uploads.map(row => row.id)).toEqual(["u2"]);
  expect(drive.downloads.map(row => row.id)).toEqual(["d2"]);
});

it("reclaims only idle cloud history when WebKit resumes after suspending the hidden timer", async () => {
  const visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
  const inB = { ...complete, account: "b" };
  backend.Tasks.mockResolvedValueOnce(page(complete, failed)).mockResolvedValueOnce(page(inB));
  app = createApp({ setup() { useBackgroundCleanup(); useTaskHistory(() => "current"); }, render: () => null });
  app.mount(document.body);
  try {
    await loadTasks(false, "b");
    await vi.advanceTimersByTimeAsync(0);
    visibility.mockReturnValue("hidden");
    document.dispatchEvent(new Event("visibilitychange"));
    vi.setSystemTime(Date.now() + 120_000);
    visibility.mockReturnValue("visible");
    document.dispatchEvent(new Event("visibilitychange"));
    expect(cloudOf("b").tasks).toEqual([]);
    expect(currentTasks.value).toEqual([complete, failed]);
    app.unmount();
    app = undefined;
    backend.Tasks.mockResolvedValueOnce(page(inB));
    await loadTasks(false, "b");
    accounts.list[1].needsPassword = true;
    app = createApp({ setup: useBackgroundCleanup, render: () => null });
    app.mount(document.body);
    visibility.mockReturnValue("hidden");
    document.dispatchEvent(new Event("visibilitychange"));
    await vi.advanceTimersByTimeAsync(61_000);
    expect(currentTasks.value).toEqual([failed]);
    expect(cloudOf("b").tasks).toEqual([inB]);
    expect(currentIncompleteTasks.value).toEqual([failed]);
  } finally { visibility.mockRestore(); }
});

it("loads only the newly included account and drops late history after that account is removed", async () => {
  const late = defer();
  backend.Tasks.mockResolvedValueOnce(page(complete)).mockReturnValueOnce(late.promise);
  ui.route = "transfers";
  app = createApp(TransfersView);
  app.mount(document.body);
  await vi.advanceTimersByTimeAsync(0);
  document.querySelectorAll<HTMLButtonElement>(".scope button")[1].click();
  await nextTick();
  const read = loadTasks(false, "b");
  expect(backend.Tasks.mock.calls).toEqual([["a", ""], ["b", ""]]);
  backend.Status.mockResolvedValue(drive.status);
  backend.Accounts.mockResolvedValue([accounts.list[0]]);
  await loadAccounts();
  late.resolve(page({ ...complete, account: "b", name: "Removed account" }));
  await read;
  await nextTick();
  expect(cloudOf("b").tasks).toEqual([]);
  expect(document.querySelectorAll("[data-row]")).toHaveLength(1);
  expect(document.querySelector("[data-row]")?.textContent).toContain(complete.name);
});

it("does not let an old filtered snapshot undo a removal or hide an add while changing accounts", async () => {
  backend.IncompleteTasks.mockResolvedValueOnce(page(failed));
  await loadIncompleteTasks();
  const old = defer();
  backend.IncompleteTasks.mockReturnValueOnce(old.promise).mockResolvedValueOnce(page(running));
  const refreshing = loadIncompleteTasks();
  backend.RemoveTasks.mockResolvedValueOnce(undefined);
  await removeTask(fromTask(currentTasks.value[0]), false);
  backend.AddOfflineTasks.mockResolvedValueOnce([{ ok: true, taskId: running.id, url: "http://example.com/other" }]);
  await addOffline(["http://example.com/other"], "");
  drive.status = { accountId: "b", configured: true } as DriveStatus;
  old.resolve(page(failed));
  await refreshing;
  expect(currentTasks.value).toEqual([]);
  expect(cloudOf("a").tasks.map(task => task.id)).toEqual(["moving"]);
  expect(backend.IncompleteTasks).toHaveBeenLastCalledWith("a");
  expect(backend.Tasks).not.toHaveBeenCalled();
});
