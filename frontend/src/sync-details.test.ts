import { describe, expect, it, vi } from "vitest";
import { nextTick, reactive, ref } from "vue";
import type { Ref } from "vue";
import type { Overview, PairDetails, PairStatus } from "../bindings/github.com/tonyflux/pkp/internal/foldersync/models";

const backend = vi.hoisted(() => ({
  SyncOverview: vi.fn(), SyncDetails: vi.fn(), SyncApproveDeletes: vi.fn(), SyncKeepBoth: vi.fn(),
  receive: null as null | ((event: { data: Overview }) => void),
}));
vi.mock("@wailsio/runtime", () => ({ Events: { On: (_: string, receive: typeof backend.receive) => { backend.receive = receive; } } }));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", () => ({ DriveService: backend }));
vi.mock("./store", () => ({ ui: reactive({ route: "files" }), appLocked: ref(false), syncDraft: reactive({}) }));
import { ui, appLocked } from "./store";
import { confirmSyncDialog, loadSync, openSyncDialog, sync, syncActivities, syncAttention, syncDetails, syncDialog, watchSync } from "./syncstore";

function row(account: string, version: number, done = 1): PairStatus {
  return { account, id: "same", name: account, activityCount: 1, hasDeletePlan: false, removalReviewId: "", issueCount: 0, detailsVersion: version,
    state: "syncing", phase: "transfer", progress: { done, total: 30, path: "movie", direction: "upload", files: 1, completed: 0 },
    mode: "backup", deletes: null, cloudId: "", cloudPath: "", localPath: "/folder", paused: false, error: "", lastAttempt: "", lastSuccess: "" };
}
function details(version: number, path: string): PairDetails {
  return { version, issues: null, deletePlan: null, removalReview: null, activities: [{ id: "record", path, at: "", error: "", direction: "upload", action: "upload", result: "complete" }] };
}
function held() {
  let resolve!: (d: PairDetails) => void;
  backend.SyncDetails.mockImplementationOnce(() => new Promise<PairDetails>(done => { resolve = done; }));
  return (d: PairDetails) => resolve(d);
}
async function tick() { await nextTick(); await nextTick(); }

describe("sync evidence", () => {
  it("tracks the latest pair across progress, account replacement, locking and dismissal without accepting stale confirmations", async () => {
    const send = (revision: number, ...pairs: PairStatus[]) => backend.receive!({ data: { revision, pairs } });
    backend.SyncOverview.mockResolvedValueOnce({ revision: 1, pairs: [] });
    watchSync();
    send(2, { ...row("a", 1), issueCount: 1 });
    await tick();
    expect(syncAttention.value).toBe(1);
    expect(backend.SyncDetails).not.toHaveBeenCalled();
    const release = held();
    sync.selected = "same"; ui.route = "sync";
    await tick();
    send(4, row("a", 1, 20)); send(3, row("a", 1, 10));
    await tick();
    expect(sync.pairs[0].progress.done).toBe(20);
    expect(backend.SyncDetails).toHaveBeenCalledTimes(1);
    backend.SyncDetails.mockResolvedValueOnce(details(2, "B"));
    send(5, row("b", 2)); await tick();
    release(details(1, "A")); await tick();
    expect(syncActivities(sync.pairs[0])?.[0].path).toBe("B");
    const next = held();
    send(6, { ...row("b", 3), hasDeletePlan: true }); await tick();
    expect(syncActivities(sync.pairs[0])?.[0].path).toBe("B");
    expect(syncDetails(sync.pairs[0])).toBeUndefined();
    next({ ...details(3, "new"), deletePlan: { id: "plan", changes: null } as PairDetails["deletePlan"] }); await tick();
    openSyncDialog("deletes", sync.pairs[0]); syncDialog.acknowledged = true;
    const check = held();
    send(7, { ...row("b", 4), hasDeletePlan: true }); await tick();
    await confirmSyncDialog();
    check({ ...details(4, "B"), deletePlan: { id: "different", changes: null } as PairDetails["deletePlan"] }); await tick();
    await confirmSyncDialog();
    expect(backend.SyncApproveDeletes).not.toHaveBeenCalled();
    syncDialog.kind = "";
    expect(syncDialog.preview).toBeNull();
    const issue = { id: "issue", keepName: "new.txt", path: "doc", kind: "conflict", reason: "", local: null, cloud: null };
    backend.SyncDetails.mockResolvedValueOnce({ ...details(5, "B"), issues: [issue] });
    send(8, { ...row("b", 5), issueCount: 1 }); await tick();
    openSyncDialog("conflict", sync.pairs[0], issue);
    send(9, { ...row("b", 6), activityCount: 0 }); await tick();
    await confirmSyncDialog(); expect(backend.SyncKeepBoth).not.toHaveBeenCalled();
    syncDialog.kind = "";
    const reads = backend.SyncDetails.mock.calls.length;
    const locked: Ref<boolean> = appLocked;
    locked.value = true; send(10, row("b", 7)); await tick();
    expect(backend.SyncDetails).toHaveBeenCalledTimes(reads);
    const late = held(); locked.value = false; await tick();
    expect(backend.SyncDetails).toHaveBeenCalledTimes(reads + 1);
    ui.route = "files"; await tick(); late(details(7, "after leaving")); await tick();
    expect(syncActivities(sync.pairs[0])).toBeUndefined();
    backend.SyncDetails.mockRejectedValueOnce(new Error("read failed")); ui.route = "sync"; await tick();
    expect(sync.error).toBe("read failed");
    backend.SyncOverview.mockResolvedValueOnce({ revision: 11, pairs: [row("b", 7)] });
    backend.SyncDetails.mockResolvedValueOnce(details(7, "retried"));
    await loadSync(); await tick();
    expect(syncActivities(sync.pairs[0])?.[0].path).toBe("retried");
    send(12); await tick();
    expect(sync.selected).toBe(""); expect(sync.pairs).toEqual([]);
  });
});
