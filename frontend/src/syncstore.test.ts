import { afterEach, describe, expect, it, vi } from "vitest";
import { reactive } from "vue";

const service = vi.hoisted(() => ({ SyncPreview: vi.fn(), SyncStart: vi.fn(), SyncCancelPreview: vi.fn(), SyncPairs: vi.fn(), SyncRemove: vi.fn(), SyncConfirmRemoval: vi.fn() }));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", () => ({ DriveService: service }));
vi.mock("./store", () => ({
  syncDraft: reactive({ pending: false, busy: false }),
  relocate: reactive({ mode: "" }), closeRelocate: vi.fn(), openCloudFolder: vi.fn(), openSyncFolderPicker: vi.fn(), run: vi.fn(),
}));
import { closeSyncDraft, confirmSyncDialog, loadSync, openSyncCreate, openSyncDialog, previewSyncDraft, startSyncDraft, sync, syncDialog, syncDraft, syncNeedsAttention } from "./syncstore";

afterEach(async () => { await closeSyncDraft(); syncDialog.kind = ""; sync.pairs = []; vi.clearAllMocks(); });

it("requires a fresh acknowledgment for the current private removal review, even after a failed confirmation", async () => {
  const pair = { id: "folder", paused: true, state: "paused" };
  const pending = (id: string) => ({ ...pair, removalReview: { id, items: [{ path: ".pkp/login.json", temp: ".pkp-sync-upload" }] } });
  service.SyncPairs.mockResolvedValueOnce([pair]).mockResolvedValueOnce([pending("first")]).mockResolvedValue([pending("changed")]);
  service.SyncRemove.mockRejectedValueOnce(new Error("review required"));
  await loadSync();
  openSyncDialog("remove", sync.pairs[0]!);
  await confirmSyncDialog();
  expect(syncDialog.kind).toBe("remove");
  expect(syncDialog.reviewID).toBe("first");
  expect(syncNeedsAttention(sync.pairs[0]!)).toBe(true);
  await confirmSyncDialog();
  syncDialog.acknowledged = true;
  await loadSync();
  await confirmSyncDialog();
  expect(service.SyncRemove).toHaveBeenCalledTimes(1);
  expect(service.SyncConfirmRemoval).not.toHaveBeenCalled();
  openSyncDialog("remove", sync.pairs[0]!);
  expect(syncDialog.acknowledged).toBe(false);
  service.SyncConfirmRemoval.mockRejectedValueOnce(new Error("recover local files"));
  syncDialog.acknowledged = true;
  await confirmSyncDialog();
  expect(syncDialog.error).toBe("recover local files");
  await confirmSyncDialog();
  expect(service.SyncConfirmRemoval).toHaveBeenCalledTimes(1);
  service.SyncPairs.mockResolvedValueOnce([]);
  syncDialog.acknowledged = true;
  await confirmSyncDialog();
  expect(service.SyncConfirmRemoval).toHaveBeenLastCalledWith("folder", "changed");
  expect(syncDialog.kind).toBe("");
  expect(sync.pairs).toEqual([]);
});

describe("sync creation", () => {
  it("retains local choice, preview and explicit-start gates", async () => {
    openSyncCreate("source-account");
    await previewSyncDraft();
    await startSyncDraft();
    expect(service.SyncPreview).not.toHaveBeenCalled();
    expect(service.SyncStart).not.toHaveBeenCalled();
    syncDraft.config!.localPath = "/chosen-by-owner";
    syncDraft.config!.name = "Shared movies";
    syncDraft.config!.cloudPath = "全部文件 / Movies";
    service.SyncPreview.mockResolvedValue({ id: "preview", blocked: false, error: "", changes: [] });
    await previewSyncDraft();
    expect(syncDraft.view).toBe("preview");
    await startSyncDraft();
    expect(service.SyncStart).not.toHaveBeenCalled();
    service.SyncStart.mockResolvedValue({ preview: { id: "changed-preview", blocked: false, error: "", changes: [] } });
    syncDraft.acknowledged = true;
    await startSyncDraft();
    expect(syncDraft.preview?.id).toBe("changed-preview");
    expect(syncDraft.acknowledged).toBe(false);
    await startSyncDraft();
    expect(service.SyncStart).toHaveBeenCalledTimes(1);
  });
});
