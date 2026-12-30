import { afterEach, describe, expect, it, vi } from "vitest";
import { nextTick, reactive, ref } from "vue";
import type { PairDetails } from "../bindings/github.com/tonyflux/pkp/internal/foldersync/models";

const service = vi.hoisted(() => ({ SyncPreview: vi.fn(), SyncStart: vi.fn(), SyncCancelPreview: vi.fn(), SyncOverview: vi.fn(), SyncDetails: vi.fn(), SyncRemove: vi.fn(), SyncConfirmRemoval: vi.fn() }));
vi.mock("@wailsio/runtime", () => ({ Events: { On: vi.fn() } }));
vi.mock("../bindings/github.com/tonyflux/pkp/internal/services", () => ({ DriveService: service }));
vi.mock("./store", () => ({
  syncDraft: reactive({ pending: false, busy: false }),
  ui: reactive({ route: "files" }), appLocked: ref(false),
  relocate: reactive({ mode: "" }), closeRelocate: vi.fn(), openCloudFolder: vi.fn(), openSyncFolderPicker: vi.fn(), run: vi.fn(),
}));
import { closeSyncDraft, confirmSyncDialog, loadSync, openSyncCreate, openSyncDialog, previewSyncDraft, startSyncDraft, sync, syncDetails, syncDialog, syncDraft, syncNeedsAttention, watchSync } from "./syncstore";

afterEach(async () => { await closeSyncDraft(); syncDialog.kind = ""; sync.pairs = []; vi.clearAllMocks(); });

it("requires a fresh acknowledgment for the current private removal review, even after a failed confirmation", async () => {
  const pair = { id: "folder", account: "owner", paused: true, state: "paused", removalReviewId: "", detailsVersion: 0 };
  const pending = (revision: number, id: string) => ({ revision, pairs: [{ ...pair, removalReviewId: id, detailsVersion: revision }] });
  const review = (version: number, id: string): PairDetails => ({ version, issues: null, activities: null, deletePlan: null,
    removalReview: { id, items: [{ path: ".pkp/login.json", action: "upload", direction: "upload", from: "", temp: ".pkp-sync-upload", oldName: "" }] } });
  service.SyncOverview.mockResolvedValueOnce({ revision: 1, pairs: [pair] }).mockResolvedValueOnce(pending(2, "first")).mockResolvedValue(pending(3, "changed"));
  // @ts-expect-error TypeScript 4.9 lacks ES2024 Promise declarations; tests run on Node 24+.
  const first = Promise.withResolvers<PairDetails>();
  service.SyncDetails.mockReturnValueOnce(first.promise).mockResolvedValue(review(3, "changed"));
  service.SyncRemove.mockRejectedValueOnce(new Error("review required"));
  watchSync();
  await nextTick();
  openSyncDialog("remove", sync.pairs[0]!);
  await confirmSyncDialog();
  expect(syncDialog.kind).toBe("remove");
  expect(syncDialog.reviewID).toBe("first");
  expect(syncNeedsAttention(sync.pairs[0]!)).toBe(true);
  syncDialog.acknowledged = true;
  await confirmSyncDialog();
  expect(service.SyncConfirmRemoval).not.toHaveBeenCalled();
  syncDialog.acknowledged = false;
  first.resolve(review(2, "first")); await nextTick();
  expect(syncDetails(sync.pairs[0]!)?.removalReview?.items?.[0].temp).toBe(".pkp-sync-upload");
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
  service.SyncOverview.mockResolvedValueOnce({ revision: 4, pairs: [] });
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
